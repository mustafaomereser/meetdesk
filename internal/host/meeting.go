package host

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"remotedesk/internal/clipboard"
	"strings"
	"sync"
	"time"
	"unicode"

	"remotedesk/internal/desktop"
)

// Toplantı özellikleri: işaret etme, sohbet, gizlilik modu, monitör takibi, dosya aktarımı.
//
//	izleyici -> {t:"pt", x, y}                      işaret (0..10000, izlenen monitöre göre)
//	            {t:"chat", text}                    sohbet mesajı
//	            {t:"privacy", on}                   gizlilik modu (fare/klavye izni gerekir)
//	            {t:"follow", on}                    herkes benim monitörümü izlesin (sunum)
//	            {t:"fs", fid, name, size} {t:"fc", fid, n, data} {t:"fe", fid} {t:"fx", fid}
//	                                                dosya gönder (parçalar base64)
//	            {t:"fa", fid, n}                    bana gönderilen dosyanın n baytı alındı
//	herkese  -> {t:"pt", x, y, d, c, n}  {t:"chat", id, n, c, text, ts}
//	            {t:"privacy", on, n}  {t:"follow", id, n, on}
//	            {t:"fs"/"fc"/"fe"} (bu bilgisayardan gönderilen dosya)  {t:"fa"/"fd"/"fx"}

// ChatMsg, bir sohbet mesajıdır (ID 0: bu bilgisayarın başındaki kişi).
type ChatMsg struct {
	ID    int    `json:"id"`
	Name  string `json:"n"`
	Color string `json:"c"`
	Text  string `json:"text"`
	TS    int64  `json:"ts"`
}

// HostColor, bu bilgisayarın başındaki kişinin sohbet/işaret rengi.
const HostColor = "#f5f5f7"

const (
	maxChat     = 2000
	fileChunk   = 48 << 10
	fileWindow  = 1 << 20 // yanıtsız en çok bu kadar bayt yolda
	maxFileSize = 8 << 30
)

// rate, basit bir hız sınırı: pencere başına en çok n olay.
type rate struct {
	mu    sync.Mutex
	start time.Time
	count int
}

func (r *rate) allow(n int, per time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.start) > per {
		r.start, r.count = time.Now(), 0
	}
	r.count++
	return r.count <= n
}

func cleanText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > max {
		s = string(r[:max])
	}
	return s
}

// handleMeeting, toplantı mesajlarını işler; mesaj bu gruptan değilse false döner.
func (s *Server) handleMeeting(ctx context.Context, sess *session, m *message) bool {
	switch m.T {
	case "askdraw":
		// Çizim/işaret izni isteği: bilgisayarın başındaki kişiye sorulur (en çok 10 sn'de bir).
		if !sess.allowed().Draw && sess.askRate.allow(1, 10*time.Second) && s.OnAsk != nil {
			s.OnAsk(sess.sid, sess.name, "draw")
		}
	case "pt":
		v := sess.view.Load()
		if v == nil || !sess.allowed().Draw || !sess.ptRate.allow(8, time.Second) {
			return true
		}
		x, y := min(max(m.X, 0), 10000), min(max(m.Y, 0), 10000)
		color := s.SessionColor(sess.sid)
		desktop.Ping(v.d.X+x*v.d.W/10000, v.d.Y+y*v.d.H/10000, color)
		s.broadcast(map[string]any{"t": "pt", "x": x, "y": y, "d": v.idx, "c": color, "n": sess.name}, sess.sid)
	case "chat":
		text := cleanText(m.Text, maxChat)
		if text == "" || !sess.chatRate.allow(5, time.Second) {
			return true
		}
		s.chat(ChatMsg{ID: sess.sid, Name: sess.name, Color: s.SessionColor(sess.sid), Text: text, TS: time.Now().UnixMilli()})
	case "privacy":
		if !sess.allowed().Control {
			sess.c.WriteJSON(ctx, map[string]any{"t": "notice", "msg": "Gizlilik modu için fare/klavye izni gerekir."})
			return true
		}
		if err := s.SetPrivacy(m.On, sess.sid); err != nil {
			sess.c.WriteJSON(ctx, map[string]any{"t": "notice", "msg": err.Error()})
		}
	case "follow":
		s.setPresenter(sess, m.On)
	case "fs", "fc", "fe", "fx":
		s.recvFile(ctx, sess, m)
	case "fo", "fg", "fox", "fcap":
		s.offerMessage(ctx, sess, m)
	case "fa":
		sess.files.ack(m.FID, m.N)
	case "present":
		// Bu kişi kendi ekranını toplantıdakilere açıyor: id = onun cihaz ID'si, pw = toplantı anahtarı.
		if m.ID == "" {
			s.setStage(sess, "", "")
		} else if len(m.ID) <= 64 && len(m.Pw) >= 16 && len(m.Pw) <= 64 {
			s.setStage(sess, m.ID, m.Pw)
		}
	default:
		return false
	}
	return true
}

// ---- sohbet ----

func (s *Server) chat(msg ChatMsg) {
	s.mu.Lock()
	s.chatLog = append(s.chatLog, msg)
	if len(s.chatLog) > 100 {
		s.chatLog = s.chatLog[len(s.chatLog)-100:]
	}
	s.mu.Unlock()
	s.broadcast(map[string]any{"t": "chat", "id": msg.ID, "n": msg.Name, "c": msg.Color, "text": msg.Text, "ts": msg.TS}, -1)
	if s.OnChat != nil {
		s.OnChat(msg)
	}
}

// Chat, bu bilgisayarın başındaki kişinin mesajını herkese gönderir.
func (s *Server) Chat(name, text string) error {
	text = cleanText(text, maxChat)
	if text == "" {
		return errors.New("Boş mesaj.")
	}
	if len(s.live()) == 0 {
		return errors.New("Bağlı kimse yok.")
	}
	name = cleanName(name)
	if name == "" {
		name = "Bu bilgisayar"
	}
	s.chat(ChatMsg{ID: 0, Name: name, Color: HostColor, Text: text, TS: time.Now().UnixMilli()})
	return nil
}

// ---- gizlilik modu ----

// SetPrivacy, bu bilgisayarın ekranını karartır (görüntü bağlananlara gelmeye devam eder).
// by: açan kişi (0: bu bilgisayar); o kişi ayrılınca kapanır.
func (s *Server) SetPrivacy(on bool, by int) error {
	if on {
		ok := desktop.SetPrivacy(true, func() { s.SetPrivacy(false, 0) })
		if !ok {
			return errors.New("Gizlilik modu bu bilgisayarda desteklenmiyor.")
		}
	} else {
		desktop.SetPrivacy(false, nil)
	}
	s.mu.Lock()
	changed := s.privacy != on
	s.privacy = on
	if on {
		s.privacyBy = by
	} else {
		s.privacyBy = 0
	}
	name := ""
	if m := s.sessions[by]; m != nil {
		name = m.name
	}
	s.mu.Unlock()
	if changed {
		log.Printf("gizlilik modu: %v", on)
		s.broadcast(map[string]any{"t": "privacy", "on": on, "n": name}, -1)
		if s.OnPrivacy != nil {
			s.OnPrivacy(on)
		}
	}
	return nil
}

// Privacy, gizlilik modu açık mı.
func (s *Server) Privacy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.privacy
}

// ---- sunucu değiştirme: toplantıda başka birinin ekranı ----

// setStage: sess, kendi bilgisayarının ekranını herkese açtı (id boşsa kapattı).
// Diğer herkesin izleme penceresi o bilgisayara anahtarla bağlanır.
func (s *Server) setStage(sess *session, id, key string) {
	s.mu.Lock()
	if id == "" && s.stageBy != sess.sid {
		s.mu.Unlock()
		return
	}
	s.stageBy, s.stageID, s.stageKey = sess.sid, id, key
	if id == "" {
		s.stageBy = 0
	}
	s.mu.Unlock()
	s.broadcast(map[string]any{"t": "stage", "id": id, "pw": key, "n": sess.name, "by": sess.sid}, sess.sid)
	if s.OnStage != nil {
		s.OnStage(id, sess.name)
	}
}

// AskPresent, toplantıdaki bir kişiden ekranını herkese göstermesini ister.
func (s *Server) AskPresent(sid int, from string) error {
	sess := s.session(sid)
	if sess == nil {
		return errors.New("Bu kişi artık bağlı değil.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return sess.c.WriteJSON(ctx, map[string]any{"t": "askpresent", "n": cleanName(from)})
}

// StopStage, süren ekran paylaşımını herkes için bitirir.
func (s *Server) StopStage() {
	s.mu.Lock()
	by := s.stageBy
	s.stageBy, s.stageID, s.stageKey = 0, "", ""
	s.mu.Unlock()
	if by != 0 {
		s.broadcast(map[string]any{"t": "stage", "id": ""}, -1)
		if s.OnStage != nil {
			s.OnStage("", "")
		}
	}
}

// ---- monitör takibi (sunum) ----

func (s *Server) setPresenter(sess *session, on bool) {
	s.mu.Lock()
	if on {
		s.presenter = sess.sid
	} else if s.presenter == sess.sid {
		s.presenter = 0
	} else {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.broadcast(map[string]any{"t": "follow", "id": sess.sid, "n": sess.name, "on": on}, -1)
	if on {
		if v := sess.view.Load(); v != nil {
			s.followDisplay(sess.sid, v.idx)
		}
	}
}

// followDisplay: sunan kişi monitör değiştirdi; diğer herkes de o monitöre geçer.
func (s *Server) followDisplay(sid, idx int) {
	s.mu.Lock()
	presenting := s.presenter == sid && sid != 0
	s.mu.Unlock()
	if !presenting {
		return
	}
	for id, o := range s.live() {
		if id == sid {
			continue
		}
		if v := o.view.Load(); v == nil || v.idx != idx {
			o.wantDisplay.Store(int32(idx))
			o.pokeLoop()
		}
	}
}

// presenterLeft: oturum bitince sunum/gizlilik sahibi o ise kapanır.
func (s *Server) sessionGone(sid int) {
	s.mu.Lock()
	wasPresenter := s.presenter == sid
	if wasPresenter {
		s.presenter = 0
	}
	privacy := s.privacy && s.privacyBy == sid
	stage := s.stageBy == sid
	s.mu.Unlock()
	if stage {
		s.StopStage()
	}
	if wasPresenter {
		s.broadcast(map[string]any{"t": "follow", "id": sid, "on": false}, -1)
	}
	if privacy {
		s.SetPrivacy(false, 0)
	}
}

// ---- dosya aktarımı ----

// fileState, bir oturumdaki süren dosya aktarımlarıdır.
type fileState struct {
	mu     sync.Mutex
	in     map[string]*inFile    // bu kişiden gelen
	acks   map[string]chan int64 // bu kişiye giden (alınan bayt bildirimi)
	pastes map[string][]string   // yapıştırma grubu -> gelen dosyalar
}

type inFile struct {
	f    *os.File
	tmp  string
	name string
	size int64
	n    int64
	last int64     // en son bildirilen
	rep  time.Time // ana pencereye en son ilerleme bildirimi
	// paste: izleyicide Ctrl+V ile gönderilen dosya grubu (pn dosya). Bu dosyalar İndirilenler'e
	// değil geçici klasöre yazılır ve hepsi gelince panoya konup yapıştırılır.
	paste string
	pn    int
	offer *FileOffer // listeden indirilen dosya (yapıştırmada nil)
}

// pasteDir, yapıştırılacak dosyaların geçici klasörü (grup başına ayrı). Bir günden eski gruplar
// silinir.
func pasteDir(sid int, group string) string {
	base := filepath.Join(os.TempDir(), "Meetdesk-yapistir")
	if ents, err := os.ReadDir(base); err == nil {
		for _, e := range ents {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
				os.RemoveAll(filepath.Join(base, e.Name()))
			}
		}
	}
	return filepath.Join(base, fmt.Sprintf("%d-%s", sid, safeName(group)))
}

// pasteDone: yapıştırma grubundaki bütün dosyalar geldi. Panoya konur ve (fare/klavye izni
// varsa) Ctrl+V basılır: dosyalar uzaktaki kişinin baktığı klasöre ya da masaüstüne kopyalanır.
// Panoya konamazsa dosyalar İndirilenler/Meetdesk'e taşınır.
func (s *Server) pasteDone(ctx context.Context, sess *session, paths []string) {
	if err := clipboard.WriteFiles(paths); err != nil {
		log.Printf("%s: yapıştırma panoya konamadı (%v), dosyalar İndirilenler'e", sess.name, err)
		for _, p := range paths {
			if s.FileDir != nil {
				final := UniquePath(s.FileDir(), filepath.Base(p))
				if os.Rename(p, final) == nil && s.OnFile != nil {
					s.OnFile(sess.sid, sess.name, final, 0)
				}
			}
		}
		sess.c.WriteJSON(ctx, map[string]any{"t": "notice", "msg": "Dosyalar karşı bilgisayarın İndirilenler/Meetdesk klasörüne kaydedildi."})
		return
	}
	if !sess.allowed().Control {
		sess.c.WriteJSON(ctx, map[string]any{"t": "notice", "msg": "Dosyalar karşı bilgisayarın panosuna kondu; fare/klavye iznin olmadığı için yapıştıramadım."})
		return
	}
	time.Sleep(80 * time.Millisecond) // pano sahipliği yerleşsin
	sess.in.Key("ControlLeft", true)
	sess.in.Key("KeyV", true)
	sess.in.Key("KeyV", false)
	sess.in.Key("ControlLeft", false)
	log.Printf("%s: %d dosya yapıştırıldı", sess.name, len(paths))
	sess.c.WriteJSON(ctx, map[string]any{"t": "notice", "msg": fmt.Sprintf("%d dosya yapıştırıldı.", len(paths))})
}

// FileProgress, süren bir dosya aktarımıdır (ana pencerede ilerleme çubuğu).
type FileProgress struct {
	Key  string `json:"key"`
	In   bool   `json:"in"` // bu bilgisayara geliyor
	Name string `json:"name"`
	Peer string `json:"peer"` // gönderen ya da alan kişi
	N    int64  `json:"n"`
	Size int64  `json:"size"`
	End  bool   `json:"-"` // bitti ya da iptal edildi: listeden düşer
}

const progressEvery = 300 * time.Millisecond

func (s *Server) fileProgress(p FileProgress) {
	if s != nil && s.OnFileProgress != nil {
		s.OnFileProgress(p)
	}
}

func fileKey(sid int, fid string) string { return fmt.Sprintf("%d/%s", sid, fid) }

func (fs *fileState) ack(fid string, n int64) {
	fs.mu.Lock()
	ch := fs.acks[fid]
	fs.mu.Unlock()
	if ch != nil {
		select {
		case ch <- n:
		default:
		}
	}
}

func (fs *fileState) closeAll() (fids []string) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	for fid, f := range fs.in {
		f.f.Close()
		os.Remove(f.tmp)
		fids = append(fids, fid)
	}
	fs.in = nil
	return fids
}

// safeName, dosya adını klasör ayıracı ve tehlikeli karakterlerden arındırır.
func safeName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.Trim(name, ". ")
	if name == "" {
		name = "dosya"
	}
	if r := []rune(name); len(r) > 120 {
		ext := filepath.Ext(name)
		name = string(r[:100]) + ext
	}
	return name
}

// UniquePath, klasörde var olan bir dosyanın üzerine yazmamak için "ad (2).uz" üretir.
func UniquePath(dir, name string) string {
	p := filepath.Join(dir, name)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			return p
		}
		p = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
	}
}

func (s *Server) recvFile(ctx context.Context, sess *session, m *message) {
	fs := &sess.files
	reply := func(v map[string]any) { sess.c.WriteJSON(ctx, v) }
	reject := func(msg string) { reply(map[string]any{"t": "fx", "fid": m.FID, "msg": msg}) }
	if m.FID == "" || len(m.FID) > 40 {
		return
	}
	switch m.T {
	case "fs":
		if !sess.allowed().Files || s.FileDir == nil {
			reject("Karşı taraf dosya almayı kapatmış.")
			return
		}
		if m.Size < 0 || m.Size > maxFileSize {
			reject("Dosya çok büyük (en fazla 8 GB).")
			return
		}
		var offer *FileOffer
		switch {
		case m.Paste != "":
			// Ctrl+V ile yapıştırma listeye düşmez, hemen iner; bu yüzden fare/klavye izni ister
			// (yoksa izni olmayan biri listeyi bu yolla atlardı).
			if !sess.allowed().Control {
				reject("Dosya yapıştırmak için fare/klavye izni gerekir.")
				return
			}
			if m.PN <= 0 || m.PN > 500 {
				reject("Geçersiz yapıştırma.")
				return
			}
		case m.OID == "":
			// Eski izleyici doğrudan gönderiyor: listeye düşer, "İndir"e kadar onay verilmez.
			c := *m
			s.addOffer(ctx, sess, &FileOffer{Name: safeName(m.Name), Size: m.Size, legacy: &c})
			return
		default:
			offer = s.findOffer(func(o *FileOffer) bool { return o.sess == sess && o.oid == m.OID && o.Get })
			if offer == nil || offer.Size != m.Size {
				reject("Bu dosya istenmedi.")
				return
			}
		}
		s.startRecv(ctx, sess, m, offer)
	case "fc":
		fs.mu.Lock()
		in := fs.in[m.FID]
		fs.mu.Unlock()
		if in == nil {
			return
		}
		b, err := base64.StdEncoding.DecodeString(m.Data)
		if err != nil || m.N != in.n || in.n+int64(len(b)) > in.size {
			s.dropFile(sess, m.FID)
			reject("Dosya bozuk geldi.")
			return
		}
		if _, err := in.f.Write(b); err != nil {
			s.dropFile(sess, m.FID)
			reject("Dosya yazılamadı (disk dolu olabilir).")
			return
		}
		in.n += int64(len(b))
		if time.Since(in.rep) >= progressEvery {
			in.rep = time.Now()
			s.fileProgress(FileProgress{Key: fileKey(sess.sid, m.FID), In: true, Name: in.name, Peer: sess.name, N: in.n, Size: in.size})
		}
		if in.n-in.last >= 256<<10 {
			in.last = in.n
			reply(map[string]any{"t": "fa", "fid": m.FID, "n": in.n})
		}
	case "fe":
		fs.mu.Lock()
		in := fs.in[m.FID]
		delete(fs.in, m.FID)
		fs.mu.Unlock()
		if in == nil {
			return
		}
		s.fileProgress(FileProgress{Key: fileKey(sess.sid, m.FID), End: true})
		in.f.Close()
		if in.n != in.size {
			os.Remove(in.tmp)
			s.offerBack(in.offer)
			reject("Dosya eksik geldi.")
			return
		}
		final := UniquePath(filepath.Dir(in.tmp), in.name)
		if err := os.Rename(in.tmp, final); err != nil {
			os.Remove(in.tmp)
			s.offerBack(in.offer)
			reject("Dosya kaydedilemedi.")
			return
		}
		log.Printf("dosya alındı: %s (%d bayt, %s)", final, in.size, sess.name)
		reply(map[string]any{"t": "fd", "fid": m.FID, "name": filepath.Base(final)})
		if in.offer != nil {
			s.dropOffers(func(o *FileOffer) bool { return o == in.offer })
		}
		if in.paste != "" {
			fs.mu.Lock()
			if fs.pastes == nil {
				fs.pastes = map[string][]string{}
			}
			group := append(fs.pastes[in.paste], final)
			done := len(group) >= in.pn
			if done {
				delete(fs.pastes, in.paste)
			} else {
				fs.pastes[in.paste] = group
			}
			fs.mu.Unlock()
			if done {
				go s.pasteDone(context.Background(), sess, group)
			}
			return
		}
		if s.OnFile != nil {
			s.OnFile(sess.sid, sess.name, final, in.size)
		}
	case "fx":
		// Karşı taraf iptal etti: bu bilgisayara gelen dosyaysa yarım dosya silinir; bu
		// bilgisayardan gidense gönderim durur (n = -1).
		sess.files.ack(m.FID, -1)
		s.dropFile(sess, m.FID)
		s.dropOffers(func(o *FileOffer) bool { return o.sess == sess && o.legacy != nil && o.legacy.FID == m.FID })
	}
}

// startRecv, dosyanın yazılacağı geçici dosyayı açar ve gönderene "hazırım" der.
func (s *Server) startRecv(ctx context.Context, sess *session, m *message, offer *FileOffer) {
	fs := &sess.files
	fail := func(msg string) {
		sess.c.WriteJSON(ctx, map[string]any{"t": "fx", "fid": m.FID, "msg": msg})
		s.offerBack(offer)
	}
	dir := s.FileDir()
	if m.Paste != "" {
		dir = pasteDir(sess.sid, m.Paste)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail("Dosya kaydedilemiyor.")
		return
	}
	f, err := os.CreateTemp(dir, ".meetdesk-*.part")
	if err != nil {
		fail("Dosya kaydedilemiyor.")
		return
	}
	fs.mu.Lock()
	if fs.in == nil {
		fs.in = map[string]*inFile{}
	}
	if len(fs.in) >= 8 || fs.in[m.FID] != nil {
		fs.mu.Unlock()
		f.Close()
		os.Remove(f.Name())
		fail("Aynı anda çok fazla dosya.")
		return
	}
	fs.in[m.FID] = &inFile{offer: offer, f: f, tmp: f.Name(), name: safeName(m.Name), size: m.Size, rep: time.Now(), paste: m.Paste, pn: m.PN}
	fs.mu.Unlock()
	sess.c.WriteJSON(ctx, map[string]any{"t": "fa", "fid": m.FID, "n": 0})
	s.fileProgress(FileProgress{Key: fileKey(sess.sid, m.FID), In: true, Name: safeName(m.Name), Peer: sess.name, Size: m.Size})
}

func (s *Server) dropFile(sess *session, fid string) {
	fs := &sess.files
	fs.mu.Lock()
	in := fs.in[fid]
	delete(fs.in, fid)
	fs.mu.Unlock()
	if in != nil {
		s.fileProgress(FileProgress{Key: fileKey(sess.sid, fid), End: true})
		in.f.Close()
		os.Remove(in.tmp)
		s.offerBack(in.offer)
	}
}

var fileSeq struct {
	mu sync.Mutex
	n  int
}

func (sess *session) sendFile(name string, size int64, open func() (io.ReadCloser, error), oid string) error {
	r, err := open()
	if err != nil {
		return err
	}
	defer r.Close()
	fileSeq.mu.Lock()
	fileSeq.n++
	fid := fmt.Sprintf("h%d", fileSeq.n)
	fileSeq.mu.Unlock()
	acks := make(chan int64, 16)
	fs := &sess.files
	fs.mu.Lock()
	if fs.acks == nil {
		fs.acks = map[string]chan int64{}
	}
	fs.acks[fid] = acks
	fs.mu.Unlock()
	defer func() {
		fs.mu.Lock()
		delete(fs.acks, fid)
		fs.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()
	if err := sess.c.WriteJSON(ctx, map[string]any{"t": "fs", "fid": fid, "oid": oid, "name": name, "size": size}); err != nil {
		return err
	}
	key := fileKey(sess.sid, fid)
	prog := func(n int64) {
		sess.srv.fileProgress(FileProgress{Key: key, Name: name, Peer: sess.name, N: n, Size: size})
	}
	prog(0)
	defer sess.srv.fileProgress(FileProgress{Key: key, End: true})
	rep := time.Now()
	buf := make([]byte, fileChunk)
	var sent, acked int64
	errCanceled := errors.New("Karşı taraf dosyayı iptal etti.")
	for sent < size {
		select { // iptal geldiyse pencere dolmadan da dur
		case n := <-acks:
			if n < 0 {
				return errCanceled
			}
			acked = max(acked, n)
		default:
		}
		for sent-acked > fileWindow {
			select {
			case n := <-acks:
				if n < 0 {
					return errCanceled
				}
				acked = max(acked, n)
			case <-time.After(60 * time.Second):
				return errors.New("Karşı taraf dosyayı almıyor.")
			}
		}
		n, err := io.ReadFull(r, buf[:min(int64(len(buf)), size-sent)])
		if err != nil {
			sess.c.WriteJSON(ctx, map[string]any{"t": "fx", "fid": fid})
			return err
		}
		if err := sess.c.WriteJSON(ctx, map[string]any{"t": "fc", "fid": fid, "n": sent, "data": base64.StdEncoding.EncodeToString(buf[:n])}); err != nil {
			return err
		}
		sent += int64(n)
		if time.Since(rep) >= progressEvery {
			rep = time.Now()
			prog(acked) // karşı tarafın aldığı (onayladığı) kadar
		}
	}
	return sess.c.WriteJSON(ctx, map[string]any{"t": "fe", "fid": fid})
}

// sendMeetingState: sonradan katılana süren toplantı durumunu (gizlilik, sunum, paylaşılan ekran) bildirir.
func (s *Server) sendMeetingState(ctx context.Context, sess *session) {
	s.mu.Lock()
	privacy, presenter, stageBy, stageID, stageKey := s.privacy, s.presenter, s.stageBy, s.stageID, s.stageKey
	history := append([]ChatMsg(nil), s.chatLog...)
	pname, sname := "", ""
	if m := s.sessions[presenter]; m != nil {
		pname = m.name
	}
	if m := s.sessions[stageBy]; m != nil {
		sname = m.name
	}
	s.mu.Unlock()
	for _, m := range history { // sonradan katılan, sohbetin geçmişini de görür
		sess.c.WriteJSON(ctx, map[string]any{"t": "chat", "id": m.ID, "n": m.Name, "c": m.Color, "text": m.Text, "ts": m.TS})
	}
	if privacy {
		sess.c.WriteJSON(ctx, map[string]any{"t": "privacy", "on": true})
	}
	if presenter != 0 {
		sess.c.WriteJSON(ctx, map[string]any{"t": "follow", "id": presenter, "n": pname, "on": true})
	}
	if stageBy != 0 && stageBy != sess.sid {
		sess.c.WriteJSON(ctx, map[string]any{"t": "stage", "id": stageID, "pw": stageKey, "n": sname, "by": stageBy})
	}
}

// KickGuests, toplantı anahtarıyla bağlanmış herkesin bağlantısını keser (paylaşım bitti).
func (s *Server) KickGuests() {
	go func() {
		s.endAll("Ekran paylaşımı bitti.", func(m *member) bool { return m.sess != nil && m.sess.guest })
		s.dropResumes(func(e *resumeEntry) bool { return e.guestKey != "" })
	}()
}

// SetSpeaking, sesli görüşmede o an konuşanları herkese bildirir (0: bu bilgisayarın başındaki
// kişi). Sesleri bu bilgisayar karıştırdığı için kimin konuştuğunu yalnızca o bilir.
func (s *Server) SetSpeaking(ids []int) {
	if ids == nil {
		ids = []int{}
	}
	s.broadcast(map[string]any{"t": "speak", "ids": ids}, -1)
}
