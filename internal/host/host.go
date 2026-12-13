// Package host, bu bilgisayarı uzaktan kontrol için WebSocket üzerinden yayınlar.
// Bu handler cloudflared tüneli ile dışarı açılır; yerel UI API'si asla buraya eklenmemelidir.
package host

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"remotedesk/internal/capture"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/coder/websocket"
)

type Server struct {
	// Paylaşılan H.264 kodlayıcılar (monitör + kalite başına bir tane), bkz. videohub.go.
	vhubMu sync.Mutex
	vhubs  map[hubKey]*videoHub

	// Paylaşılan ses akışı (oyun modu), bkz. rtpaudio.go.
	amu  sync.Mutex
	ahub *audioHub

	// Auth şifreyi doğrular. pass boş değilse sabit şifrelerden biriyle (gözetimsiz erişim)
	// gelinmiştir; pass o şifrenin numarasıdır.
	Auth func(pw string) (ok bool, pass string)
	// Perms, bağlanan kişinin o anki izinlerini, nasıl girdiğine (Enter.How, Enter.Pass) göre
	// döner (oturum boyunca canlı okunur).
	Perms func(how, pass string) Perms
	// Browser, tünel adresinin tarayıcıda açılıp açılamayacağını söyler (nil: kapalı).
	// Açıksa "/" adresinde şifre soran izleme sayfası (WebFS'teki view.html) sunulur.
	Browser func() bool
	// OnRTC, bağlanan kişiden (sid) gelen sesli görüşme sinyalini (WebRTC) yerel arayüze iletir.
	OnRTC func(sid int, msg json.RawMessage)
	WebFS fs.FS
	// Confirm, şifresiz gelen bağlantı isteği için kullanıcıdan onay ister
	// (nil ise şifresiz istek kabul edilmez).
	Confirm func(ctx context.Context, remote, name string) bool
	// PasswordOnly true dönerse şifresiz bağlantı isteği (onay) kabul edilmez.
	PasswordOnly func() bool
	// OnSession, oturum başladığında/bittiğinde çağrılır (sid: oturum numarası).
	OnSession func(sid int, remote, name string, active bool)
	// MaxViewers, aynı anda bağlı olabilecek kişi sayısıdır (nil: 1). Toplantıda herkes
	// aynı ekranı görür; fare/klavye izni oturum başına kapatılabilir.
	MaxViewers func() int
	// OnChat, sohbete yeni mesaj gelince çağrılır (yerel arayüz için).
	OnChat func(ChatMsg)
	// OnPad, bağlanan kişiye sanal oyun kolu takılınca / çıkarılınca çağrılır.
	OnPad func(sid int, name string, on bool)
	// GameMode, oyun modu açık mı (H.264: düşük gecikme ayarları, yüksek bit hızı). nil: kapalı.
	GameMode func() bool
	// Displays, bağlananlara açılan monitörleri süzer (izin verilen monitörler, pencere
	// paylaşımında pencerenin monitörü). nil: hepsi. Boş liste dönerse ana monitör kalır.
	Displays func([]capture.Display) []capture.Display
	// OnAsk, bağlanan kişi bir izin istediğinde çağrılır (kind: "draw").
	OnAsk func(sid int, name, kind string)
	// OnFile, bağlanan kişiden bir dosya alınıp kaydedilince çağrılır.
	OnFile func(sid int, from, path string, size int64)
	// OnFiles, dosya listeleri değişince çağrılır: bağlananların sunduğu (indirilmeyi bekleyen)
	// dosyalar ve bu bilgisayarın paylaştıkları. fresh, yeni sunulan dosyadır (yoksa nil).
	OnFiles func(in []FileOffer, out []SharedFile, fresh *FileOffer)
	// OnFileProgress, süren dosya aktarımlarının durumunu bildirir (saniyede birkaç kez;
	// bitince ya da iptal edilince End ile bir kez daha).
	OnFileProgress func(p FileProgress)
	// OnPrivacy, gizlilik modu açılıp kapanınca çağrılır.
	OnPrivacy func(on bool)
	// FileDir, alınan dosyaların kaydedileceği klasör (nil: dosya alınmaz).
	FileDir func() string
	// Guest, pw bir toplantı anahtarıysa true döner: bu bilgisayar ekranını bir toplantıda
	// paylaşıyor, anahtarla gelenler onaysız ve yalnızca izleme izniyle bağlanır.
	Guest func(pw string) bool
	// OnStage, toplantıda biri ekranını açınca/kapatınca çağrılır (id boş: bitti).
	OnStage func(id, name string)
	// OnEnter, oturum başlarken (OnSession'dan önce) kimin nasıl geldiğini bildirir.
	OnEnter func(Enter)
	// OnFail, başarısız girişi bildirir (how: wrong = hatalı şifre, denied = reddedilen istek).
	OnFail func(remote, name, how string)
	// Wake, sabit şifreyle bağlanan izleyiciye verilecek uzaktan uyandırma bilgisi (nil: kapalı).
	Wake func() *WakeInfo
	// OnIdle, kimse bağlı kalmayınca (kopup dönmesi beklenen de yoksa) çağrılır.
	OnIdle func()
	// Video, H.264 için ffmpeg hazırsa yolunu ve kodlayıcıyı döner (nil olabilir).
	Video VideoInfo
	// Concurrent, "aynı anda kullanım" (simülasyon modu) açıksa true döner (nil olabilir).
	Concurrent func() bool

	mu         sync.Mutex
	sessions   map[int]*member // bağlı kişiler (sid -> oturum)
	nextSID    int
	board      fileBoard // dosya listesi
	ink        inkStore  // ekrana çizimler (sonradan katılana da gönderilir)
	privacy    bool      // gizlilik modu açık
	privacyBy  int       // açan kişi (ayrılınca kapanır)
	presenter  int       // monitörünü herkesin takip ettiği kişi (0: yok)
	stageBy    int       // ekranını toplantıya açan kişi (0: yok)
	stageID    string
	stageKey   string
	chatLog    []ChatMsg // toplantının sohbet geçmişi (herkes çıkınca silinir)
	fails      int
	lockUntil  time.Time
	unauthed   int                     // henüz şifresini göndermemiş bağlantı sayısı
	resumes    map[string]*resumeEntry // kopanların dönüş anahtarları (resume.go)
	rtcPending int                     // el sıkışmadaki WebRTC bağlantıları
	lastReq    time.Time
}

// allowRequest: şifresiz bağlantı isteklerini sınırlar (karşı tarafı onay pencereleriyle
// boğmamak için en çok 5 saniyede bir).
func (s *Server) allowRequest() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.lastReq) < 5*time.Second {
		return false
	}
	s.lastReq = time.Now()
	return true
}

// maxUnauthed: aynı anda şifre aşamasında bekleyebilecek bağlantı sayısı. Tünel adresini
// bilen biri yüzlerce bağlantı açıp kaynak tüketemesin ve kilidi paralel denemelerle aşamasın.
const maxUnauthed = 8

func (s *Server) enterAuth() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unauthed >= maxUnauthed {
		return false
	}
	s.unauthed++
	return true
}

func (s *Server) leaveAuth() {
	s.mu.Lock()
	s.unauthed--
	s.mu.Unlock()
}

// tryAuth, kilit kontrolü + şifre doğrulama + hata sayımını tek kilit altında yapar:
// paralel bağlantılar 5 deneme sınırını aşamaz.
func (s *Server) tryAuth(pw string) (ok bool, pass string, locked bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().Before(s.lockUntil) {
		return false, "", true
	}
	if ok, pass := s.Auth(pw); ok {
		s.fails = 0
		return true, pass, false
	}
	s.fails++
	if s.fails >= 5 {
		s.fails = 0
		s.lockUntil = time.Now().Add(time.Minute)
	}
	return false, "", false
}

// Enter, başlayan bir oturumun bilgisidir.
type Enter struct {
	SID          int
	First        int // kopup döndüyse ilk oturum numarası, yoksa 0
	Name, Remote string
	Kind         string // tunnel | direct
	How          string // fixed | password | request | meeting
	Pass         string // How == fixed: hangi sabit şifre (numarası)
}

// WakeInfo: bilgisayar uyurken onu uyandırmak için gerekenler (bkz. app/wake.go).
type WakeInfo struct {
	MACs []string `json:"macs"`
	Key  string   `json:"key"`
}

// Perms, bağlanan kişinin neleri yapabileceğidir.
type Perms struct {
	Control   bool `json:"control"`   // fare ve klavye
	Clipboard bool `json:"clipboard"` // pano paylaşımı (iki yönlü)
	Files     bool `json:"files"`     // bağlanan kişi bu bilgisayara dosya gönderebilir
	Draw      bool `json:"draw"`      // ekrana çizim ve işaret etme (varsayılan kapalı; kişi izin ister)
	AutoFiles bool `json:"autoFiles"` // gönderdiği dosyalar sorulmadan indirilir
	Lock      bool `json:"lock"`      // kilit ekranını ve yönetici onayını görür, kullanır (internal/secure)
	Hidden    bool `json:"hidden"`    // gizlenen ve tıklanamayan programları görür, kullanır
}

type message struct {
	T      string          `json:"t"`
	Pw     string          `json:"pw,omitempty"`
	Resume string          `json:"resume,omitempty"` // kopan bağlantıya dönüş anahtarı (resume.go)
	X      int             `json:"x,omitempty"`
	Y      int             `json:"y,omitempty"`
	B      int             `json:"b,omitempty"`
	D      bool            `json:"d,omitempty"`
	DX     int             `json:"dx,omitempty"`
	DY     int             `json:"dy,omitempty"`
	C      string          `json:"c,omitempty"`
	V      int             `json:"v,omitempty"`
	I      int             `json:"i,omitempty"`
	H264   bool            `json:"h264,omitempty"`
	Codec  string          `json:"codec,omitempty"`
	TS     float64         `json:"ts,omitempty"`
	Text   string          `json:"text,omitempty"`
	Name   string          `json:"name,omitempty"`
	Ch     string          `json:"ch,omitempty"`    // tuşun ürettiği karakter (simülasyon modu için)
	RTC    json.RawMessage `json:"rtc,omitempty"`   // sesli görüşme sinyali (WebRTC)
	Caret  bool            `json:"caret,omitempty"` // dokunmatik: bu tıklamadan sonra yazı alanı kontrolü iste
	// Ekrana çizim
	K    int    `json:"k,omitempty"`    // çizgi numarası (izleyiciye göre)
	Tool string `json:"tool,omitempty"` // pen | laser
	Col  string `json:"col,omitempty"`
	Wd   int    `json:"wd,omitempty"`
	P    []int  `json:"p,omitempty"`
	E    bool   `json:"e,omitempty"`
	// Toplantı
	On   bool   `json:"on,omitempty"`
	FID  string `json:"fid,omitempty"`
	OID  string `json:"oid,omitempty"` // dosya listesindeki numara
	Size int64  `json:"size,omitempty"`
	N    int64  `json:"n,omitempty"`
	Data string `json:"data,omitempty"`
	// Dosya yapıştırma (izleyicide Ctrl+V): aynı gruptaki PN dosya gelince bu bilgisayarın
	// panosuna konup Ctrl+V basılır.
	Paste string `json:"paste,omitempty"`
	PN    int    `json:"pn,omitempty"`
	ID    string `json:"id,omitempty"`
	Info  string `json:"info,omitempty"` // izleyicinin sayfa sürümü, tarayıcısı, video alıcısı (günlük için)
	// Oyun kolu ("pad"): B düğme maskesi, tetikler 0-255, çubuklar -32768..32767
	LT int `json:"lt,omitempty"`
	RT int `json:"rt,omitempty"`
	LX int `json:"lx,omitempty"`
	LY int `json:"ly,omitempty"`
	RX int `json:"rx,omitempty"`
	RY int `json:"ry,omitempty"`
}

// cleanName, viewer'ın gönderdiği adı ekranda gösterilebilir hale getirir.
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > 32 {
		s = string(r[:32])
	}
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", s.handleWS)
	// Tarayıcıdan erişim: yalnızca izleme sayfası ve onun dosyaları sunulur
	// (yerel arayüz ve API asla buradan sunulmaz).
	page := func(name, ctype string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !s.browserAllowed() || s.WebFS == nil {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusForbidden)
				w.Write([]byte(browserOff))
				return
			}
			b, err := fs.ReadFile(s.WebFS, name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", ctype)
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Write(b)
		}
	}
	mux.HandleFunc("GET /{$}", page("view.html", "text/html; charset=utf-8"))
	for _, js := range []string{"view.js", "view-pad.js", "view-padedit.js", "view-clip.js", "view-ink.js", "view-files.js", "view-boot.js", "tip.js", "i18n.js", "i18n-en.js", "translate.js"} {
		mux.HandleFunc("GET /"+js, page(js, "text/javascript; charset=utf-8"))
	}
	mux.HandleFunc("GET /style.css", page("style.css", "text/css; charset=utf-8"))
	mux.HandleFunc("GET /rtc.js", page("rtc.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /titlebar.js", page("titlebar.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("GET /icon.png", page("icon.png", "image/png"))
	mux.HandleFunc("GET /manifest.webmanifest", page("manifest.webmanifest", "application/manifest+json"))
	// WebRTC el sıkışması (sunucusuz modda tünel üzerinden; sunuculu modda buluşma sunucusu
	// üzerinden HandleOffer doğrudan çağrılır).
	mux.HandleFunc("POST /rtc", func(w http.ResponseWriter, r *http.Request) {
		if fromBrowser(r) {
			http.Error(w, "yalnızca uygulama", http.StatusForbidden)
			return
		}
		var body struct {
			SDP string `json:"sdp"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil || body.SDP == "" {
			http.Error(w, "geçersiz istek", 400)
			return
		}
		ans, err := s.HandleOffer(body.SDP)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"sdp": ans})
	})
	mux.HandleFunc("/", http.NotFound)
	return mux
}

const browserOff = `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Meetdesk</title><body style="margin:0;min-height:100vh;display:grid;place-items:center;background:#111113;color:#b0b4ba;font:15px system-ui,sans-serif;text-align:center;padding:24px">
<div><div style="font-size:18px;font-weight:600;color:#edeef0;margin-bottom:8px">Tarayıcıdan erişim kapalı</div>
Bu bilgisayara yalnızca Meetdesk uygulamasıyla bağlanılabilir.</div></body>`

func (s *Server) browserAllowed() bool { return s.Browser != nil && s.Browser() }

// fromBrowser: bağlantı tünel adresinde açılmış bir web sayfasından mı geliyor?
// Uygulamanın izleme penceresi yerel adresten (127.0.0.1) bağlanır. Not: Origin başlığını
// tarayıcı dışı bir istemci taklit edebilir; asıl koruma şifredir, bu ayar tarayıcıyla
// erişimi kapatır.
func fromBrowser(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	if err != nil {
		return true
	}
	h := u.Hostname()
	return h != "127.0.0.1" && h != "localhost" && h != "::1"
}

// member, bağlı bir kişidir. sess, onay/şifre aşaması bitip oturum başlayınca dolar.
type member struct {
	first  int    // ilk oturum numarası (kopup dönünce değişmez)
	how    string // nasıl girdi (Enter.How)
	pass   string // Enter.Pass
	cancel context.CancelFunc
	sess   *session
	name   string
	remote string
	color  string        // kişiye atanan renk (çizim, işaret, sohbet)
	done   chan struct{} // oturum bütünüyle bitti
	ended  bool          // bağlantısı bilerek kesildi: geri dönemez
	resume *resumeEntry
}

// palette: bağlanan kişilere sırayla atanan renkler.
var palette = []string{"#ff453a", "#0a84ff", "#32d74b", "#ffd60a", "#bf5af2", "#ff9f0a", "#64d2ff", "#ff375f", "#30d5c8", "#ac8e68"}

// pickColor, bağlı kişilerde kullanılmayan ilk rengi seçer (s.mu tutulurken).
func (s *Server) pickColor() string {
	used := map[string]bool{}
	for _, m := range s.sessions {
		used[m.color] = true
	}
	for _, c := range palette {
		if !used[c] {
			return c
		}
	}
	return palette[s.nextSID%len(palette)]
}

// SessionColor, bir kişinin rengini döner.
func (s *Server) SessionColor(sid int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.sessions[sid]; m != nil {
		return m.color
	}
	return ""
}

// SessionHow, kişinin nasıl girdiğini döner (Enter.How, Enter.Pass).
func (s *Server) SessionHow(sid int) (how, pass string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.sessions[sid]; m != nil {
		return m.how, m.pass
	}
	return "", ""
}

// SendRTC, yerel arayüzden gelen sesli görüşme sinyalini sid numaralı kişiye iletir.
func (s *Server) SendRTC(sid int, msg json.RawMessage) error {
	sess := s.session(sid)
	if sess == nil {
		return errors.New("aktif oturum yok")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return sess.c.WriteJSON(ctx, map[string]any{"t": "rtc", "rtc": msg})
}

func (s *Server) session(sid int) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.sessions[sid]; m != nil {
		return m.sess
	}
	return nil
}

// live, oturumu başlamış kişilerdir.
func (s *Server) live() map[int]*session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[int]*session, len(s.sessions))
	for id, m := range s.sessions {
		if m.sess != nil {
			out[id] = m.sess
		}
	}
	return out
}

// Kick tüm oturumları sonlandırır.
func (s *Server) Kick() { s.KickAll("Bağlantın karşı taraftan kesildi.") }

// KickAll tüm oturumları, bağlananlara nedenini söyleyerek sonlandırır.
func (s *Server) KickAll(msg string) {
	s.endAll(msg, nil)
	s.dropResumes(nil)
}

// KickHow, bir giriş türüyle (ör. kapatılan değişken şifreyle) bağlı olanları ve onların
// dönüş kayıtlarını düşürür.
func (s *Server) KickHow(how, msg string) {
	s.endAll(msg, func(m *member) bool { return m.how == how })
	s.dropResumes(func(e *resumeEntry) bool { return e.how == how })
}

// KickSession, tek bir kişinin bağlantısını keser.
func (s *Server) KickSession(sid int) bool {
	s.mu.Lock()
	m := s.sessions[sid]
	s.mu.Unlock()
	if m == nil {
		return false
	}
	s.end(m, "Bağlantın karşı taraftan kesildi.")
	return true
}

// SetDraw, tek bir kişinin çizim/işaret iznini açar ya da kapatır (genel ayardan bağımsız).
func (s *Server) SetDraw(sid int, on bool) bool {
	sess := s.session(sid)
	if sess == nil {
		return false
	}
	if on {
		sess.drawSet.Store(1)
	} else {
		sess.drawSet.Store(2)
	}
	sess.pokeLoop() // izin durumu izleyiciye gitsin
	s.sendPeople()
	return true
}

// DrawAllowed, kişinin o anki çizim izni.
func (s *Server) DrawAllowed(sid int) bool {
	if sess := s.session(sid); sess != nil {
		return sess.allowed().Draw
	}
	return false
}

// Notice, tek bir kişiye kısa bir bildirim gönderir.
func (s *Server) Notice(sid int, msg string) {
	if sess := s.session(sid); sess != nil {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			sess.notice(ctx, msg)
		}()
	}
}

// SetControl, tek bir kişinin fare/klavye iznini açar ya da kapatır (genel izin kapalıysa
// açmak bir şey değiştirmez).
func (s *Server) SetControl(sid int, on bool) bool {
	sess := s.session(sid)
	if sess == nil {
		return false
	}
	sess.noControl.Store(!on)
	s.sendPeople()
	return true
}

// broadcast, bir mesajı (except hariç) tüm oturumlara gönderir.
func (s *Server) broadcast(msg any, except int) {
	for id, sess := range s.live() {
		if id == except {
			continue
		}
		go func(sess *session) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			sess.c.WriteJSON(ctx, msg)
		}(sess)
	}
}

// sendPeople, herkese bağlı kişilerin listesini gönderir (toplantıda kimler var).
func (s *Server) sendPeople() {
	type person struct {
		ID      int    `json:"id"`
		Name    string `json:"name"`
		Color   string `json:"color"`
		Control bool   `json:"control"`
		Draw    bool   `json:"draw"`
	}
	// İzinler s.mu dışında okunur: allowed() uygulamanın kilidini alır; ters sırada kilit
	// (uygulama -> sunucu) alan yollarla kilitlenme olmasın.
	type entry struct {
		id          int
		name, color string
		sess        *session
	}
	s.mu.Lock()
	var es []entry
	for id, m := range s.sessions {
		if m.sess != nil {
			es = append(es, entry{id, m.name, m.color, m.sess})
		}
	}
	s.mu.Unlock()
	list := []person{}
	for _, e := range es {
		p := e.sess.allowed()
		list = append(list, person{e.id, e.name, e.color, p.Control, p.Draw})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	for id, sess := range s.live() {
		go func(id int, sess *session) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			sess.c.WriteJSON(ctx, map[string]any{"t": "people", "list": list, "me": id})
		}(id, sess)
	}
}

func remoteAddr(r *http.Request) string {
	if ip := r.Header.Get("Cf-Connecting-Ip"); ip != "" {
		return ip
	}
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	if fromBrowser(r) && !s.browserAllowed() {
		http.Error(w, "Tarayıcıdan erişim kapalı.", http.StatusForbidden)
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Viewer farklı bir origin'den (yerel UI) bağlanır; yetkilendirme şifre ile yapılır.
		InsecureSkipVerify: true,
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(maxClipBytes * 3) // pano metni JSON içinde kaçışlı gelebilir
	s.serve(wsConn{c}, remoteAddr(r))
}

// serve, bağlantı türünden (WebSocket / WebRTC) bağımsız oturum akışıdır:
// şifre ya da onay, tek oturum kuralı, oturum.
func (s *Server) serve(c Conn, remote string) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var name string
	var err error

	if !s.enterAuth() {
		sendErr(ctx, c, "Sunucu meşgul. Biraz sonra tekrar dene.")
		return
	}
	actx, acancel := context.WithTimeout(ctx, 10*time.Second)
	var m message
	err = c.ReadJSON(actx, &m)
	acancel()
	if err != nil || m.T != "auth" {
		s.leaveAuth()
		return
	}
	// Kopan bağlantıya dönüş: anahtar 256 bit rastgele ve tek kullanımlık, şifre ve onay sorulmaz.
	var back *resumeEntry
	if m.Resume != "" {
		s.leaveAuth()
		if back = s.takeResume(m.Resume); back == nil {
			wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
			c.WriteJSON(wctx, map[string]string{"t": "err", "code": "resume", "msg": "Bağlantının süresi doldu. Yeniden bağlan."})
			wcancel()
			c.Close("")
			return
		}
		defer s.dropPad(back) // oturum başlamadan vazgeçilirse kol takılı kalmasın
	}
	// Şifresiz bağlantı = istek: karşı tarafta "Kabul et / Reddet" çıkar.
	// Şifreyle (tek kullanımlık ya da sabit) gelen doğrudan bağlanır.
	request := m.Pw == "" && back == nil
	var ok, locked bool
	var pass string // sabit şifreyle geldiyse hangisi
	// Toplantı anahtarıyla gelen (bu bilgisayar ekranını toplantıda paylaşıyor): onaysız,
	// yalnızca izleme.
	guestKey := ""
	if back != nil {
		guestKey = back.guestKey
	} else if !request && s.Guest != nil && s.Guest(m.Pw) {
		guestKey = m.Pw
	}
	guest := guestKey != ""
	if guest || back != nil {
		ok = true
	} else if !request {
		ok, pass, locked = s.tryAuth(m.Pw)
	}
	if !request && !ok && !locked {
		log.Printf("hatalı şifre denemesi: %s", remote)
		time.Sleep(time.Second) // bu bağlantı şifre aşaması kotasını tutmaya devam eder
	}
	if back == nil {
		s.leaveAuth()
	}
	name = cleanName(m.Name)
	if back != nil {
		name = back.name
	}
	if name == "" {
		name = "Uzak kullanıcı"
	}

	if locked {
		sendErr(ctx, c, "Çok fazla hatalı deneme. Biraz sonra tekrar dene.")
		return
	}
	if !request && !ok {
		if s.OnFail != nil {
			s.OnFail(remote, name, "wrong")
		}
		sendErr(ctx, c, "Şifre yanlış.")
		return
	}
	if request {
		if s.Confirm == nil {
			sendErr(ctx, c, "Bu bilgisayar şifresiz bağlantı isteği kabul etmiyor. Şifreyle bağlan.")
			return
		}
		if s.PasswordOnly != nil && s.PasswordOnly() {
			sendErr(ctx, c, "Bu bilgisayar yalnızca şifreyle bağlantı kabul ediyor. Şifreyi sor.")
			return
		}
		if !s.allowRequest() {
			sendErr(ctx, c, "Çok sık bağlantı isteği gönderildi. Biraz sonra tekrar dene.")
			return
		}
	}

	color := ""
	if back != nil {
		color = back.color
	}
	sid, mb := s.claim(cancel, name, remote, color)
	if mb == nil {
		if s.maxViewers() <= 1 {
			sendErr(ctx, c, "Bu bilgisayara şu anda başka biri bağlı.")
		} else {
			sendErr(ctx, c, "Bu bilgisayara bağlanabilecek kişi sayısı doldu.")
		}
		return
	}
	defer s.release(sid)

	if request {
		c.WriteJSON(ctx, map[string]string{"t": "wait"})
		if !s.Confirm(ctx, remote, name) {
			if s.OnFail != nil {
				s.OnFail(remote, name, "denied")
			}
			sendErr(ctx, c, "Bağlantı karşı tarafça reddedildi.")
			return
		}
	}

	log.Printf("oturum başladı: %s (%s, %s)", remote, name, map[string]string{"tunnel": "tünel", "direct": "doğrudan"}[c.Kind()])
	if info := cleanText(m.Info, 300); info != "" {
		rtp := "yok"
		if dc, ok := c.(interface{ rtp() *rtpVideo }); ok && dc.rtp() != nil {
			rtp = "var"
		}
		log.Printf("izleyici: %s · video izi: %s", info, rtp)
	}
	sess := newSession(c, s.Video, m.H264)
	sess.name = name
	sess.sid = sid
	sess.srv = s
	sess.concurrent = s.Concurrent
	sess.guest = guest
	if guest {
		sess.noControl.Store(true)
	}
	if back != nil {
		sess.noControl.Store(back.noControl)
		sess.drawSet.Store(back.drawSet)
		s.givePad(sess, back)
	}
	if s.OnRTC != nil {
		sess.onRTC = func(msg json.RawMessage) { s.OnRTC(sid, msg) }
	}
	enter := Enter{SID: sid, Name: name, Remote: remote, Kind: c.Kind(), How: "password"}
	switch {
	case back != nil:
		enter.First, enter.How, enter.Pass = back.first, back.how, back.pass
	case guest:
		enter.How = "meeting"
	case request:
		enter.How = "request"
	case pass != "":
		enter.How, enter.Pass = "fixed", pass
	}
	mb.first, mb.how, mb.pass = enter.First, enter.How, enter.Pass
	if s.Perms != nil {
		how, pass := enter.How, enter.Pass
		sess.perms = func() Perms { return s.Perms(how, pass) }
	}
	if mb.first == 0 {
		mb.first = sid
	}
	s.mu.Lock()
	mb.sess = sess
	s.mu.Unlock()
	if s.OnEnter != nil {
		s.OnEnter(enter)
	}
	if s.OnSession != nil {
		s.OnSession(sid, remote, name, true)
		defer s.OnSession(sid, remote, name, false)
	}
	defer s.park(sess, mb) // OnSession(false) ve release'den önce: dönüşü bekleniyor mu bilinsin
	s.issueResume(ctx, sess, mb, guestKey)
	s.sendPeople()
	defer func() {
		// Ayrılan kişi listeden düşsün, kalanlara güncel liste gitsin.
		s.mu.Lock()
		mb.sess = nil
		s.mu.Unlock()
		s.filesGone(sess)
		s.sessionGone(sid)
		s.sendPeople()
	}()
	s.ink.replay(ctx, sess)
	s.sendMeetingState(ctx, sess)
	if enter.How == "fixed" && s.Wake != nil {
		if w := s.Wake(); w != nil {
			c.WriteJSON(ctx, map[string]any{"t": "wake", "macs": w.MACs, "key": w.Key})
		}
	}
	if back != nil {
		log.Printf("koptuğu yerden devam ediyor: %s", remote)
	} else if request {
		log.Printf("bağlantı isteği kabul edildi: %s", remote)
	} else {
		log.Printf("şifreyle bağlanıldı: %s", remote)
	}
	if m.V >= 10 && m.V <= 95 {
		sess.quality.Store(int32(m.V))
	}
	err = sess.run(ctx)
	log.Printf("oturum bitti: %s (%v)", remote, err)
	c.Close("")
}

func sendErr(ctx context.Context, c Conn, msg string) {
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c.WriteJSON(wctx, map[string]string{"t": "err", "msg": msg})
	c.Close("")
}

func (s *Server) maxViewers() int {
	if s.MaxViewers == nil {
		return 1
	}
	return min(max(s.MaxViewers(), 1), 30)
}

// claim, yeni bir kişi için yer ayırır; yer yoksa nil döner. color boşsa yeni renk seçilir.
func (s *Server) claim(cancel context.CancelFunc, name, remote, color string) (sid int, mb *member) {
	limit := s.maxViewers()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sessions) >= limit {
		return 0, nil
	}
	if s.sessions == nil {
		s.sessions = map[int]*member{}
	}
	s.nextSID++
	if color == "" {
		color = s.pickColor()
	}
	mb = &member{cancel: cancel, name: name, remote: remote, color: color, done: make(chan struct{})}
	s.sessions[s.nextSID] = mb
	return s.nextSID, mb
}

func (s *Server) release(sid int) {
	s.mu.Lock()
	m := s.sessions[sid]
	delete(s.sessions, sid)
	s.mu.Unlock()
	if m != nil {
		close(m.done)
	}
	s.idleCheck() // herkes çıkınca (dönmesi beklenen de yoksa) çizimler ve sohbet silinir
}

// gameMode, oyun modunun açık olup olmadığını döner (srv nil olabilir: testler).
func (s *Server) gameMode() bool { return s != nil && s.GameMode != nil && s.GameMode() }

// displays, bu bilgisayarın monitörlerinden bağlananlara açık olanları döner.
func (s *Server) displays() ([]capture.Display, error) {
	ds, err := capture.Displays()
	if err != nil || s == nil || s.Displays == nil {
		return ds, err
	}
	if f := s.Displays(ds); len(f) > 0 {
		return f, nil
	}
	return []capture.Display{ds[capture.PrimaryIndex(ds)]}, nil
}
