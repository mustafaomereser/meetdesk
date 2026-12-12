package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"sync"
	"time"
)

// Dosya listesi: dosya seçilince içeriği gönderilmez, yalnızca adı ve boyutu karşının
// listesine düşer. İçerik, alan kişi "İndir"e basınca gider.
//
//	iki yönde: {t:"fo", oid, name, size}  dosyayı listeye koy
//	           {t:"fg", oid}              indirmek istiyorum (dosya fs/fc/fe ile gelir, fs'te oid olur)
//	           {t:"fox", oid, msg}        listeden kaldırıldı / alınmadı
//	           {t:"fcap"}                 "dosya listesini biliyorum" (izleyici sorar, bu bilgisayar yanıtlar)
//
// Kural alan tarafta denetlenir: istenmemiş bir dosya (eski ya da değiştirilmiş sürüm) diske
// yazılmaz. Eski izleyicinin doğrudan gönderdiği dosya da listeye düşer; ilk onay ancak
// "İndir"e basılınca verildiği için içerik o ana kadar gelmez.

// FileOffer, bağlanan birinin listeye koyduğu, indirilmeyi bekleyen dosyadır.
type FileOffer struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Peer string `json:"peer"`
	Size int64  `json:"size"`
	TS   int64  `json:"ts"`
	Get  bool   `json:"get"` // indiriliyor (ya da sırada)

	sess   *session
	oid    string
	legacy *message // eski izleyicinin bekletilen "fs" mesajı
}

// SharedFile, bu bilgisayarın bağlı kişilere açtığı dosyadır.
type SharedFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	TS   int64  `json:"ts"`
	Got  int    `json:"got"` // kaç kez indirildi

	path   string
	active int  // süren indirme
	gone   bool // listeden kalktı: son indirme bitince dosya silinir
}

const (
	maxOffers = 100 // kişi başına listede bekleyen dosya
	maxShared = 200
	// sharedLinger: herkes ayrılınca paylaşılan liste bu kadar daha durur (telefonun
	// bağlantısı kopup geri gelince liste kaybolmasın).
	sharedLinger = 2 * time.Minute
)

type fileBoard struct {
	mu     sync.Mutex
	seq    int
	in     []*FileOffer
	out    []*SharedFile
	expire *time.Timer
}

// notifyFiles, listelerin kopyasını arayüze verir. fresh: yeni düşen dosya (bildirim için).
func (s *Server) notifyFiles(fresh *FileOffer) {
	if s.OnFiles == nil {
		return
	}
	b := &s.board
	b.mu.Lock()
	defer b.mu.Unlock() // sıra bozulmasın: eski liste yenisinin üstüne yazılmaz
	in, out := make([]FileOffer, 0, len(b.in)), make([]SharedFile, 0, len(b.out))
	for _, o := range b.in {
		in = append(in, *o)
	}
	for _, f := range b.out {
		out = append(out, *f)
	}
	s.OnFiles(in, out, fresh)
}

func (s *Server) findOffer(match func(*FileOffer) bool) *FileOffer {
	s.board.mu.Lock()
	defer s.board.mu.Unlock()
	if i := slices.IndexFunc(s.board.in, match); i >= 0 {
		return s.board.in[i]
	}
	return nil
}

func (s *Server) dropOffers(match func(*FileOffer) bool) {
	s.board.mu.Lock()
	n := len(s.board.in)
	s.board.in = slices.DeleteFunc(s.board.in, match)
	changed := len(s.board.in) != n
	s.board.mu.Unlock()
	if changed {
		s.notifyFiles(nil)
	}
}

// addOffer, dosyayı gelenler listesine koyar; "kendiliğinden indir" açıksa hemen ister.
func (s *Server) addOffer(ctx context.Context, sess *session, o *FileOffer) {
	b := &s.board
	b.mu.Lock()
	n, dup := 0, false
	for _, x := range b.in {
		if x.sess == sess {
			n++
			dup = dup || x.oid == o.oid && x.legacy == nil && o.legacy == nil
		}
	}
	if dup || n >= maxOffers {
		b.mu.Unlock()
		if !dup {
			s.refuse(ctx, o, "Listede çok fazla dosya bekliyor.")
		}
		return
	}
	b.seq++
	o.Key, o.Peer, o.TS, o.sess = fmt.Sprintf("%d/%d", sess.sid, b.seq), sess.name, time.Now().UnixMilli(), sess
	b.in = append(b.in, o)
	fresh := *o
	b.mu.Unlock()
	auto := s.AutoFiles != nil && s.AutoFiles()
	if auto {
		s.notifyFiles(nil)
		s.AcceptFile(o.Key)
		return
	}
	s.notifyFiles(&fresh)
}

// refuse, dosyanın alınmadığını gönderene bildirir.
func (s *Server) refuse(ctx context.Context, o *FileOffer, msg string) {
	if o.legacy != nil {
		o.sess.c.WriteJSON(ctx, map[string]any{"t": "fx", "fid": o.legacy.FID, "msg": msg})
		return
	}
	o.sess.c.WriteJSON(ctx, map[string]any{"t": "fox", "oid": o.oid, "msg": msg})
}

// AcceptFile, listedeki dosyayı indirmeye başlar (key boş: hepsini).
func (s *Server) AcceptFile(key string) error {
	b := &s.board
	var todo []*FileOffer
	b.mu.Lock()
	for _, o := range b.in {
		if (key == "" || o.Key == key) && !o.Get {
			o.Get = true
			todo = append(todo, o)
		}
	}
	b.mu.Unlock()
	if len(todo) == 0 {
		return errors.New("Dosya artık listede değil.")
	}
	s.notifyFiles(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, o := range todo {
		if o.legacy != nil {
			s.startRecv(ctx, o.sess, o.legacy, o)
		} else if err := o.sess.c.WriteJSON(ctx, map[string]any{"t": "fg", "oid": o.oid}); err != nil {
			s.offerBack(o)
		}
	}
	return nil
}

// DeclineFile, dosyayı indirmeden listeden kaldırır; sürüyorsa indirmeyi iptal eder.
func (s *Server) DeclineFile(key string) {
	o := s.findOffer(func(o *FileOffer) bool { return o.Key == key })
	if o == nil {
		return
	}
	s.dropOffers(func(x *FileOffer) bool { return x == o })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	fs := &o.sess.files
	fid := ""
	fs.mu.Lock()
	for id, in := range fs.in {
		if in.offer == o {
			fid = id
		}
	}
	fs.mu.Unlock()
	if fid != "" {
		s.dropFile(o.sess, fid)
		o.sess.c.WriteJSON(ctx, map[string]any{"t": "fx", "fid": fid, "msg": "Karşı taraf indirmeyi iptal etti."})
	}
	s.refuse(ctx, o, "Karşı taraf dosyayı almadı.")
}

// offerBack: indirme yarıda kaldı; dosya listede kalır, yeniden denenebilir. Eski izleyici
// yeniden gönderemez, onunki listeden düşer.
func (s *Server) offerBack(o *FileOffer) {
	if o == nil {
		return
	}
	if o.legacy != nil {
		s.dropOffers(func(x *FileOffer) bool { return x == o })
		return
	}
	s.board.mu.Lock()
	o.Get = false
	s.board.mu.Unlock()
	s.notifyFiles(nil)
}

// ShareFile, path'teki dosyayı bağlı kişilerin listesine koyar. Dosya artık listenindir:
// kaldırılınca ya da toplantı bitince silinir.
func (s *Server) ShareFile(name string, size int64, path string) error {
	live := s.live()
	if len(live) == 0 {
		return errors.New("Bağlı kimse yok.")
	}
	b := &s.board
	b.mu.Lock()
	if len(b.out) >= maxShared {
		b.mu.Unlock()
		return errors.New("Listede çok fazla dosya var; önce birkaçını kaldır.")
	}
	b.seq++
	f := &SharedFile{ID: fmt.Sprintf("s%d", b.seq), Name: safeName(name), Size: size, TS: time.Now().UnixMilli(), path: path}
	b.out = append(b.out, f)
	b.mu.Unlock()
	s.notifyFiles(nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, sess := range live {
		if sess.fileCap.Load() {
			sess.c.WriteJSON(ctx, f.offer())
		} else {
			go s.serveFile(sess, f, "") // eski izleyici listeyi bilmez: önceki gibi doğrudan gider
		}
	}
	return nil
}

func (f *SharedFile) offer() map[string]any {
	return map[string]any{"t": "fo", "oid": f.ID, "name": f.Name, "size": f.Size}
}

// serveFile, paylaşılan dosyanın içeriğini bir kişiye gönderir.
func (s *Server) serveFile(sess *session, f *SharedFile, oid string) {
	b := &s.board
	b.mu.Lock()
	if f.gone {
		b.mu.Unlock()
		return
	}
	f.active++
	b.mu.Unlock()
	err := sess.sendFile(f.Name, f.Size, func() (io.ReadCloser, error) { return os.Open(f.path) }, oid)
	b.mu.Lock()
	f.active--
	if err == nil {
		f.Got++
	}
	del := f.gone && f.active == 0
	b.mu.Unlock()
	if del {
		os.Remove(f.path)
	}
	if err != nil {
		log.Printf("%s: dosya gönderilemedi: %v", sess.name, err)
	}
	s.notifyFiles(nil)
}

// UnshareFile, dosyayı listeden kaldırır (id boş: hepsini). Süren indirme tamamlanır.
func (s *Server) UnshareFile(id string) {
	b := &s.board
	var gone []*SharedFile
	b.mu.Lock()
	b.out = slices.DeleteFunc(b.out, func(f *SharedFile) bool {
		if id != "" && f.ID != id {
			return false
		}
		f.gone = true
		if f.active == 0 {
			os.Remove(f.path)
		}
		gone = append(gone, f)
		return true
	})
	b.mu.Unlock()
	if len(gone) == 0 {
		return
	}
	s.notifyFiles(nil)
	for _, f := range gone {
		s.broadcast(map[string]any{"t": "fox", "oid": f.ID}, -1)
	}
}

// offerMessage, dosya listesi mesajlarını işler.
func (s *Server) offerMessage(ctx context.Context, sess *session, m *message) {
	if m.T != "fcap" && (m.OID == "" || len(m.OID) > 40) {
		return
	}
	switch m.T {
	case "fcap":
		if sess.fileCap.Swap(true) {
			return
		}
		sess.c.WriteJSON(ctx, map[string]any{"t": "fcap"})
		s.board.mu.Lock()
		list := make([]map[string]any, 0, len(s.board.out))
		for _, f := range s.board.out {
			list = append(list, f.offer())
		}
		s.board.mu.Unlock()
		for _, f := range list {
			sess.c.WriteJSON(ctx, f)
		}
	case "fo":
		o := &FileOffer{Name: safeName(m.Name), Size: m.Size, oid: m.OID, sess: sess}
		switch {
		case !sess.allowed().Files || s.FileDir == nil:
			s.refuse(ctx, o, "Karşı taraf dosya almayı kapatmış.")
		case m.Size < 0 || m.Size > maxFileSize:
			s.refuse(ctx, o, "Dosya çok büyük (en fazla 8 GB).")
		default:
			s.addOffer(ctx, sess, o)
		}
	case "fox":
		s.dropOffers(func(o *FileOffer) bool { return o.sess == sess && o.oid == m.OID && o.legacy == nil })
	case "fg":
		s.board.mu.Lock()
		i := slices.IndexFunc(s.board.out, func(f *SharedFile) bool { return f.ID == m.OID })
		var f *SharedFile
		if i >= 0 {
			f = s.board.out[i]
		}
		s.board.mu.Unlock()
		if f == nil {
			sess.c.WriteJSON(ctx, map[string]any{"t": "fox", "oid": m.OID, "msg": "Dosya listeden kaldırılmış."})
			return
		}
		// Kişi başına tek indirme: aynı isteği yağdıran biri belleği ve bağlantıyı doldurmasın.
		if sess.serving.Add(1) > 20 {
			sess.serving.Add(-1)
			return
		}
		go func() {
			defer sess.serving.Add(-1)
			sess.serveMu.Lock()
			defer sess.serveMu.Unlock()
			s.serveFile(sess, f, f.ID)
		}()
	}
}

// filesGone: oturum bitti. Onun dosyaları listeden düşer; kimse kalmadıysa paylaşılanlar
// bir süre sonra silinir.
func (s *Server) filesGone(sess *session) {
	for _, fid := range sess.files.closeAll() {
		s.fileProgress(FileProgress{Key: fileKey(sess.sid, fid), End: true})
	}
	s.dropOffers(func(o *FileOffer) bool { return o.sess == sess })
	if len(s.live()) > 0 {
		return
	}
	s.board.mu.Lock()
	defer s.board.mu.Unlock()
	if s.board.expire != nil {
		s.board.expire.Stop()
	}
	s.board.expire = time.AfterFunc(sharedLinger, func() {
		if len(s.live()) == 0 {
			s.UnshareFile("")
		}
	})
}
