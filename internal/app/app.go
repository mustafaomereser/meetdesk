// Package app; host sunucusunu, cloudflared tünelini ve yerel web arayüzünü birbirine bağlar.
package app

import (
	"remotedesk/internal/i18n"

	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"remotedesk/internal/hub"
	"remotedesk/internal/update"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"remotedesk/internal/capture"
	"remotedesk/internal/clipboard"
	"remotedesk/internal/host"
	"remotedesk/internal/input"
	"remotedesk/internal/secure"
	"remotedesk/internal/sysutil"
	"remotedesk/internal/tray"
	"remotedesk/internal/tunnel"
	"remotedesk/internal/video"
	"remotedesk/web"
)

// AppName, uygulamanın kullanıcıya görünen adıdır.
const AppName = "Meetdesk"

const WindowTitle = AppName

type Options struct {
	DataDir    string
	Headless   bool
	AutoAccept bool
	NoTunnel   bool
	Password   string
	Concurrent bool
	// AutoStart: oturum açılınca sistem tarafından başlatıldı (pencere simge durumunda açılır).
	AutoStart bool
	// Server: buluşma sunucusunun adresi (https://…). Boşsa kalıcı ID / cihaz listesi kapalıdır.
	Server string
	// UpdateRepo: güncellemelerin denetlendiği GitHub deposu ("sahip/ad"). Boşsa kapalı.
	UpdateRepo string
	// Version: çalışan sürüm (güncelleme karşılaştırması için).
	Version string
}

// Session, bu bilgisayara bağlı bir kişidir (toplantıda birden fazla olabilir).
type Session struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Remote  string `json:"remote"`
	Since   int64  `json:"since"`
	Control bool   `json:"control"` // fare/klavye izni (oturum başına)
	Draw    bool   `json:"draw"`    // ekrana çizim ve işaret izni
	Color   string `json:"color"`   // kişiye atanan renk
	How     string `json:"how"`     // nasıl girdi: fixed | password | request | meeting
	Pass    string `json:"pass"`    // sabit şifreyle girdiyse hangisi (numarası)
}

type Pending struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Remote  string `json:"remote"`
	Expires int64  `json:"expires"`
}

// Perms, macOS'taki Ekran Kaydı / Erişilebilirlik izinlerinin durumudur.
type Perms struct {
	Needed     bool `json:"needed"` // bu platformda izin gerekiyor mu
	Screen     bool `json:"screen"`
	Input      bool `json:"input"`
	CanRestart bool `json:"canRestart"`
}

// State, arayüze SSE ile gönderilen anlık durumdur.
// CallIn, ana pencerenin bildirdiği gelen sesli görüşme isteğidir.
type CallIn struct {
	SID  int    `json:"sid"`
	Name string `json:"name"`
}

type State struct {
	Tunnel      string              `json:"tunnel"` // starting | downloading | on | error
	TunnelMsg   string              `json:"tunnelMsg"`
	ID          string              `json:"id"`
	Password    string              `json:"password"`
	AutoAccept  bool                `json:"autoAccept"`
	Concurrent  bool                `json:"concurrent"` // aynı anda kullanım (simülasyon modu)
	Sessions    []Session           `json:"sessions"`
	Chat        []host.ChatMsg      `json:"chat"`
	Received    []RecvFile          `json:"received"`    // bağlananlardan alınan dosyalar
	Offers      []host.FileOffer    `json:"offers"`      // bağlananların sunduğu, indirilmeyi bekleyen dosyalar
	Shared      []host.SharedFile   `json:"shared"`      // bu bilgisayarın paylaştığı dosyalar
	Transfers   []host.FileProgress `json:"transfers"`   // süren dosya aktarımları
	Privacy     bool                `json:"privacy"`     // gizlilik modu (ekran karartıldı)
	Stage       string              `json:"stage"`       // toplantıda ekranını paylaşan kişi (boş: yok)
	Speaking    []int               `json:"speaking"`    // sesli görüşmede o an konuşanlar (0: bu bilgisayar)
	QuitOnClose bool                `json:"quitOnClose"` // ana pencere kapanınca uygulamadan çık
	Tray        bool                `json:"tray"`        // bildirim alanı simgesi var (Windows)
	MaxViewers  int                 `json:"maxViewers"`
	Pending     *Pending            `json:"pending"`
	Perms       Perms               `json:"perms"`
	Video       string              `json:"video"` // starting | downloading | on | error
	VideoMsg    string              `json:"videoMsg"`

	// Buluşma sunucusu: kalıcı cihaz ID'si ve bağlantı durumu.
	DeviceID string `json:"deviceId"`
	Hub      string `json:"hub"` // "" (kapalı) | connecting | online | error
	HubMsg   string `json:"hubMsg"`

	// Online: gelen bağlantılara açık mı (sunucuya bağlı / tünel açık).
	Online        bool       `json:"online"`
	OnlineAtStart bool       `json:"onlineAtStart"`
	Access        Access     `json:"access"`        // giriş türüne göre yetkiler (access.go)
	FixedPassword bool       `json:"fixedPassword"` // sabit şifre var mı (şifrelerin kendisi gönderilmez)
	Passwords     []PassInfo `json:"passwords"`     // sabit şifrelerin adları ve yetkileri
	AllowBrowser  bool       `json:"allowBrowser"`
	Server        string     `json:"server"` // buluşma sunucusu (tarayıcı adresi için)

	Elevated   bool        `json:"elevated"`   // Windows: yönetici olarak çalışıyor
	CanElevate bool        `json:"canElevate"` // "Yönetici olarak yeniden başlat" sunulabilir
	Version    string      `json:"version"`
	Update     *UpdateInfo `json:"update"`
	UpdCheck   string      `json:"updCheck"`  // güncelleme denetimi: checking | ok | error
	AutoStart  bool        `json:"autoStart"` // bilgisayar açılınca (oturum açılınca) başlar

	HiddenApps    []HiddenApp `json:"hiddenApps"`    // bağlananlara karartılan programlar
	PasswordOnly  bool        `json:"passwordOnly"`  // şifresiz bağlantı isteği kabul edilmez
	TempPass      bool        `json:"tempPass"`      // değişken şifre açık (kapalıyken onunla girilemez)
	Lang          string      `json:"lang"`          // geçerli arayüz dili (tr / en)
	LangSetting   string      `json:"langSetting"`   // ayardaki dil ("" otomatik)
	TranslateKey  bool        `json:"translateKey"`  // sohbet çevirisi için API anahtarı girilmiş (anahtarın kendisi gönderilmez)
	CallIn        *CallIn     `json:"callIn"`        // gelen sesli görüşme isteği (sağ alttaki panelde)
	Asks          []Ask       `json:"asks"`          // bekleyen izin istekleri (ör. çizim)
	HideSupported bool        `json:"hideSupported"` // program gizleme bu sistemde var mı
	ShareWin      *ShareWin   `json:"shareWin"`      // yalnızca paylaşılan pencere (nil: bütün ekran)
	ShareWinOK    bool        `json:"shareWinOk"`    // pencere paylaşma bu sistemde var mı

	GameMode  bool      `json:"gameMode"`  // oyun modu (düşük gecikmeli görüntü)
	AllowWake bool      `json:"allowWake"` // uzaktan uyandırma açık
	ShowSelf  bool      `json:"showSelf"`  // Meetdesk pencereleri bağlananlara görünüyor
	Pad       PadInfo   `json:"pad"`       // sanal oyun kolu (ViGEmBus) durumu
	Pads      []PadUser `json:"pads"`      // şu an sanal kol kullanan bağlı kişiler
}

type App struct {
	opts Options
	host *host.Server
	hist history // bağlantı geçmişi (history.go)

	mu      sync.Mutex
	st      State
	subs    map[chan []byte]struct{}
	pending map[string]chan bool

	clients    int
	everClient bool
	lastLeave  time.Time

	hostAddr string
	uiAddr   string
	browser  *exec.Cmd

	ffmpegBin string // mu ile korunur; kodlayıcı hazır olunca dolar
	ffmpegEnc string

	quit     chan struct{}
	quitOnce sync.Once

	tunnelReq chan bool // arayüzden "Tüneli aç / kapat"

	// uiToken: yerel arayüz API'sinin oturum anahtarı. Pencere "/?k=<anahtar>" ile açılır,
	// sunucu bunu çereze çevirir; çerezi olmayan (başka kullanıcı, başka süreç, başka site)
	// istekler /api/* uçlarına erişemez.
	uiToken string

	tunnelAuto   atomic.Bool  // tünel sunucu isteğiyle açıldı: boşta kalınca kapat
	tunnelNeeded atomic.Int64 // tünelin en son gerektiği an (unix ns)
	peers        peerStore

	set      Settings      // kalıcı ayarlar (mu ile korunur)
	dev      hub.Device    // sunucudaki kimlik (mu ile korunur)
	onlineCh chan struct{} // çevrimiçi durumu ya da ID değişti: sunucu bağlantısını yeniden değerlendir
	upd      *update.Release
	updWake  chan struct{} // ana pencere açıldı: güncelleme denetimi öne alınsın

	rtcSubs map[chan []byte]struct{} // sesli görüşme sinyali dinleyen ana pencere(ler)
	viewers viewerSet

	meetKeys map[string]time.Time // toplantı anahtarları (ekranımı paylaşıyorum), mu ile korunur
	trayOn   bool                 // bildirim alanı simgesi var: ana pencere kapanınca uygulama çalışmaya devam eder
	mainOpen atomic.Bool          // ana pencere açık
	openMin  atomic.Bool          // ana pencere bir sonraki açılışta simge durumunda (gelen arama)
	rtcQueue []rtcQueued          // ana pencere kapalıyken gelen görüşme sinyalleri
	bgNoted  atomic.Bool          // "arka planda çalışıyor" bildirimi gösterildi

	hubc         *hub.Client // sunucu bağlantısı (mu ile korunur)
	hubConnected bool
	teams        []hub.Team // üyesi olunan takımlar (mu ile korunur)
}

func New(o Options) *App {
	pw := o.Password
	if pw == "" {
		pw = genPassword()
	}
	a := &App{
		tunnelReq: make(chan bool, 4),
		updWake:   make(chan struct{}, 1),
		onlineCh:  make(chan struct{}, 1),
		rtcSubs:   map[chan []byte]struct{}{},
		uiToken:   randString(32, "abcdef0123456789"),
		opts:      o,
		subs:      map[chan []byte]struct{}{},
		pending:   map[string]chan bool{},
		quit:      make(chan struct{}),
		st: State{
			Tunnel: "starting", TunnelMsg: "Başlatılıyor…",
			Video: "starting", VideoMsg: "H.264 hazırlanıyor…",
			Password: pw, Version: o.Version, Server: o.Server,
			Elevated: sysutil.IsElevated(), CanElevate: sysutil.CanElevate(),
			AutoStart: sysutil.AutoStart(),
		},
	}
	a.set = a.loadSettings()
	input.PadDir = o.DataDir // oyun kolu DLL'i (yalnızca kol ilk kullanılınca çıkarılır)
	if o.AutoAccept {
		a.set.AutoAccept = true
	}
	if o.Concurrent {
		a.set.Concurrent = true
	}
	a.syncStateLocked()
	a.st.Online = a.set.OnlineAtStart || o.Headless
	a.host = &host.Server{
		Auth: a.checkPassword, Confirm: a.confirm, OnSession: a.onSession,
		Video: a.videoInfo, Concurrent: a.concurrent, Perms: a.permissions,
		Browser: a.browserAllowed, WebFS: web.FS, OnRTC: a.pushRTC, MaxViewers: a.maxViewers,
		OnChat: a.onChat, OnAsk: a.onAsk, OnFile: a.onFile, OnFileProgress: a.onFileProgress, OnFiles: a.onFiles, OnPrivacy: a.onPrivacy, FileDir: fileDir,
		Guest: a.isMeetingKey, PasswordOnly: a.passwordOnly, OnStage: a.onStage, GameMode: a.gameMode, OnPad: a.onPad, Displays: a.filterDisplays, OnIdle: a.onIdle,
		OnEnter: a.onEnter, OnFail: a.hist.fail, Wake: a.wakeInfo,
	}
	a.hist.load(o.DataDir)
	if secure.GetStatus().Supported {
		capture.Secure, input.SecureOn, input.SecureSend = secure.Grab, secure.Active, secure.Send
	}
	a.peers.load(o.DataDir)
	if sysutil.PermissionsNeeded() {
		sysutil.RequestPermissions()
		a.st.Perms = currentPerms()
		if !a.st.Perms.Screen {
			log.Printf("UYARI: Ekran Kaydı izni yok")
		}
		if !a.st.Perms.Input {
			log.Printf("UYARI: Erişilebilirlik izni yok")
		}
	}
	return a
}

func currentPerms() Perms {
	screen, input := sysutil.PermissionStatus()
	return Perms{Needed: true, Screen: screen, Input: input, CanRestart: sysutil.CanRestart()}
}

// permLoop, kullanıcı Sistem Ayarları'nda izin verdiğinde arayüzü günceller.
func (a *App) permLoop(ctx context.Context) {
	if !sysutil.PermissionsNeeded() {
		a.shareWinLoop(ctx)
		return
	}
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.shareWinCheck()
		p := currentPerms()
		a.mu.Lock()
		if p != a.st.Perms {
			a.st.Perms = p
			a.broadcastLocked()
		}
		a.mu.Unlock()
	}
}

func (a *App) Quit() { a.quitOnce.Do(func() { close(a.quit) }) }

func (a *App) Run() error {
	hl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	a.hostAddr = hl.Addr().String()
	go (&http.Server{Handler: a.host.Handler(), ReadHeaderTimeout: 10 * time.Second}).Serve(hl)
	log.Printf("host sunucusu: %s", a.hostAddr)

	ctx, cancel := context.WithCancel(context.Background())
	tunDone := make(chan struct{})
	go func() {
		a.tunnelLoop(ctx)
		close(tunDone)
	}()
	go a.hubLoop(ctx)
	go a.updateLoop(ctx)
	go a.videoSetup(ctx)
	go a.permLoop(ctx)
	go a.padWatch()
	go a.resumeLoop(ctx)

	if !a.opts.Headless {
		ul, err := listenUI()
		if err != nil {
			cancel()
			return err
		}
		a.uiAddr = ul.Addr().String()
		go (&http.Server{Handler: a.uiHandler(), ReadHeaderTimeout: 10 * time.Second}).Serve(ul)
		log.Printf("arayüz: http://%s/", a.uiAddr)
		go cleanSendTemp()
		a.startTray()
		// Sistemle başlatıldıysa ve tepsi simgesi varsa pencere açılmaz; simgeden açılır.
		if !(a.opts.AutoStart && a.trayOn) {
			a.openUI()
		}
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-a.quit:
	case <-sig:
	}
	log.Printf("kapatılıyor")
	tray.Stop()
	closePanel()
	if a.browser != nil {
		closeBrowser(a.browser)
	}
	a.host.KickAll("Karşı bilgisayarda Meetdesk kapatıldı.")
	a.host.UnshareFile("") // paylaşılan dosyaların geçici kopyaları silinsin
	cancel()
	select {
	case <-tunDone:
	case <-time.After(3 * time.Second):
	}
	return nil
}

// listenUI sabit bir port dener ki tarayıcı localStorage'ı (son bağlantılar) korunsun.
func listenUI() (net.Listener, error) {
	for p := 47800; p < 47810; p++ {
		if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p)); err == nil {
			return l, nil
		}
	}
	return net.Listen("tcp", "127.0.0.1:0")
}

// ---- durum yönetimi ----

func (a *App) update(f func(s *State)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f(&a.st)
	a.broadcastLocked()
}

func (a *App) broadcastLocked() {
	b, _ := json.Marshal(a.st)
	for ch := range a.subs {
		select {
		case ch <- b:
		default: // eski durumu at, yenisini koy
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- b:
			default:
			}
		}
	}
}

func (a *App) concurrent() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.set.Concurrent
}

func (a *App) onSession(sid int, remote, name string, active bool) {
	a.tunnelNeeded.Store(time.Now().UnixNano())
	if !active {
		a.hist.leave(sid)
		a.pushRTC(sid, json.RawMessage(`{"type":"bye"}`)) // oturum bitti: açık görüşme kapansın
	}
	var before, after int
	how, pass := a.host.SessionHow(sid)
	a.update(func(s *State) {
		before = len(s.Sessions)
		out := s.Sessions[:0:0]
		for _, x := range s.Sessions {
			if x.ID != sid {
				out = append(out, x)
			}
		}
		if active {
			out = append(out, Session{ID: sid, Name: name, Remote: remote, Since: time.Now().UnixMilli(), Control: true, Draw: a.set.perms(how, pass).Draw, How: how, Pass: pass, Color: a.host.SessionColor(sid)})
		} else {
			s.Asks = slices.DeleteFunc(s.Asks, func(x Ask) bool { return x.ID == sid })
		}
		s.Sessions = out
		after = len(out)
	})
	a.sessionsChanged(before, after)
}

// onEnter: geçmişe sabit şifrenin numarası yerine o anki adı yazılır.
func (a *App) onEnter(e host.Enter) {
	if e.Pass != "" {
		e.Pass = a.passName(e.Pass)
	}
	a.hist.enter(e)
}

// onIdle: kimse bağlı değil, kopup dönmesi beklenen de yok. Toplantı bitti.
func (a *App) onIdle() {
	a.update(func(s *State) {
		if len(s.Sessions) == 0 {
			s.Chat = nil
		}
	})
	sysutil.KeepAwake(a.sessionCount() > 0)
}

func (a *App) sessionCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.st.Sessions)
}

// setSessionControl, tek bir kişinin fare/klavye iznini değiştirir.
func (a *App) setSessionControl(sid int, on bool) bool {
	if !a.host.SetControl(sid, on) {
		return false
	}
	a.update(func(s *State) {
		for i := range s.Sessions {
			if s.Sessions[i].ID == sid {
				s.Sessions[i].Control = on
			}
		}
	})
	return true
}

func (a *App) confirm(ctx context.Context, remote, name string) bool {
	a.mu.Lock()
	if a.opts.Headless {
		auto := a.set.AutoAccept
		a.mu.Unlock()
		if !auto {
			log.Printf("%s isteği reddedildi: pencere yok (şifreyle bağlanılmalı)", remote)
		}
		return auto // -headless -autoaccept: test için şifresiz isteği de kabul et
	}
	id := randString(12, "abcdefghijklmnopqrstuvwxyz0123456789")
	ch := make(chan bool, 1)
	a.pending[id] = ch
	const timeout = 30 * time.Second
	a.st.Pending = &Pending{ID: id, Name: name, Remote: remote, Expires: time.Now().Add(timeout).UnixMilli()}
	a.broadcastLocked()
	a.mu.Unlock()

	go sysutil.Attention(WindowTitle)
	// İstek sağ alttaki küçük pencerede (oturum paneli) Kabul et / Reddet ile görünür: ana
	// pencere kapalı ya da arkada olsa da kaçmaz; ayrıca Windows bildirimi gönderilmez. Panel
	// yalnızca istek için açıldıysa ve kimse bağlanmadıysa istek bitince kapanır.
	openedForReq := a.trayOn && !panelOpen()
	if a.trayOn {
		go a.showPanel()
	}

	var ok bool
	select {
	case ok = <-ch:
	case <-time.After(timeout):
	case <-ctx.Done():
	}

	a.mu.Lock()
	delete(a.pending, id)
	if a.st.Pending != nil && a.st.Pending.ID == id {
		a.st.Pending = nil
	}
	a.broadcastLocked()
	nobody := len(a.st.Sessions) == 0
	a.mu.Unlock()
	if openedForReq && !ok && nobody {
		closePanel()
	}
	return ok
}

// ---- H.264 (ffmpeg) ----

func (a *App) videoInfo() (string, string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ffmpegBin, a.ffmpegEnc, a.ffmpegBin != "" && a.ffmpegEnc != ""
}

// videoSetup, ffmpeg'i bulur (yoksa indirir) ve çalışan bir H.264 kodlayıcı seçer.
// Hazır olana kadar oturumlar JPEG ile çalışır.
func (a *App) videoSetup(ctx context.Context) {
	bin := video.Find(a.opts.DataDir)
	if bin == "" {
		a.update(func(s *State) { s.Video, s.VideoMsg = "downloading", "ffmpeg indiriliyor…" })
		var err error
		bin, err = video.Download(ctx, a.opts.DataDir, func(done, total int64) {
			msg := fmt.Sprintf("ffmpeg indiriliyor… %.0f MB", float64(done)/1e6)
			if total > 0 {
				msg = fmt.Sprintf("ffmpeg indiriliyor… %%%d", done*100/total)
			}
			a.update(func(s *State) { s.VideoMsg = msg })
		})
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("ffmpeg indirilemedi: %v", err)
				a.update(func(s *State) { s.Video, s.VideoMsg = "error", "ffmpeg indirilemedi, JPEG kullanılacak" })
			}
			return
		}
	}
	a.update(func(s *State) { s.Video, s.VideoMsg = "starting", "H.264 kodlayıcı test ediliyor…" })
	enc, err := video.Detect(ctx, bin)
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("H.264 kodlayıcı yok: %v", err)
			a.update(func(s *State) { s.Video, s.VideoMsg = "error", "H.264 kodlayıcı bulunamadı, JPEG kullanılacak" })
		}
		return
	}
	log.Printf("H.264 hazır: %s (%s)", enc, bin)
	a.mu.Lock()
	a.ffmpegBin, a.ffmpegEnc = bin, enc
	a.mu.Unlock()
	a.update(func(s *State) { s.Video, s.VideoMsg = "on", "H.264 hazır ("+encoderLabel(enc)+")" })
}

func encoderLabel(enc string) string {
	switch enc {
	case "h264_nvenc":
		return "NVIDIA NVENC"
	case "h264_qsv":
		return "Intel Quick Sync"
	case "h264_amf":
		return "AMD AMF"
	case "h264_videotoolbox":
		return "VideoToolbox"
	case "h264_mf":
		return "Media Foundation"
	case "libx264":
		return "x264, yazılımsal"
	}
	return enc
}

// ---- tünel ----

func (a *App) tunnelLoop(ctx context.Context) {
	if a.opts.NoTunnel {
		a.update(func(s *State) {
			s.Tunnel, s.ID, s.TunnelMsg = "on", a.hostAddr, "Yerel mod (tünel kapalı)"
		})
		a.announce()
		<-ctx.Done()
		return
	}
	// Pencereli kullanımda tünel kullanıcı isteyince açılır; -headless'ta hemen.
	var stop context.CancelFunc
	var done chan struct{}
	start := func() {
		if stop != nil {
			return
		}
		tctx, cancel := context.WithCancel(ctx)
		stop, done = cancel, make(chan struct{})
		go func(d chan struct{}) {
			a.runTunnel(tctx)
			close(d)
		}(done)
	}
	halt := func() {
		if stop == nil {
			return
		}
		stop()
		<-done
		stop = nil
		a.host.Kick()
	}
	setOff := func() {
		a.update(func(s *State) {
			s.Tunnel, s.ID, s.TunnelMsg = "off", "", "Tünel kapalı"
		})
	}
	// Sunucusuz modda "gelen bağlantılara açık" = tünel açık. Sunuculu modda tünel ancak
	// biri bağlanmak isteyince açılır (hub.go).
	if a.isOnline() && (a.opts.Server == "" || a.opts.Headless) {
		start()
	} else {
		setOff()
	}
	for {
		select {
		case on := <-a.tunnelReq:
			if on {
				start()
			} else if stop != nil {
				halt()
				setOff()
			}
		case <-ctx.Done():
			if done != nil {
				<-done
			}
			return
		}
	}
}

func (a *App) runTunnel(ctx context.Context) {
	cfHome := filepath.Join(a.opts.DataDir, "cloudflared-home")
	for ctx.Err() == nil {
		bin := tunnel.Find(a.opts.DataDir)
		if bin == "" {
			a.update(func(s *State) { s.Tunnel, s.TunnelMsg = "downloading", "cloudflared indiriliyor…" })
			var err error
			bin, err = tunnel.Download(ctx, a.opts.DataDir, func(done, total int64) {
				msg := fmt.Sprintf("cloudflared indiriliyor… %.1f MB", float64(done)/1e6)
				if total > 0 {
					msg = fmt.Sprintf("cloudflared indiriliyor… %%%d", done*100/total)
				}
				a.update(func(s *State) { s.TunnelMsg = msg })
			})
			if err != nil {
				log.Printf("cloudflared indirilemedi: %v", err)
				a.update(func(s *State) { s.Tunnel, s.TunnelMsg = "error", "cloudflared indirilemedi: "+err.Error() })
				if !sleepCtx(ctx, 10*time.Second) {
					return
				}
				continue
			}
		}

		a.update(func(s *State) { s.Tunnel, s.ID, s.TunnelMsg = "starting", "", "Tünel açılıyor…" })
		t, err := tunnel.Start(ctx, bin, "http://"+a.hostAddr, cfHome)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("tünel: %v", err)
			a.update(func(s *State) { s.Tunnel, s.TunnelMsg = "error", "Tünel açılamadı: "+err.Error() })
			if !sleepCtx(ctx, 5*time.Second) {
				return
			}
			continue
		}
		log.Printf("tünel hazır: %s", t.URL)
		a.update(func(s *State) { s.Tunnel, s.ID, s.TunnelMsg = "on", t.ID(), "Hazır, bağlantı bekleniyor" })
		a.announce()

		select {
		case <-t.Done():
			log.Printf("tünel kapandı: %v", t.Err())
			a.update(func(s *State) {
				s.Tunnel, s.ID, s.TunnelMsg = "starting", "", "Tünel koptu, yeniden bağlanılıyor…"
			})
			if !sleepCtx(ctx, 2*time.Second) {
				return
			}
		case <-ctx.Done():
			<-t.Done()
			return
		}
	}
}

func (a *App) announce() {
	if !a.opts.Headless {
		return
	}
	a.mu.Lock()
	id, pw, dev := a.st.ID, a.st.Password, a.st.DeviceID
	if !a.st.TempPass {
		pw = "(değişken şifre kapalı)"
	}
	a.mu.Unlock()
	if dev != "" {
		fmt.Printf("\n  Cihaz : %s", dev)
	}
	fmt.Printf("\n  ID    : %s\n  Şifre : %s\n\n", id, pw)
}

// ---- yerel arayüz ----

func (a *App) uiHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(web.FS))
	mux.HandleFunc("GET /api/events", a.handleEvents)
	mux.HandleFunc("POST /api/host/password", a.handlePassword)
	mux.HandleFunc("POST /api/settings", a.handleSettings)
	mux.HandleFunc("POST /api/translate", a.handleTranslate)
	mux.HandleFunc("POST /api/pad/driver", a.handlePadDriver)
	mux.HandleFunc("POST /api/pad/folder", a.handlePadFolder)
	mux.HandleFunc("POST /api/viewer/open", a.handleViewerOpen)
	mux.HandleFunc("POST /api/rtc/connect", a.handleRTCConnect)
	mux.HandleFunc("GET /api/viewer/take", a.handleViewerTake)
	mux.HandleFunc("GET /api/rtc/events", a.handleRTCEvents)
	mux.HandleFunc("POST /api/rtc", a.handleRTCSend)
	mux.HandleFunc("POST /api/passwords", a.handlePasswords)
	mux.HandleFunc("POST /api/settings/rename", a.handleRename)
	mux.HandleFunc("POST /api/elevate", a.handleElevate)
	mux.HandleFunc("POST /api/update/check", a.handleUpdateCheck)
	mux.HandleFunc("POST /api/update/install", a.handleUpdateInstall)
	mux.HandleFunc("POST /api/host/tunnel", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Value bool `json:"value"`
		}
		if err := readJSON(r, &body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		a.tunnelAuto.Store(false) // elle açılan tünel kendiliğinden kapanmaz
		if a.opts.Server == "" {
			a.setOnline(body.Value)
		} else {
			select {
			case a.tunnelReq <- body.Value:
			default:
			}
		}
		writeOK(w)
	})
	mux.HandleFunc("GET /api/peers", a.handlePeers)
	mux.HandleFunc("POST /api/peers", a.handlePeerSave)
	mux.HandleFunc("POST /api/resolve", a.handleResolve)
	mux.HandleFunc("GET /api/history", a.handleHistory)
	mux.HandleFunc("POST /api/history/clear", a.handleHistoryClear)
	mux.HandleFunc("POST /api/wake", a.handleWake)
	mux.HandleFunc("POST /api/wake/save", a.handleWakeSave)
	mux.HandleFunc("GET /api/wake/info", a.handleWakeInfo)
	mux.HandleFunc("POST /api/access", a.handleAccess)
	mux.HandleFunc("GET /api/secure", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(secure.GetStatus())
	})
	mux.HandleFunc("POST /api/secure", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			On bool `json:"on"`
		}
		if err := readJSON(r, &body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if err := secure.Setup(body.On); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		log.Printf("kilit ekranı servisi: kurulu=%v", body.On)
		writeOK(w)
	})
	mux.HandleFunc("GET /api/teams", a.handleTeams)
	mux.HandleFunc("POST /api/teams", a.handleTeamOp)
	mux.HandleFunc("GET /api/me", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"name": defaultName()})
	})
	mux.HandleFunc("POST /api/host/confirm", a.handleConfirm)
	mux.HandleFunc("POST /api/host/ask", a.handleAsk)
	mux.HandleFunc("POST /api/host/session", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID      int   `json:"id"`
			Control *bool `json:"control"`
			Draw    *bool `json:"draw"`
		}
		if err := readJSON(r, &body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if body.Control != nil && !a.setSessionControl(body.ID, *body.Control) {
			http.Error(w, "Bu kişi artık bağlı değil.", 404)
			return
		}
		if body.Draw != nil && !a.setSessionDraw(body.ID, *body.Draw) {
			http.Error(w, "Bu kişi artık bağlı değil.", 404)
			return
		}
		writeOK(w)
	})
	mux.HandleFunc("POST /api/chat", a.handleChat)
	mux.HandleFunc("POST /api/speaking", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs []int `json:"ids"`
		}
		if err := readJSON(r, &body); err != nil || len(body.IDs) > 32 {
			http.Error(w, "geçersiz istek", 400)
			return
		}
		a.update(func(s *State) { s.Speaking = body.IDs })
		a.host.SetSpeaking(body.IDs)
		writeOK(w)
	})
	mux.HandleFunc("POST /api/ui/main", func(w http.ResponseWriter, r *http.Request) {
		go a.showMain()
		writeOK(w)
	})
	mux.HandleFunc("POST /api/meeting/present", a.handlePresent)
	mux.HandleFunc("POST /api/host/askpresent", a.handleAskPresent)
	mux.HandleFunc("POST /api/host/stagestop", func(w http.ResponseWriter, r *http.Request) {
		a.host.StopStage()
		writeOK(w)
	})
	mux.HandleFunc("POST /api/host/privacy", a.handlePrivacy)
	mux.HandleFunc("GET /api/hide/apps", a.handleHideApps)
	mux.HandleFunc("POST /api/hide", a.handleHide)
	mux.HandleFunc("GET /api/displays", a.handleDisplays)
	mux.HandleFunc("POST /api/displays", a.handleDisplaySet)
	mux.HandleFunc("POST /api/sharewin", a.handleShareWin)
	mux.HandleFunc("POST /api/files/send", a.handleFileSend)
	mux.HandleFunc("POST /api/files/accept", a.handleFileAccept)
	mux.HandleFunc("POST /api/files/decline", a.handleFileDecline)
	mux.HandleFunc("POST /api/files/unshare", a.handleFileUnshare)
	mux.HandleFunc("POST /api/files/save", a.handleFileSave)
	mux.HandleFunc("POST /api/share", a.handleShare)
	mux.HandleFunc("POST /api/call/state", a.handleCallState)
	mux.HandleFunc("POST /api/call/answer", a.handleCallAnswer)
	mux.HandleFunc("POST /api/files/recv/start", a.handleRecvStart)
	mux.HandleFunc("POST /api/files/recv/append", a.handleRecvAppend)
	mux.HandleFunc("POST /api/files/recv/end", a.handleRecvEnd)
	mux.HandleFunc("POST /api/files/recv/abort", a.handleRecvAbort)
	mux.HandleFunc("POST /api/files/reveal", a.handleFileReveal)
	mux.HandleFunc("POST /api/host/inkclear", func(w http.ResponseWriter, r *http.Request) {
		a.host.ClearInk()
		writeOK(w)
	})
	mux.HandleFunc("POST /api/host/kick", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID int `json:"id"` // 0: herkes
		}
		readJSON(r, &body)
		if body.ID > 0 {
			a.host.KickSession(body.ID)
		} else {
			a.host.Kick()
		}
		writeOK(w)
	})
	mux.HandleFunc("POST /api/perm/open", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Kind string `json:"kind"`
		}
		if err := readJSON(r, &body); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if err := sysutil.OpenPermissionSettings(body.Kind); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeOK(w)
	})
	mux.HandleFunc("POST /api/restart", func(w http.ResponseWriter, r *http.Request) {
		if err := sysutil.Restart(); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeOK(w)
		go func() { time.Sleep(200 * time.Millisecond); a.Quit() }()
	})
	mux.HandleFunc("GET /api/clipboard", a.handleClipboardGet)
	mux.HandleFunc("POST /api/clipboard", a.handleClipboardSet)
	mux.HandleFunc("GET /api/clipboard/file", a.handleClipboardFile)
	mux.HandleFunc("GET /api/clipboard/image", a.handleClipImageGet)
	mux.HandleFunc("POST /api/clipboard/image", a.handleClipImageSet)
	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		writeOK(w)
		go func() { time.Sleep(200 * time.Millisecond); a.Quit() }()
	})
	return a.guard(mux)
}

// guard, DNS rebinding ve başka sitelerden gelen CSRF isteklerine karşı korur.
func (a *App) guard(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != a.uiAddr {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/" && r.URL.Query().Get("k") != "" {
			if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("k")), []byte(a.uiToken)) != 1 {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "rd", Value: a.uiToken, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			q := r.URL.Query()
			q.Del("k")
			to := "/"
			if len(q) > 0 {
				to += "?" + q.Encode() // ör. panel=1 (sağ alttaki oturum paneli)
			}
			http.Redirect(w, r, to, http.StatusSeeOther)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			c, err := r.Cookie("rd")
			if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(a.uiToken)) != 1 {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		if r.Method != http.MethodGet {
			if o := r.Header.Get("Origin"); o != "" && o != "http://"+a.uiAddr {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

func (a *App) handleEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "stream yok", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	ch := make(chan []byte, 1)

	a.mu.Lock()
	a.subs[ch] = struct{}{}
	a.clients++
	a.everClient = true
	b, _ := json.Marshal(a.st)
	a.mu.Unlock()

	defer func() {
		a.mu.Lock()
		delete(a.subs, ch)
		a.clients--
		a.lastLeave = time.Now()
		a.mu.Unlock()
	}()

	fmt.Fprintf(w, "data: %s\n\n", b)
	fl.Flush()
	keep := time.NewTicker(20 * time.Second)
	defer keep.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-a.quit:
			return
		case b := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		case <-keep.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
	}
}

func (a *App) handlePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	pw := body.Password
	if pw == "" {
		pw = genPassword()
	} else if len([]rune(pw)) < 6 {
		http.Error(w, "Şifre en az 6 karakter olmalı", 400)
		return
	}
	a.update(func(s *State) { s.Password = pw })
	writeOK(w)
}

func (a *App) handleConfirm(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID     string `json:"id"`
		Accept bool   `json:"accept"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	a.mu.Lock()
	ch, ok := a.pending[body.ID]
	a.mu.Unlock()
	if !ok {
		http.Error(w, "İstek zaman aşımına uğradı", 404)
		return
	}
	select {
	case ch <- body.Accept:
	default:
	}
	writeOK(w)
}

// handleClipboardGet, viewer pencerelerinin bu bilgisayarın panosunu okumasını sağlar.
// seq parametresi güncel sayıyla aynıysa metin gönderilmez.
func (a *App) handleClipboardGet(w http.ResponseWriter, r *http.Request) {
	seq := clipboard.Seq()
	resp := map[string]any{"seq": strconv.FormatUint(seq, 10)}
	if r.URL.Query().Get("seq") != resp["seq"] {
		if text, err := clipboard.Read(); err == nil {
			resp["text"] = text
		}
	}
	if _, hash := clipboard.Image(); hash != "" {
		resp["image"] = hash
	}
	// Kopyalanmış dosyalar (Gezgin): izleme penceresi Ctrl+V'de bunları karşıya gönderip orada
	// yapıştırır. Yalnızca ad ve boyut verilir; içerik /api/clipboard/file ile, sırayla okunur.
	if files := a.clipFiles(); len(files) > 0 {
		list := make([]map[string]any, len(files))
		for i, f := range files {
			list[i] = map[string]any{"i": i, "name": filepath.Base(f.path), "size": f.size}
		}
		resp["files"] = list
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

type clipFile struct {
	path string
	size int64
}

var clipCache struct {
	sync.Mutex
	seq   uint64
	files []clipFile
}

// clipFiles, panodaki kopyalanmış dosyalar (klasörler atlanır). Pano değişmedikçe önbellekten.
func (a *App) clipFiles() []clipFile {
	seq := clipboard.Seq()
	clipCache.Lock()
	defer clipCache.Unlock()
	if seq == clipCache.seq {
		return clipCache.files
	}
	clipCache.seq, clipCache.files = seq, nil
	paths, _ := clipboard.ReadFiles()
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			clipCache.files = append(clipCache.files, clipFile{path: p, size: st.Size()})
		}
	}
	return clipCache.files
}

// GET /api/clipboard/file?i=&off=&len=: panodaki i'inci dosyanın bir parçası (en çok 4 MB).
func (a *App) handleClipboardFile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	i, _ := strconv.Atoi(q.Get("i"))
	off, _ := strconv.ParseInt(q.Get("off"), 10, 64)
	n, _ := strconv.ParseInt(q.Get("len"), 10, 64)
	files := a.clipFiles()
	if i < 0 || i >= len(files) || off < 0 || n <= 0 || n > 4<<20 {
		http.Error(w, "dosya panoda değil", 404)
		return
	}
	f, err := os.Open(files[i].path)
	if err != nil {
		http.Error(w, "dosya okunamadı", 500)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	io.Copy(w, io.NewSectionReader(f, off, n))
}

func (a *App) handleClipboardSet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&body); err != nil {
		http.Error(w, "geçersiz istek", 400)
		return
	}
	if err := clipboard.Write(body.Text); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeOK(w)
}

// GET /api/clipboard/image: bu bilgisayarın panosundaki resim (PNG).
func (a *App) handleClipImageGet(w http.ResponseWriter, r *http.Request) {
	b, _ := clipboard.Image()
	if b == nil {
		http.Error(w, "panoda resim yok", 404)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Write(b)
}

// POST /api/clipboard/image: karşıdan gelen resmi bu bilgisayarın panosuna koyar (gövde: PNG).
func (a *App) handleClipImageSet(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, clipboard.MaxImage))
	if err != nil {
		http.Error(w, "geçersiz istek", 400)
		return
	}
	if err := clipboard.WriteImage(b); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeOK(w)
}

func readJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4096)).Decode(v); err != nil {
		return errors.New("geçersiz istek")
	}
	return nil
}

func writeOK(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"ok":true}`))
}

// ---- pencere ----

func (a *App) openUI() {
	a.recheckUpdate()
	url := "http://" + a.uiAddr + "/?k=" + a.uiToken
	if os.Getenv("RD_DEV_UI") == "1" {
		// Geliştirme / otomatik test: pencere açılmaz, arayüz adresi yazılır.
		log.Printf("arayüz (geliştirme): %s", url)
		return
	}
	onClose := func() {
		a.mainOpen.Store(false)
		a.mu.Lock()
		quit := a.set.QuitOnClose
		a.mu.Unlock()
		if !a.trayOn || quit {
			a.Quit()
			return
		}
		// Tepsi simgesi varken pencereyi kapatmak uygulamayı kapatmaz.
		if !a.bgNoted.Swap(true) {
			tray.Notify(fmt.Sprintf(i18n.T("%s arka planda çalışıyor"), AppName), i18n.T(bgNote))
		}
	}
	if openNativeWindow(url, a.opts.DataDir, onClose, a.opts.AutoStart && !a.trayOn || a.openMin.Swap(false)) {
		a.mainOpen.Store(true)
		log.Printf("arayüz uygulama penceresinde açıldı")
		return
	}
	start := time.Now()
	cmd, err := openAppWindow(url, filepath.Join(a.opts.DataDir, "browser"))
	if err != nil {
		log.Printf("uygulama penceresi açılamadı (%v), varsayılan tarayıcı kullanılıyor", err)
		openDefaultBrowser(url)
		go a.watchdog()
		return
	}
	a.browser = cmd
	go func() {
		cmd.Wait()
		// Tarayıcı hemen döndüyse (zaten açık bir örneğe devretti) watchdog'a güveniyoruz.
		if time.Since(start) > 5*time.Second {
			a.Quit()
		}
	}()
	// macOS'ta pencere kapanınca tarayıcı süreci yaşamaya devam eder;
	// bu yüzden açık sayfa (ana pencere + viewer'lar) kalmayınca da kapanıyoruz.
	go a.watchdog()
}

// watchdog, uygulamaya ait hiçbir sayfa açık kalmayınca uygulamayı kapatır.
func (a *App) watchdog() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-a.quit:
			return
		case <-t.C:
			a.mu.Lock()
			gone := a.everClient && a.clients == 0 && time.Since(a.lastLeave) > 10*time.Second
			a.mu.Unlock()
			if gone {
				a.Quit()
				return
			}
		}
	}
}

// ---- yardımcılar ----

// defaultName, viewer'daki "Adın" alanının varsayılanıdır: işletim sistemindeki ad.
func defaultName() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	if n := strings.TrimSpace(u.Name); n != "" {
		return n
	}
	name := u.Username
	if i := strings.LastIndexByte(name, '\\'); i >= 0 { // Windows: ALAN\kullanıcı
		name = name[i+1:]
	}
	return name
}

func genPassword() string {
	return randString(8, "abcdefghjkmnpqrstuvwxyz23456789")
}

func randString(n int, alphabet string) string {
	b := make([]byte, n)
	rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ---- bildirim alanı simgesi ve oturum paneli ----

func (a *App) startTray() {
	icon, _ := web.FS.ReadFile("icon.png")
	setQuitHook(a.Quit)
	a.trayOn = tray.Start(tray.Options{
		Icon:    icon,
		Tooltip: AppName,
		OnClick: a.trayClick,
		Menu: func() []tray.Item {
			a.mu.Lock()
			online, n := a.st.Online, len(a.st.Sessions)
			a.mu.Unlock()
			items := []tray.Item{{Label: fmt.Sprintf(i18n.T("%s'i aç"), AppName), Bold: true, OnClick: a.showMain}}
			if n > 0 {
				label := fmt.Sprintf(i18n.T("Oturum panelini aç (%d kişi bağlı)"), n)
				if panelOpen() {
					label = i18n.T("Oturum panelini kapat")
				}
				items = append(items, tray.Item{Label: label, OnClick: a.togglePanel})
			}
			items = append(items,
				tray.Item{},
				tray.Item{Label: i18n.T("Gelen bağlantılara açık"), Checked: online, OnClick: func() { a.setOnline(!a.isOnline()) }},
			)
			if n > 0 {
				items = append(items, tray.Item{Label: i18n.T("Herkesin bağlantısını kes"), OnClick: a.host.Kick})
			}
			return append(items, tray.Item{}, tray.Item{Label: i18n.T("Çıkış"), OnClick: a.Quit})
		},
	})
	if a.trayOn {
		log.Printf("bildirim alanı simgesi hazır")
		a.update(func(s *State) { s.Tray = true })
	}
}

// trayClick: biri bağlıyken sağ alttaki oturum panelini açar/kapatır; değilse ana pencereyi açar.
func (a *App) trayClick() {
	a.mu.Lock()
	n := len(a.st.Sessions)
	a.mu.Unlock()
	if n > 0 {
		a.togglePanel()
		return
	}
	a.showMain()
}

func (a *App) togglePanel() {
	if panelOpen() {
		closePanel()
		return
	}
	a.showPanel()
}

// showMain, ana pencereyi öne getirir; kapalıysa yeniden açar.
func (a *App) showMain() {
	a.clearAttention()
	if a.opts.Headless || a.uiAddr == "" {
		return
	}
	if a.mainOpen.Load() && focusNativeMain() {
		return
	}
	a.openUI()
}

func (a *App) panelURL() string { return "http://" + a.uiAddr + "/?k=" + a.uiToken + "&panel=1" }

// showPanel, sağ alttaki oturum panelini açar ya da öne getirir.
func (a *App) showPanel() {
	a.clearAttention()
	if a.opts.Headless || a.uiAddr == "" || os.Getenv("RD_DEV_UI") == "1" {
		return
	}
	if !focusPanel() {
		log.Printf("oturum paneli açılıyor")
		openPanel(a.panelURL(), a.opts.DataDir)
	}
}

// sessionsChanged: biri bağlanınca panel açılır, herkes çıkınca kapanır.
func (a *App) sessionsChanged(before, after int) {
	if after > 0 {
		sysutil.KeepAwake(true) // bağlıyken bilgisayar uyumasın, ekranı kapanmasın (onIdle bırakır)
	}
	if after == 0 && before > 0 {
		// Görüntü tamponları (kare başına ~8 MB) bırakıldı: kullanılmayan bellek sisteme geri verilsin.
		time.AfterFunc(20*time.Second, func() {
			a.mu.Lock()
			n := len(a.st.Sessions)
			a.mu.Unlock()
			if n == 0 {
				debug.FreeOSMemory()
			}
		})
	}
	if after == 0 {
		tray.SetTooltip(AppName)
	} else {
		tray.SetTooltip(fmt.Sprintf(i18n.T("%s · %d kişi bağlı"), AppName, after))
	}
	if !a.trayOn {
		return
	}
	switch {
	case before == 0 && after > 0:
		go a.showPanel()
	case after == 0 && before > 0:
		closePanel()
	}
}
