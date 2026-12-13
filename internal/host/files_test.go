package host

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeConn, gönderilen mesajları biriktirir.
type fakeConn struct {
	mu  sync.Mutex
	out []message
	on  func(message)
}

func (c *fakeConn) ReadJSON(context.Context, any) error       { return errors.New("yok") }
func (c *fakeConn) WriteBinary(context.Context, []byte) error { return nil }
func (c *fakeConn) Close(string)                              {}
func (c *fakeConn) Kind() string                              { return "direct" }
func (c *fakeConn) WriteJSON(_ context.Context, v any) error {
	b, _ := json.Marshal(v)
	var m message
	json.Unmarshal(b, &m)
	c.mu.Lock()
	c.out = append(c.out, m)
	on := c.on
	c.mu.Unlock()
	if on != nil {
		on(m)
	}
	return nil
}
func (c *fakeConn) count(t string) (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, m := range c.out {
		if m.T == t {
			n++
		}
	}
	return n
}

type fileRig struct {
	t    *testing.T
	s    *Server
	dir  string
	conn *fakeConn
	sess *session
	in   []FileOffer
	out  []SharedFile
	auto bool
	perm Perms
	mu   sync.Mutex
}

func newRig(t *testing.T) *fileRig {
	r := &fileRig{t: t, dir: t.TempDir(), perm: Perms{Files: true}}
	r.s = &Server{FileDir: func() string { return r.dir },
		Perms: func(string, string) Perms { p := r.perm; p.AutoFiles = r.auto; return p }, sessions: map[int]*member{},
		OnFiles: func(in []FileOffer, out []SharedFile, _ *FileOffer) {
			r.mu.Lock()
			r.in, r.out = in, out
			r.mu.Unlock()
		}}
	r.conn, r.sess = r.join(1)
	return r
}

func (r *fileRig) join(sid int) (*fakeConn, *session) {
	c := &fakeConn{}
	sess := newSession(c, nil, false)
	sess.sid, sess.srv, sess.name = sid, r.s, "Ali"
	sess.perms = func() Perms { return r.s.Perms("password", "") }
	r.s.mu.Lock()
	r.s.sessions[sid] = &member{sess: sess}
	r.s.mu.Unlock()
	return c, sess
}
func (r *fileRig) msg(m message) { r.s.handleMeeting(context.Background(), r.sess, &m) }
func (r *fileRig) offers() []FileOffer {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.in
}
func (r *fileRig) disk() int {
	e, _ := os.ReadDir(r.dir)
	return len(e)
}
func (r *fileRig) push(fid, oid, data string, size int) {
	r.msg(message{T: "fs", FID: fid, OID: oid, Name: "a.txt", Size: int64(size)})
	r.msg(message{T: "fc", FID: fid, Data: base64.StdEncoding.EncodeToString([]byte(data))})
	r.msg(message{T: "fe", FID: fid})
}

func TestFileWaitsForAccept(t *testing.T) {
	r := newRig(t)
	r.msg(message{T: "fo", OID: "v1", Name: `..\..\a.txt`, Size: 5})
	if o := r.offers(); len(o) != 1 || o[0].Name != "a.txt" || o[0].Get {
		t.Fatalf("liste: %+v", o)
	}
	r.push("f0", "v1", "merha", 5)  // istenmeden gönderiyor
	r.push("f1", "v99", "merha", 5) // hiç sunulmamış
	if r.disk() != 0 || r.conn.count("fx") != 2 || r.conn.count("fg") != 0 {
		t.Fatalf("istenmemiş dosya: disk %d, fx %d", r.disk(), r.conn.count("fx"))
	}
	if err := r.s.AcceptFile(r.offers()[0].Key); err != nil || r.conn.count("fg") != 1 {
		t.Fatal("istek gitmedi", err)
	}
	r.push("f2", "v1", "merhaba dünya", 999) // sunulandan büyük
	if r.disk() != 0 {
		t.Fatal("boyutu farklı dosya yazıldı")
	}
	r.push("f3", "v1", "merha", 5)
	b, err := os.ReadFile(filepath.Join(r.dir, "a.txt"))
	if err != nil || string(b) != "merha" || len(r.offers()) != 0 {
		t.Fatalf("inmedi: %v %q %+v", err, b, r.offers())
	}
	r.push("f4", "v1", "merha", 5) // aynı izinle ikinci kez
	if r.disk() != 1 {
		t.Fatal("tek izinle iki dosya yazıldı")
	}
}

func TestFileDeclineRetryLeave(t *testing.T) {
	r := newRig(t)
	r.msg(message{T: "fo", OID: "v1", Name: "a.txt", Size: 5})
	r.s.AcceptFile("")
	r.msg(message{T: "fs", FID: "f1", OID: "v1", Size: 5, Name: "a.txt"})
	r.msg(message{T: "fx", FID: "f1"}) // gönderen yarıda kesti: yeniden denenebilir
	if o := r.offers(); len(o) != 1 || o[0].Get || r.disk() != 0 {
		t.Fatalf("yarıda kalan: %+v", o)
	}
	r.s.AcceptFile("")
	r.msg(message{T: "fs", FID: "f2", OID: "v1", Size: 5, Name: "a.txt"})
	r.s.DeclineFile(r.offers()[0].Key) // inerken iptal
	if len(r.offers()) != 0 || r.disk() != 0 || r.conn.count("fox") != 1 {
		t.Fatal("iptal edilmedi")
	}
	r.msg(message{T: "fo", OID: "v2", Name: "b", Size: 5})
	r.s.mu.Lock()
	delete(r.s.sessions, 1)
	r.s.mu.Unlock()
	r.s.filesGone(r.sess)
	if len(r.offers()) != 0 {
		t.Fatal("ayrılanın dosyası listede kaldı")
	}
}

func TestFileLegacyAndAuto(t *testing.T) {
	r := newRig(t)
	r.msg(message{T: "fs", FID: "v1", Name: "eski.txt", Size: 5}) // eski izleyici
	if len(r.offers()) != 1 || r.conn.count("fa") != 0 || r.disk() != 0 {
		t.Fatal("eski izleyicinin dosyası beklemedi")
	}
	r.s.AcceptFile("")
	if r.conn.count("fa") != 1 {
		t.Fatal("onay gitmedi")
	}
	r.msg(message{T: "fc", FID: "v1", Data: base64.StdEncoding.EncodeToString([]byte("merha"))})
	r.msg(message{T: "fe", FID: "v1"})
	if _, err := os.Stat(filepath.Join(r.dir, "eski.txt")); err != nil || len(r.offers()) != 0 {
		t.Fatal("eski yol inmedi", err)
	}
	r.msg(message{T: "fs", FID: "p1", Name: "y", Size: 1, Paste: "g", PN: 1}) // kontrol izni yok
	if r.conn.count("fx") != 1 {
		t.Fatal("izinsiz yapıştırma kabul edildi")
	}
	r.auto = true
	r.msg(message{T: "fo", OID: "v5", Name: "c", Size: 5})
	if r.conn.count("fg") != 1 {
		t.Fatal("kendiliğinden istenmedi")
	}
	r.perm.Files = false
	r.msg(message{T: "fo", OID: "v6", Name: "c", Size: 5})
	if r.conn.count("fg") != 1 || r.conn.count("fox") != 1 {
		t.Fatal("kapalıyken alındı")
	}
}

func TestShareFile(t *testing.T) {
	r := newRig(t)
	p := filepath.Join(t.TempDir(), "x")
	os.WriteFile(p, []byte("icerik"), 0o600)
	r.msg(message{T: "fcap"})
	if err := r.s.ShareFile("x.txt", 6, p); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if r.conn.count("fo") != 1 || r.conn.count("fs") != 0 {
		t.Fatal("istenmeden içerik gitti")
	}
	_, late := r.join(2) // sonradan gelen listeyi görür
	r.s.handleMeeting(context.Background(), late, &message{T: "fcap"})
	if late.c.(*fakeConn).count("fo") != 1 {
		t.Fatal("sonradan katılan listeyi görmedi")
	}
	done := make(chan struct{})
	r.conn.mu.Lock()
	r.conn.on = func(m message) {
		if m.T == "fe" {
			close(done)
		}
	}
	r.conn.mu.Unlock()
	r.mu.Lock()
	id := r.out[0].ID
	r.mu.Unlock()
	r.msg(message{T: "fg", OID: id})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("gitmedi")
	}
	time.Sleep(50 * time.Millisecond)
	r.mu.Lock()
	got := r.out[0].Got
	r.mu.Unlock()
	if got != 1 {
		t.Fatal("sayılmadı")
	}
	r.s.UnshareFile(id)
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(p); !os.IsNotExist(err) || r.conn.count("fox") != 1 {
		t.Fatal("kaldırılınca silinmedi")
	}
	r.msg(message{T: "fg", OID: id})
	if r.conn.count("fox") != 2 {
		t.Fatal("kaldırılan dosya istendi")
	}
}
