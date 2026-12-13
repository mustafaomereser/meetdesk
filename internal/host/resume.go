package host

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"time"

	"remotedesk/internal/input"
)

// Kopunca kendiliğinden yeniden bağlanma. Oturum başlayınca izleyiciye tek kullanımlık, rastgele
// bir anahtar verilir (yalnızca bellekte durur). Bağlantı istenmeden koparsa izleyici kısa bir
// süre içinde bu anahtarla, şifre ve onay olmadan aynı kişi olarak geri döner; kişinin kapatılmış
// izinleri ve sanal oyun kolu korunur. Bağlantısı kesilen ya da kendisi ayrılan kişinin anahtarı
// hemen silinir; her dönüşte anahtar yenilenir.

const (
	resumeTTL = 2 * time.Minute  // koptuktan sonra dönülebilecek süre
	padHold   = 40 * time.Second // sanal kol bu kadar takılı tutulur (oyun "kol çıktı" demesin)
)

// resumeEntry, bir kişinin geri dönüş kaydıdır. Server.mu ile korunur.
type resumeEntry struct {
	key       string
	name      string
	guestKey  string // toplantı anahtarıyla geldiyse: anahtar hâlâ geçerli olmalı
	color     string
	first     int    // ilk oturum numarası
	how       string // nasıl girmişti
	pass      string
	noControl bool
	drawSet   int32
	pad       *input.Pad
	padUser   int       // kolun bildirildiği oturum numarası
	until     time.Time // sıfır: kişi hâlâ bağlı
	live      *member   // bağlıysa oturumu
}

// issueResume, oturuma yeni bir dönüş anahtarı verir ve izleyiciye gönderir.
func (s *Server) issueResume(ctx context.Context, sess *session, mb *member, guestKey string) {
	b := make([]byte, 32)
	rand.Read(b)
	e := &resumeEntry{key: hex.EncodeToString(b), name: sess.name, guestKey: guestKey, color: mb.color, first: mb.first, how: mb.how, pass: mb.pass, live: mb}
	s.mu.Lock()
	if mb.ended { // bu arada bağlantısı kesildi
		s.mu.Unlock()
		return
	}
	if s.resumes == nil {
		s.resumes = map[string]*resumeEntry{}
	}
	s.resumes[e.key] = e
	mb.resume = e
	s.mu.Unlock()
	sess.c.WriteJSON(ctx, map[string]any{"t": "resume", "key": e.key, "ttl": int(resumeTTL / time.Second)})
}

// takeResume, anahtarı harcar. Kişinin eski oturumu hâlâ açık görünüyorsa (kopukluk bu tarafta
// daha fark edilmedi) kapatılıp bitmesi beklenir. Geçersizse nil döner.
func (s *Server) takeResume(key string) *resumeEntry {
	s.mu.Lock()
	e := s.resumes[key]
	var old *member
	if e != nil {
		old = e.live
	}
	s.mu.Unlock()
	if e == nil {
		return nil
	}
	if old != nil {
		old.cancel()
		select {
		case <-old.done:
		case <-time.After(5 * time.Second):
			return nil
		}
	}
	s.mu.Lock()
	ok := s.resumes[key] == e && e.live == nil && time.Now().Before(e.until)
	if ok {
		delete(s.resumes, key)
	}
	s.mu.Unlock()
	if !ok || (e.guestKey != "" && (s.Guest == nil || !s.Guest(e.guestKey))) {
		if ok {
			s.dropEntry(e)
			s.idleCheck()
		}
		return nil
	}
	return e
}

// park, biten oturumu dönüş için bekletir; kişi ayrıldıysa ya da bağlantısı kesildiyse siler.
func (s *Server) park(sess *session, mb *member) {
	pad := sess.takePad()
	s.mu.Lock()
	e := mb.resume
	keep := e != nil && !mb.ended && !sess.bye.Load() && s.resumes[e.key] == e
	if keep {
		e.live, e.until = nil, time.Now().Add(resumeTTL)
		e.noControl, e.drawSet = sess.noControl.Load(), sess.drawSet.Load()
		e.pad, e.padUser = pad, sess.sid
	} else if e != nil {
		delete(s.resumes, e.key)
	}
	s.mu.Unlock()
	if !keep {
		closePad(sess, pad)
		return
	}
	log.Printf("%s: bağlantı koptu, %d sn içinde kendiliğinden dönebilir", sess.name, int(resumeTTL/time.Second))
	if pad != nil {
		time.AfterFunc(padHold, func() { s.dropPad(e) })
	}
	time.AfterFunc(resumeTTL, func() {
		s.mu.Lock()
		gone := s.resumes[e.key] == e && e.live == nil
		if gone {
			delete(s.resumes, e.key)
		}
		s.mu.Unlock()
		if gone {
			s.dropEntry(e)
			s.idleCheck()
		}
	})
}

// dropPad, bekletilen sanal kolu çıkarır.
func (s *Server) dropPad(e *resumeEntry) {
	s.mu.Lock()
	pad := e.pad
	e.pad = nil
	s.mu.Unlock()
	if pad == nil {
		return
	}
	pad.Close()
	log.Printf("%s: sanal oyun kolu çıkarıldı", e.name)
	if s.OnPad != nil {
		s.OnPad(e.padUser, e.name, false)
	}
}

func (s *Server) dropEntry(e *resumeEntry) { s.dropPad(e) }

// dropResumes, bekleyen bütün dönüşleri siler (herkesin bağlantısı kesildi).
func (s *Server) dropResumes(match func(*resumeEntry) bool) {
	s.mu.Lock()
	var out []*resumeEntry
	for k, e := range s.resumes {
		if e.live == nil && (match == nil || match(e)) {
			delete(s.resumes, k)
			out = append(out, e)
		}
	}
	s.mu.Unlock()
	for _, e := range out {
		s.dropEntry(e)
	}
	if len(out) > 0 {
		s.idleCheck()
	}
}

// Waiting, kopup dönmesi beklenen kişi sayısıdır.
func (s *Server) Waiting() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.waitingLocked()
}

func (s *Server) waitingLocked() int {
	n := 0
	for _, e := range s.resumes {
		if e.live == nil {
			n++
		}
	}
	return n
}

// idleCheck: kimse bağlı değil ve dönmesi beklenen de yoksa toplantı biter (çizimler ve sohbet silinir).
func (s *Server) idleCheck() {
	s.mu.Lock()
	idle := len(s.sessions) == 0 && s.waitingLocked() == 0
	if idle {
		s.chatLog = nil
	}
	s.mu.Unlock()
	if !idle {
		return
	}
	s.ClearInk()
	if s.OnIdle != nil {
		s.OnIdle()
	}
}

// end, kişinin bağlantısını nedenini söyleyerek keser; kendiliğinden geri dönemez.
// Dönen kanal, mesaj gönderilip bağlantı kapatılınca kapanır.
func (s *Server) end(m *member, msg string) <-chan struct{} {
	s.mu.Lock()
	m.ended = true
	sess := m.sess
	if m.resume != nil {
		delete(s.resumes, m.resume.key)
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if sess != nil {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			sess.c.WriteJSON(ctx, map[string]string{"t": "err", "msg": msg})
			cancel()
		}
		m.cancel()
	}()
	return done
}

// endAll, match'e uyan herkesin bağlantısını keser ve mesajların gitmesini kısa süre bekler.
func (s *Server) endAll(msg string, match func(*member) bool) {
	s.mu.Lock()
	var list []*member
	for _, m := range s.sessions {
		if match == nil || match(m) {
			list = append(list, m)
		}
	}
	s.mu.Unlock()
	for _, m := range list {
		defer func(c <-chan struct{}) { <-c }(s.end(m, msg))
	}
}
