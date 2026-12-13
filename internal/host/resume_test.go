package host

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// pipeConn, testin yönettiği bir bağlantıdır: in'e yazılan mesajı sunucu okur.
type pipeConn struct {
	in   chan message
	out  chan map[string]any
	dead chan struct{}
	once sync.Once
}

func newPipe() *pipeConn {
	return &pipeConn{in: make(chan message, 8), out: make(chan map[string]any, 256), dead: make(chan struct{})}
}
func (c *pipeConn) drop() { c.once.Do(func() { close(c.dead) }) }
func (c *pipeConn) ReadJSON(ctx context.Context, v any) error {
	select {
	case m := <-c.in:
		*(v.(*message)) = m
		return nil
	case <-c.dead:
		return errClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (c *pipeConn) WriteJSON(ctx context.Context, v any) error {
	b, _ := json.Marshal(v)
	m := map[string]any{}
	json.Unmarshal(b, &m)
	select {
	case <-c.dead:
		return errClosed
	default:
	}
	select {
	case c.out <- m:
	default:
	}
	return nil
}
func (c *pipeConn) WriteBinary(context.Context, []byte) error { return nil }
func (c *pipeConn) Close(string)                              { c.drop() }
func (c *pipeConn) Kind() string                              { return "direct" }

func (c *pipeConn) want(t *testing.T, typ string) map[string]any {
	t.Helper()
	end := time.After(10 * time.Second)
	for {
		select {
		case m := <-c.out:
			if m["t"] == typ {
				return m
			}
		case <-end:
			t.Fatalf("%q mesajı gelmedi", typ)
		}
	}
}

type resumeRig struct {
	s        *Server
	mu       sync.Mutex
	confirms int
	idle     int
	guest    bool
}

func newResumeRig() *resumeRig {
	r := &resumeRig{guest: true}
	r.s = &Server{
		Auth:       func(pw string) (bool, string) { return pw == "dogru-sifre", "" },
		Confirm:    func(context.Context, string, string) bool { r.mu.Lock(); r.confirms++; r.mu.Unlock(); return true },
		Guest:      func(pw string) bool { r.mu.Lock(); defer r.mu.Unlock(); return pw == "toplanti-anahtari" && r.guest },
		Perms:      func(string, string) Perms { return Perms{Control: true} },
		MaxViewers: func() int { return 1 },
		OnIdle:     func() { r.mu.Lock(); r.idle++; r.mu.Unlock() },
	}
	return r
}

func (r *resumeRig) connect(m message) *pipeConn {
	c := newPipe()
	m.T = "auth"
	c.in <- m
	go r.s.serve(c, "test")
	return c
}

func (r *resumeRig) waitGone(t *testing.T) {
	t.Helper()
	for range 500 {
		r.s.mu.Lock()
		n := len(r.s.sessions)
		r.s.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("oturum kapanmadı")
}

func TestResume(t *testing.T) {
	r := newResumeRig()
	c := r.connect(message{Pw: "dogru-sifre", Name: "Ali"})
	key := c.want(t, "resume")["key"].(string)
	c.want(t, "init")
	r.s.mu.Lock()
	var color string
	for _, m := range r.s.sessions {
		color = m.color
	}
	r.s.mu.Unlock()
	r.s.SetControl(1, false) // ana kullanıcı bu kişinin kontrolünü kapattı
	r.s.Chat("Ev", "selam")

	c.drop()
	r.waitGone(t)
	if n := r.s.Waiting(); n != 1 {
		t.Fatalf("dönmesi beklenen %d", n)
	}
	c = r.connect(message{Resume: key, Name: "Baskasi"})
	key2 := c.want(t, "resume")["key"].(string)
	if key2 == key {
		t.Fatal("anahtar yenilenmedi")
	}
	c.want(t, "chat") // sohbet geçmişi duruyor
	r.s.mu.Lock()
	for _, m := range r.s.sessions {
		if m.name != "Ali" || m.color != color || !m.sess.noControl.Load() {
			t.Errorf("kimlik ya da izin korunmadı: %q %q %v", m.name, m.color, m.sess.noControl.Load())
		}
	}
	r.s.mu.Unlock()
	if r.confirms != 0 {
		t.Error("dönüşte onay soruldu")
	}
	// Eski anahtar ikinci kez kullanılamaz.
	if m := r.connect(message{Resume: key}).want(t, "err"); m["code"] != "resume" {
		t.Errorf("eski anahtar: %v", m)
	}

	// Bu taraf kopukluğu fark etmeden dönüş: eski oturumun yerine geçer (tek kişilik yer dolu değil).
	c2 := r.connect(message{Resume: key2})
	key3 := c2.want(t, "resume")["key"].(string)

	// Bağlantısı kesilen kişi nedenini görür ve geri dönemez.
	r.s.Kick()
	if m := c2.want(t, "err"); m["msg"] == "" {
		t.Error("neden söylenmedi")
	}
	r.waitGone(t)
	if m := r.connect(message{Resume: key3}).want(t, "err"); m["code"] != "resume" {
		t.Errorf("kesilen kişi döndü: %v", m)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.idle == 0 {
		t.Error("toplantı bitişi bildirilmedi")
	}
}

func TestResumeNotAfterKickOrLeave(t *testing.T) {
	for name, end := range map[string]func(*resumeRig, *pipeConn){
		"ayrıldı":                func(_ *resumeRig, c *pipeConn) { c.in <- message{T: "bye"} },
		"kopukken kesildi":       func(r *resumeRig, c *pipeConn) { c.drop(); r.waitGone(t); r.s.Kick() },
		"kişi olarak çıkarıldı":  func(r *resumeRig, c *pipeConn) { r.s.KickSession(1) },
		"değişken şifre kapandı": func(r *resumeRig, c *pipeConn) { r.s.KickHow("password", "kapandı") },
		"kopukken şifre kapandı": func(r *resumeRig, c *pipeConn) { c.drop(); r.waitGone(t); r.s.KickHow("password", "kapandı") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newResumeRig()
			c := r.connect(message{Pw: "dogru-sifre"})
			key := c.want(t, "resume")["key"].(string)
			c.want(t, "init")
			end(r, c)
			r.waitGone(t)
			if r.s.Waiting() != 0 {
				t.Error("dönüş bekleniyor")
			}
			if m := r.connect(message{Resume: key}).want(t, "err"); m["code"] != "resume" {
				t.Errorf("geri dönebildi: %v", m)
			}
		})
	}
}

// Toplantı anahtarıyla gelen, paylaşım bittiyse dönemez; sürüyorsa yine yalnızca izler.
func TestResumeGuest(t *testing.T) {
	r := newResumeRig()
	c := r.connect(message{Pw: "toplanti-anahtari"})
	key := c.want(t, "resume")["key"].(string)
	c.drop()
	r.waitGone(t)
	c = r.connect(message{Resume: key})
	key = c.want(t, "resume")["key"].(string)
	r.s.mu.Lock()
	for _, m := range r.s.sessions {
		if !m.sess.guest || !m.sess.noControl.Load() {
			t.Error("izleyici dönüşte kontrol kazandı")
		}
	}
	r.s.mu.Unlock()
	c.drop()
	r.waitGone(t)
	r.mu.Lock()
	r.guest = false
	r.mu.Unlock()
	if m := r.connect(message{Resume: key}).want(t, "err"); m["code"] != "resume" {
		t.Errorf("paylaşım bittiği hâlde döndü: %v", m)
	}
}

func TestRumble(t *testing.T) {
	c := newPipe()
	s := newSession(c, nil, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for i := range 300 { // okuyan yokken bile beklemez, en yenisi kalır
		s.gp.rumble(uint8(i), uint8(i/2))
	}
	go s.rumbleLoop(ctx)
	if m := c.want(t, "rumble"); m["l"] != float64(uint8(299%256)) {
		t.Errorf("en yeni değer gelmedi: %v", m)
	}
	s.gp.rumble(0, 0)
	if m := c.want(t, "rumble"); m["l"] != 0.0 || m["s"] != 0.0 {
		t.Errorf("durma gelmedi: %v", m)
	}
}

// Değişken şifre kapanınca sabit şifreyle bağlı olan düşmez.
func TestKickHowKeepsFixed(t *testing.T) {
	r := newResumeRig()
	r.s.Auth = func(pw string) (bool, string) { return pw == "sabit-sifre", "p1" }
	c := r.connect(message{Pw: "sabit-sifre"})
	c.want(t, "resume")
	c.want(t, "init")
	r.s.KickHow("password", "kapandı")
	time.Sleep(200 * time.Millisecond)
	r.s.mu.Lock()
	n := len(r.s.sessions)
	r.s.mu.Unlock()
	if n != 1 {
		t.Fatal("sabit şifreyle bağlı olan düştü")
	}
}
