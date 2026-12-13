package host

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"remotedesk/internal/capture"
	"remotedesk/internal/clipboard"
	"remotedesk/internal/desktop"
	"remotedesk/internal/input"
	"remotedesk/internal/secure"
	"remotedesk/internal/sysutil"
)

const (
	maxFPS        = 60
	maxClipBytes  = 1 << 20
	maxVideoWidth = 2560
	refineFrames  = 20 // ekran durduktan sonra kaliteyi iyileştirmek için gönderilen ek kare
)

var (
	errRestart     = errors.New("akış yeniden başlatılıyor")
	errVideoFailed = errors.New("H.264 kullanılamıyor")
	errEncoderDied = errors.New("ffmpeg beklenmedik şekilde kapandı")
)

// VideoInfo, H.264 için hazır ffmpeg yolunu ve kodlayıcıyı döner.
type VideoInfo func() (bin, encoder string, ok bool)

const (
	codecNone = iota
	codecJPEG
	codecH264
)

type session struct {
	c          Conn
	in         *input.Injector
	video      VideoInfo
	wantH264   bool
	name       string      // bağlanan kişinin adı (imleç etiketi)
	concurrent func() bool // "aynı anda kullanım" açık mı
	perms      func() Perms
	onRTC      func(json.RawMessage)
	sid        int                         // sunucudaki oturum numarası
	guest      bool                        // toplantı anahtarıyla geldi (yalnızca izleme)
	srv        *Server                     // çizim ve katılımcı yayını için
	noControl  atomic.Bool                 // bu kişinin fare/klavye izni ana kullanıcı tarafından kapatıldı
	drawSet    atomic.Int32                // çizim izni: 0 genel ayar, 1 verildi, 2 kapatıldı
	askRate    rate                        // izin isteği sınırı
	ownLog     rate                        // "Meetdesk penceresi engellendi" günlük sınırı
	padLog     rate                        // gerçek kol ölçümü günlük sınırı
	view       atomic.Pointer[viewDisplay] // şu an izlenen monitör (çizim koordinatları için)
	ptRate     rate                        // işaret etme hız sınırı
	chatRate   rate
	files      fileState
	fileCap    atomic.Bool  // izleyici dosya listesini biliyor
	serving    atomic.Int32 // istenen, gönderilmeyi bekleyen dosya sayısı
	serveMu    sync.Mutex   // dosyalar sırayla gider
	gp         padSlot      // sanal oyun kolu
	bye        atomic.Bool  // izleyici kendisi ayrıldı: dönüş beklenmez
	statSent   bool
	lastPerms  Perms
	lastSecure bool
	lastLock   [2]bool   // izleyiciye bildirilen: servis var, kişi görebilir
	lastGame   bool      // izleyiciye en son bildirilen oyun modu (oyun kolu yalnızca oyun modunda)
	lastBusy   time.Time // "karşı taraf kullanıyor" bildiriminin son gönderimi
	lastRoute  int
	remotePos  atomic.Uint64 // uzaktaki kişinin son imleç konumu (x<<32 | y), 0 = yok
	remoteAt   atomic.Int64  // uzaktaki kişinin faresini en son oynattığı an (unix ns)

	quality     atomic.Int32
	wantDisplay atomic.Int32 // -1: değişiklik yok
	wantCodec   atomic.Int32
	keyframe    atomic.Bool
	ack         chan struct{} // JPEG: kare çizildi
	vack        chan struct{} // H.264: kare çözüldü
	rack        chan rtpAck   // RTP: kare ekranda gösterildi
	rtpOn       atomic.Bool   // görüntü şu an RTP video izinden gidiyor
	muted       atomic.Bool   // izleyici bilgisayarın sesini kapattı
	poke        chan struct{} // ayar değişti

	clipMu     sync.Mutex
	clipRemote string // viewer'dan gelip panoya yazdığımız son metin (yankıyı önlemek için)
	clipSent   string
	cim        clipImg // panodaki resim (clipimg.go)

	// Aşağıdakileri sadece akış goroutine'i kullanır.
	cp       *capture.Capturer
	displays []capture.Display
	cur      int
	lastEnum time.Time
	mode     string
	half     capture.Frame // Retina küçültme tamponu
}

func newSession(c Conn, vi VideoInfo, wantH264 bool) *session {
	s := &session{
		c: c, in: input.New(), video: vi, wantH264: wantH264,
		ack: make(chan struct{}, 64), vack: make(chan struct{}, 64), rack: make(chan rtpAck, 256), poke: make(chan struct{}, 1),
	}
	s.gp.rum = make(chan rumble, 1)
	s.in.Secure = s.lockOK
	s.quality.Store(70)
	s.wantDisplay.Store(-1)
	return s
}

// allowed, bağlanan kişinin o anki izinleridir (Perms ayarlı değilse her şey serbest).
func (s *session) allowed() Perms {
	p := Perms{Control: true, Clipboard: true, Files: true, Draw: true}
	if s.perms != nil {
		p = s.perms()
	}
	if s.noControl.Load() {
		p.Control = false
	}
	switch s.drawSet.Load() {
	case 1:
		p.Draw = true
	case 2:
		p.Draw = false
	}
	return p
}

// sight, kişinin yetkisiyle görebildikleri. Yalnızca şu an bir fark yaratıyorsa açık döner:
// servis kurulu değilken ya da gizlenen program yokken herkes aynı kodlayıcıyı paylaşır.
func (s *session) sight() sight {
	p := s.allowed()
	return sight{lock: p.Lock && secure.Ready(), hidden: p.Hidden && capture.Hiding()}
}

// lockOK, kişi kilit ekranını ve yönetici onayını kullanabilir mi.
func (s *session) lockOK() bool {
	p := s.allowed()
	return p.Lock && p.Control && secure.Ready() && capture.ShareWindow() == 0
}

func (s *session) pokeLoop() {
	select {
	case s.poke <- struct{}{}:
	default:
	}
}

func (s *session) videoReady() (string, string, bool) {
	if s.video == nil {
		return "", "", false
	}
	return s.video()
}

func (s *session) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer s.in.ReleaseAll()
	defer desktop.HideLabel()
	go func() {
		s.readLoop(ctx)
		cancel()
	}()
	go s.clipboardLoop(ctx)
	go s.takeoverLabel(ctx)
	go s.padLoop(ctx)
	go s.rumbleLoop(ctx)
	go s.audioLoop(ctx)
	return s.streamLoop(ctx)
}

func (s *session) readLoop(ctx context.Context) {
	for {
		var m message
		if err := s.c.ReadJSON(ctx, &m); err != nil {
			return
		}
		if (m.T == "mm" || m.T == "mb" || m.T == "wh" || m.T == "k" || m.T == "txt" || m.T == "pad" || m.T == "mr") && !s.allowed().Control {
			if m.T == "pad" {
				s.padReset() // izin kapandıysa basılı kalan kol tuşları bırakılır
				continue
			}
			// Yalnızca izleme: basılı kalmış düğme/tuş varsa bırak, gerisini yok say.
			if m.T == "mb" && m.D {
				s.blocked(m.X, m.Y) // tıklamaya çalıştığı yer görünsün
			}
			if m.T == "mb" && !m.D && s.in.ButtonDown(m.B) {
				s.in.Button(m.B, false, m.X, m.Y)
			} else if m.T == "k" && !m.D && s.in.KeyDown(m.C) {
				s.in.Key(m.C, false)
			}
			continue
		}
		if (m.T == "pad" || m.T == "mr") && !s.srv.gameMode() {
			// Oyun kolu yalnızca oyun modunda: kapalıyken kol ve kaydırmayla bakış yok sayılır.
			if m.T == "pad" {
				s.padReset()
			}
			continue
		}
		if s.srv != nil && s.srv.handleMeeting(ctx, s, &m) {
			continue
		}
		// Meetdesk'in kendi penceresi uzaktan kullanılamaz (şifre, ayarlar, bağlantı).
		if s.ownWindowInput(&m) {
			continue
		}
		switch m.T {
		case "ack":
			select {
			case s.ack <- struct{}{}:
			default:
			}
		case "vack":
			if s.rtpOn.Load() {
				// RTP: izleyici gösterdiği karenin RTP zaman damgasını gönderir.
				select {
				case s.rack <- rtpAck{ts: uint32(m.TS), has: m.TS > 0}:
				default:
				}
				break
			}
			select {
			case s.vack <- struct{}{}:
			default:
			}
		case "mm":
			s.remotePos.Store(uint64(uint32(m.X))<<32 | uint64(uint32(m.Y)) | 1<<63)
			s.remoteAt.Store(time.Now().UnixNano())
			switch s.route(ctx, false) {
			case routeNormal:
				s.in.Move(m.X, m.Y)
			case routeDrop:
				s.label(m.X, m.Y, false)
			case routeSim:
				s.in.BgMove(m.X, m.Y)
				s.label(m.X, m.Y, true)
			}
		case "mb":
			// Normal yoldan basılan düğme normal yoldan bırakılmalı (takılı kalmasın).
			if !m.D && s.in.ButtonDown(m.B) {
				s.in.Button(m.B, false, m.X, m.Y)
				if m.Caret {
					go s.reportCaret(ctx)
				}
				break
			}
			switch s.route(ctx, !m.D) {
			case routeNormal:
				s.in.Button(m.B, m.D, m.X, m.Y)
			case routeSim:
				s.in.BgButton(m.B, m.D, m.X, m.Y)
				s.label(m.X, m.Y, true)
			case routeDrop:
				if m.D {
					s.blocked(m.X, m.Y) // ana kullanıcı kullanıyor: tıklama uygulanmadı
				}
			}
		case "wh":
			switch s.route(ctx, false) {
			case routeNormal:
				s.in.Wheel(m.DX, m.DY)
			case routeSim:
				s.in.BgWheel(m.DX, m.DY, m.X, m.Y)
			}
		case "k":
			if !m.D && s.in.KeyDown(m.C) {
				s.in.Key(m.C, false)
				break
			}
			switch s.route(ctx, !m.D) {
			case routeNormal:
				s.in.Key(m.C, m.D)
			case routeSim:
				s.in.BgKey(m.C, m.Ch, m.D)
			}
		case "txt":
			// Telefon klavyesi: tuş kodu olmayan metin (klavye düzeninden bağımsız yazılır).
			if m.Text == "" || len(m.Text) > 2000 {
				break
			}
			switch s.route(ctx, false) {
			case routeNormal:
				s.in.Text(m.Text)
			case routeSim:
				for _, r := range m.Text {
					s.in.BgKey("", string(r), true)
				}
			}
		case "mr":
			// Göreli fare hareketi (oyun kolunda "parmakla kaydır (fare)"): oyunda bakış.
			// Kol gibi yönlendirmeye (bekletme) girmez.
			s.in.MoveRel(min(max(m.DX, -2000), 2000), min(max(m.DY, -2000), 2000))
		case "padinfo":
			// Bağlanan kişinin gerçek kolu: gecikme kolda mı (Bluetooth), yolda mı ayırt edilsin.
			if s.padLog.allow(1, 5*time.Second) {
				log.Printf("%s: gerçek kol: tarayıcıya saniyede %d güncelleme geliyor, en uzun ara %d ms, okuma gecikmesi ort %d ms",
					s.name, min(max(m.X, 0), 9999), min(max(m.Y, 0), 99999), min(max(m.V, 0), 9999))
			}
		case "pad":
			// Oyun kolu yerel kullanıcının faresiyle çakışmaz: yönlendirme (bekletme) uygulanmaz.
			s.handlePad(ctx, &m)
		case "q":
			if m.V >= 10 && m.V <= 95 {
				s.quality.Store(int32(m.V))
				s.pokeLoop()
			}
		case "disp":
			s.wantDisplay.Store(int32(m.I))
			s.pokeLoop()
		case "codec":
			if m.Codec == "h264" {
				s.wantCodec.Store(codecH264)
			} else {
				s.wantCodec.Store(codecJPEG)
			}
			s.pokeLoop()
		case "snd":
			// İzleyici bilgisayarın sesini açtı/kapattı (kapalıyken gönderilmez).
			s.muted.Store(!m.On)
		case "kf":
			s.keyframe.Store(true)
			s.pokeLoop()
		case "clip":
			if s.allowed().Clipboard && len(m.Text) <= maxClipBytes {
				s.clipMu.Lock()
				s.clipRemote = m.Text
				s.clipMu.Unlock()
				if err := clipboard.Write(m.Text); err != nil {
					log.Printf("pano yazılamadı: %v", err)
				}
			}
		case "cimget":
			go s.sendImage(ctx)
		case "cimd":
			s.recvImage(ctx, &m)
		case "bye":
			s.bye.Store(true)
			return
		case "ping":
			s.c.WriteJSON(ctx, map[string]any{"t": "pong", "ts": m.TS})
		case "dr", "drc", "dru":
			if s.srv != nil {
				s.srv.handleInk(s, &m)
			}
		case "rtc":
			if s.onRTC != nil && len(m.RTC) > 0 && len(m.RTC) < 64<<10 {
				s.onRTC(m.RTC)
			}
		}
	}
}

// reportCaret: telefondan dokunulduktan kısa süre sonra odağın bir yazı alanında olup
// olmadığını bildirir; telefon klavyeyi kendiliğinden açabilsin.
func (s *session) reportCaret(ctx context.Context) {
	for i := 0; i < 3; i++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(120 * time.Millisecond):
		}
		if sysutil.TextFocus() {
			s.c.WriteJSON(ctx, map[string]any{"t": "caret", "on": true})
			return
		}
	}
}

// Giriş yönlendirme: yerel kullanıcı son 1 sn içinde fare/klavye kullandıysa uzaktaki
// kişinin girişi ya simülasyon moduna gider ("aynı anda kullanım" açıksa) ya da bekletilir.
const (
	routeNormal = iota
	routeSim
	routeDrop
)

const localPriority = time.Second

func (s *session) route(ctx context.Context, release bool) int {
	r := routeNormal
	switch {
	case secure.Active():
		// Kilit ekranı / UAC: hayalet imleç ve yerel kullanıcı önceliği orada geçerli değil.
	case s.concurrent != nil && s.concurrent():
		// Aynı anda kullanım: yerel kullanıcının imleci hiç oynamaz; uzaktaki kişi her zaman
		// kendi hayalet imleciyle (simülasyon) çalışır.
		r = routeSim
	case desktop.LocalActive(localPriority) && !release:
		r = routeDrop // yerel kullanıcıya öncelik; bırakma olayları her zaman uygulanır
	}
	// Mod değiştiğinde (veya beklerken saniyede bir) viewer'a bildir.
	if r != s.lastRoute || (r == routeDrop && time.Since(s.lastBusy) > time.Second) {
		s.lastRoute, s.lastBusy = r, time.Now()
		mode := map[int]string{routeNormal: "normal", routeSim: "sim", routeDrop: "wait"}[r]
		s.c.WriteJSON(ctx, map[string]any{"t": "busy", "mode": mode})
	}
	return r
}

// takeoverLabel: kontrol bağlanan kişideyken ad etiketi gösterilmez (imleç zaten onun).
// Ana kullanıcı fareyi/klavyeyi devralınca, bağlanan kişinin imlecinin nerede kaldığı
// ad etiketiyle gösterilir; ana kullanıcı bırakınca etiket kaybolur.
func (s *session) takeoverLabel(ctx context.Context) {
	t := time.NewTicker(150 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if s.concurrent != nil && s.concurrent() {
			continue // aynı anda kullanımda hayalet imleç zaten çiziliyor
		}
		p := s.remotePos.Load()
		if p == 0 || !desktop.LocalActive(localPriority) {
			continue
		}
		// Uzaktaki kişinin faresi kıpırdamıyorsa etiket gösterilmez (en geç 3 sn'de kaybolur).
		if time.Since(time.Unix(0, s.remoteAt.Load())) > 1500*time.Millisecond {
			continue
		}
		s.label(int(int32(uint32(p>>32)&0x7FFFFFFF)), int(int32(uint32(p))), false)
	}
}

// blocked, uygulanmayan bir tıklamayı o noktada küçük bir halkayla gösterir.
// ownWindowInput, girdi bu uygulamanın penceresine gidecekse true döner (uygulanmaz).
// Bırakma (düğme/tuş yukarı) her zaman geçer: başka yerde basılmış bir düğme takılı kalmasın.
func (s *session) ownWindowInput(m *message) bool {
	if secure.Active() {
		return false // pencereler korumalı masaüstünün arkasında
	}
	switch m.T {
	case "mb", "wh":
		if m.T == "mb" && !m.D {
			return false
		}
		dx, dy := s.in.Desktop(m.X, m.Y)
		own := sysutil.OwnWindowAt(dx, dy)
		if !own && !capture.BlockedAt(dx, dy, s.allowed().Hidden) {
			return false
		}
		if m.T == "mb" {
			desktop.ClickBlocked(dx, dy)
			if s.ownLog.allow(1, 10*time.Second) {
				if own {
					log.Printf("%s: Meetdesk penceresine uzaktan tıklama engellendi", s.name)
				} else {
					log.Printf("%s: tıklanamayan programa uzaktan tıklama engellendi", s.name)
				}
			}
		}
		return true
	case "k":
		return m.D && (sysutil.OwnForeground() || capture.BlockedForeground(s.allowed().Hidden))
	case "txt":
		return sysutil.OwnForeground() || capture.BlockedForeground(s.allowed().Hidden)
	}
	return false
}

func (s *session) blocked(x, y int) {
	dx, dy := s.in.Desktop(x, y)
	desktop.ClickBlocked(dx, dy)
}

// label, ad etiketini uzaktaki kişinin işlem yaptığı noktaya koyar. ghost=true ise
// (simülasyon) gerçek imleç orada olmadığı için yanında bir ok imleci de çizilir.
func (s *session) label(x, y int, ghost bool) {
	dx, dy := s.in.Desktop(x, y)
	desktop.RemoteActivity(s.name, dx, dy, ghost)
}

// sendState, izinler veya güvenli masaüstü (UAC / kilit ekranı) durumu değişince
// viewer'a bildirir.
func (s *session) sendState(ctx context.Context) {
	p := s.allowed()
	on := sysutil.SecureDesktopActive()
	see := s.sight()
	lock := [2]bool{secure.Ready(), see.lock && capture.ShareWindow() == 0}
	game := s.srv.gameMode()
	if s.statSent && p == s.lastPerms && on == s.lastSecure && lock == s.lastLock && game == s.lastGame {
		return
	}
	if !s.statSent || on != s.lastSecure || lock != s.lastLock {
		if on && !s.lastSecure {
			log.Printf("güvenli masaüstü (UAC / kilit ekranı) açık")
		}
		s.c.WriteJSON(ctx, map[string]any{"t": "secure", "on": on, "elevated": sysutil.IsElevated(), "ok": lock[0], "use": lock[1]})
	}
	if !s.statSent || p != s.lastPerms || game != s.lastGame {
		s.c.WriteJSON(ctx, map[string]any{"t": "perm", "control": p.Control, "clipboard": p.Clipboard, "files": p.Files, "draw": p.Draw, "game": game, "clipimg": true})
	}
	if !game && s.lastGame {
		s.padReset() // oyun modu kapandı: basılı kalan kol tuşları bırakılır
	}
	s.statSent, s.lastPerms, s.lastSecure, s.lastLock, s.lastGame = true, p, on, lock, game
}

// clipboardLoop, bu bilgisayarın panosu değişince metni viewer'a gönderir.
func (s *session) clipboardLoop(ctx context.Context) {
	last := clipboard.Seq()
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.sendState(ctx)
		seq := clipboard.Seq()
		if seq == last || !s.allowed().Clipboard {
			last = seq // izin kapalıyken değişen pano, izin açılınca gönderilmez
			continue
		}
		text, err := clipboard.Read()
		if err != nil {
			log.Printf("pano okunamadı: %v", err)
			continue // last güncellenmedi, bir sonraki turda tekrar denenir
		}
		last = seq
		if text == "" {
			s.offerImage(ctx)
			continue
		}
		if len(text) > maxClipBytes {
			continue
		}
		s.clipMu.Lock()
		skip := text == s.clipRemote || text == s.clipSent
		s.clipSent = text
		s.clipMu.Unlock()
		if !skip {
			log.Printf("pano değişti, viewer'a gönderiliyor (%d bayt)", len(text))
			s.c.WriteJSON(ctx, map[string]any{"t": "clip", "text": text})
		}
	}
}

type displayInfo struct {
	W       int  `json:"w"`
	H       int  `json:"h"`
	Primary bool `json:"primary"`
}

func (s *session) sendDisplays(ctx context.Context) error {
	list := make([]displayInfo, len(s.displays))
	for i, d := range s.displays {
		list[i] = displayInfo{d.W, d.H, d.Primary}
	}
	return s.c.WriteJSON(ctx, map[string]any{"t": "displays", "list": list, "cur": s.cur})
}

// rtpVideo, bu bağlantıda RTP görüntü kullanılacaksa video izini döner: oyun modu açık,
// bağlantı doğrudan ve izleyici video alıcısı açmış.
// rtpVideo: izleyici video alıcısı açtıysa (doğrudan bağlantı, yeni sayfa) görüntü her
// zaman video kanalından gider. İyi ağda veri kanalı kadar iyidir; kayıplı/dalgalı ağda
// (mobil veri) tek kayıp paket görüntüyü bekletmez, bu yüzden ayrıca "kötü bağlantıyı
// algılayıp geçme" gerekmez.
func (s *session) rtpVideo() *rtpVideo {
	if c, ok := s.c.(interface{ rtp() *rtpVideo }); ok {
		return c.rtp()
	}
	return nil
}

func (s *session) sendMode(ctx context.Context) error {
	v := s.mode
	if v == "h264" && s.rtpVideo() != nil {
		v = "rtp" // izleyici görüntüyü video öğesinde gösterir
	}
	m := map[string]any{"t": "mode", "v": v}
	if s.mode == "h264" {
		_, enc, _ := s.videoReady()
		m["enc"] = enc
	}
	return s.c.WriteJSON(ctx, m)
}

func (s *session) notice(ctx context.Context, msg string) {
	s.c.WriteJSON(ctx, map[string]any{"t": "notice", "msg": msg})
}

// applyRequests, viewer'ın monitör/codec isteklerini ve monitör takılıp çıkarılmasını işler.
// Akışın yeniden kurulması gerekiyorsa restart=true döner.
func (s *session) applyRequests(ctx context.Context) (restart bool, err error) {
	changed := false
	if want := int(s.wantDisplay.Swap(-1)); want >= 0 && want < len(s.displays) && want != s.cur {
		s.cur, changed = want, true
	}
	if time.Since(s.lastEnum) > 2*time.Second {
		s.lastEnum = time.Now()
		if ds, err := s.srv.displays(); err == nil && !capture.SameDisplays(ds, s.displays) {
			s.displays = ds
			if s.cur >= len(ds) {
				s.cur = capture.PrimaryIndex(ds)
			}
			changed = true
		}
	}
	if changed {
		if err := s.sendDisplays(ctx); err != nil {
			return false, err
		}
		restart = true
	}
	if c := s.wantCodec.Swap(codecNone); c != codecNone {
		m := "jpeg"
		if c == codecH264 {
			if _, _, ok := s.videoReady(); ok {
				m = "h264"
			} else {
				s.notice(ctx, "H.264 bu bilgisayarda henüz hazır değil (ffmpeg yok veya kuruluyor).")
			}
		}
		if m != s.mode {
			s.mode = m
			restart = true
		} else if err := s.sendMode(ctx); err != nil {
			return false, err
		}
	}
	return restart, nil
}

func (s *session) streamLoop(ctx context.Context) error {
	cp, err := capture.New()
	if err != nil {
		return err
	}
	defer cp.Close()
	s.cp = cp

	if s.displays, err = s.srv.displays(); err != nil {
		return err
	}
	s.cur = capture.PrimaryIndex(s.displays)
	s.lastEnum = time.Now()
	if err := s.sendDisplays(ctx); err != nil {
		return err
	}

	// macOS'ta izin yoksa görüntü sadece duvar kağıdıdır ve giriş çalışmaz; viewer'a söyle.
	if screen, input := sysutil.PermissionStatus(); !screen || !input {
		var msgs []string
		if !screen {
			msgs = append(msgs, "Karşı bilgisayarda Ekran Kaydı izni yok: pencereler görünmez, sadece masaüstü arka planı gelir.")
		}
		if !input {
			msgs = append(msgs, "Karşı bilgisayarda Erişilebilirlik izni yok: fare ve klavye çalışmaz.")
		}
		s.c.WriteJSON(ctx, map[string]any{"t": "warn", "msgs": msgs})
	}

	s.mode = "jpeg"
	if _, _, ok := s.videoReady(); ok && s.wantH264 {
		s.mode = "h264"
	}

	var deaths []time.Time
	for {
		if err := s.sendMode(ctx); err != nil {
			return err
		}
		var err error
		if s.mode == "h264" {
			err = s.h264Loop(ctx)
		} else {
			err = s.jpegLoop(ctx)
		}
		switch {
		case errors.Is(err, errRestart):
		case errors.Is(err, errEncoderDied):
			// Kısa sürede 3 kez çökerse JPEG'e düş.
			now := time.Now()
			deaths = append(deaths, now)
			if len(deaths) > 3 {
				deaths = deaths[1:]
			}
			if len(deaths) == 3 && now.Sub(deaths[0]) < 30*time.Second {
				log.Printf("ffmpeg sürekli kapanıyor, JPEG'e geçiliyor")
				s.mode = "jpeg"
				s.notice(ctx, "H.264 kodlayıcı sürekli hata verdi, JPEG'e geçildi.")
			}
		case errors.Is(err, errVideoFailed):
			log.Printf("%v, JPEG'e geçiliyor", err)
			s.mode = "jpeg"
			s.notice(ctx, "H.264 başlatılamadı, JPEG kullanılıyor.")
		default:
			return err
		}
	}
}

// viewDisplay, izlenen monitörün sırası ve masaüstündeki yeridir.
type viewDisplay struct {
	idx int
	d   capture.Display
}

func (s *session) setMapping(d capture.Display, w, h int) {
	old := s.view.Swap(&viewDisplay{s.cur, d})
	if s.srv != nil && (old == nil || old.idx != s.cur) {
		s.srv.followDisplay(s.sid, s.cur) // sunan kişi monitör değiştirdiyse herkes takip eder
	}
	s.in.SetMapping(input.Mapping{
		OX: float64(d.X), OY: float64(d.Y),
		SX: float64(d.W) / float64(w), SY: float64(d.H) / float64(h),
	})
}

// grab, seçili monitörü yakalar. Retina ekranlarda (kalite "Kaliteli" değilse)
// görüntüyü yarıya indirir: 4 kat daha az piksel yakalama sonrası her adımı hızlandırır.
func (s *session) grab(d capture.Display) (*capture.Frame, time.Duration, error) {
	t := time.Now()
	s.cp.Full = s.quality.Load() >= 85
	see := s.sight()
	s.cp.Lock, s.cp.ShowHidden = see.lock, see.hidden
	f, err := s.cp.Capture(d)
	if err != nil {
		return nil, 0, err
	}
	if s.quality.Load() < 85 && f.W >= d.W*3/2 && f.H >= d.H*3/2 {
		capture.Half(f, &s.half)
		f = &s.half
	}
	return f, time.Since(t), nil
}

// grabbed, yakalayıcı goroutine'in ürettiği, sıkıştırılmış (Stride = W*4) bir karedir.
type grabbed struct {
	f   capture.Frame
	dur time.Duration
	err error
}

// startGrabber, ekranı ayrı bir goroutine'de maxFPS hızında yakalar. Böylece bir kare
// işlenirken (karşılaştırma, kodlama, gönderme) bir sonraki yakalanır: hız, iki işin
// toplamıyla değil yavaş olanıyla sınırlanır. Tüketici yetişemezse en eski kare atılır,
// her zaman en yeni kare verilir. Kullanılan kare free'ye geri konmalıdır.
// stop çağrıldığında goroutine'in bitmesi beklenir (Capturer'ı tek goroutine kullanır).
func (s *session) startGrabber(ctx context.Context, d capture.Display) (frames <-chan *grabbed, free chan<- *grabbed, stop func()) {
	return startGrabber(ctx, func() (*capture.Frame, time.Duration, error) { return s.grab(d) })
}

// startGrabber, grab'ı ayrı bir goroutine'de maxFPS hızında çağırır (bkz. session.startGrabber).
func startGrabber(ctx context.Context, grab func() (*capture.Frame, time.Duration, error)) (frames <-chan *grabbed, free chan<- *grabbed, stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	out := make(chan *grabbed, 1)
	pool := make(chan *grabbed, 3)
	for range 3 {
		pool <- &grabbed{}
	}
	done := make(chan struct{})
	interval := time.Second / maxFPS
	go func() {
		defer close(done)
		due := time.Now() // bir sonraki karenin zamanı
		for {
			var g *grabbed
			select {
			case <-ctx.Done():
				return
			case g = <-pool:
			}
			f, dur, err := grab()
			g.dur, g.err = dur, err
			if err == nil {
				row := f.W * 4
				if need := row * f.H; cap(g.f.Pix) < need {
					g.f.Pix = make([]byte, need)
				} else {
					g.f.Pix = g.f.Pix[:need]
				}
				g.f.W, g.f.H, g.f.Stride = f.W, f.H, row
				if f.Stride == row {
					copy(g.f.Pix, f.Pix[:row*f.H])
				} else {
					for y := range f.H {
						copy(g.f.Pix[y*row:(y+1)*row], f.Pix[y*f.Stride:])
					}
				}
			}
			select {
			case out <- g:
			default: // tüketici yetişemiyor: eski kareyi geri dönüştür, yenisini koy
				select {
				case old := <-out:
					pool <- old
				default:
				}
				out <- g
			}
			// Sabit takvim: uyanma gecikmeleri birikip kare hızını düşürmez. Bir kareden fazla
			// geride kalındıysa açık kapatılmaya çalışılmaz (art arda kare olmasın).
			due = due.Add(interval)
			if now := time.Now(); now.Sub(due) > interval {
				due = now
			}
			wait := time.Until(due)
			if err != nil {
				wait = 500 * time.Millisecond
			}
			if !sleepCtx(ctx, wait) {
				return
			}
		}
	}()
	return out, pool, func() { cancel(); <-done }
}

// captureRetry, yakalama başarısızsa (kilit ekranı, UAC) bekleyip tekrar dener.
func (s *session) captureRetry(ctx context.Context) (*capture.Frame, error) {
	for {
		f, _, err := s.grab(s.displays[s.cur])
		if err == nil {
			return f, nil
		}
		log.Printf("yakalama hatası: %v", err)
		if !sleepCtx(ctx, 500*time.Millisecond) {
			return nil, ctx.Err()
		}
		if restart, err := s.applyRequests(ctx); err != nil {
			return nil, err
		} else if restart {
			return nil, errRestart
		}
	}
}

// waitWindow, akış penceresi doluysa bir onay (veya ayar değişikliği) gelene kadar bekler.
func (s *session) waitWindow(ctx context.Context, fl *flow, ack chan struct{}, extra <-chan error) error {
	for fl.full() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-extra:
			return err
		case <-ack:
			fl.onAck()
		case <-s.poke:
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

// jpegLoop, değişen 64x64 karoları JPEG olarak gönderir. Viewer her kareyi çizince
// "ack" gönderir; yolda olabilecek kare sayısı RTT'ye göre ayarlanır (flow).
func (s *session) jpegLoop(ctx context.Context) error {
	var prev []byte
	first := true
	var pw, ph, pstride int
	d := s.displays[s.cur]
	frames, free, stop := s.startGrabber(ctx, d)
	defer stop()
	fl := newFlow(maxFPS)
	var pf perf
	clearChan(s.ack)

	for {
		drainAcks(s.ack, fl)
		if err := s.waitWindow(ctx, fl, s.ack, nil); err != nil {
			return err
		}
		if restart, err := s.applyRequests(ctx); err != nil {
			return err
		} else if restart {
			return errRestart
		}

		var g *grabbed
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.poke:
			continue
		case g = <-frames:
		}
		if g.err != nil {
			log.Printf("yakalama hatası: %v", g.err)
			free <- g
			continue
		}
		pf.capture(g.dur)
		f := &g.f
		if first || f.W != pw || f.H != ph || f.Stride != pstride {
			first = false
			pw, ph, pstride = f.W, f.H, f.Stride
			prev = nil
			s.setMapping(d, f.W, f.H)
			if err := s.c.WriteJSON(ctx, map[string]any{"t": "init", "w": f.W, "h": f.H}); err != nil {
				return err
			}
		}

		rects := diffRects(prev, f)
		if len(rects) > 0 {
			for _, p := range encodeRects(f, rects, int(s.quality.Load())) {
				if err := s.c.WriteBinary(ctx, p); err != nil {
					return err
				}
			}
			if err := s.c.WriteBinary(ctx, []byte{msgFrameEnd}); err != nil {
				return err
			}
			fl.onSend()
			pf.frame()
			if len(prev) != len(f.Pix) {
				prev = make([]byte, len(f.Pix))
			}
			copy(prev, f.Pix)
		}
		free <- g
		pf.report(ctx, s.c, fl, pw, ph, 0)
	}
}

func (s *session) newVideoFlow(game bool) *flow {
	if game {
		return newGameFlow(maxFPS)
	}
	return newFlow(maxFPS)
}

// overshoot: pencere dolduktan sonra izleyiciye yine gönderilebilecek kare sayısı (kodlayıcının
// boru hattında kalan kareler). Bunun da üstündeyse izleyici gerçekten geride kalmıştır.
const overshoot = 6

func fitEven(w, h, maxW int) (int, int) {
	if w > maxW {
		h = h * maxW / w
		w = maxW
	}
	return w &^ 1, h &^ 1
}

// h264Loop, monitörün paylaşılan H.264 kodlayıcısına bağlanır (bkz. videohub.go) ve gelen
// kareleri bu izleyiciye gönderir. Akış kontrolü: izleyicinin çözmediği kare sayısı RTT'ye
// göre sınırlanır (flow); pencere doluyken gelen ara kare atlanır ve anahtar kare beklenir.
func (s *session) h264Loop(ctx context.Context) error {
	bin, enc, ok := s.videoReady()
	if !ok {
		return errVideoFailed
	}
	d := s.displays[s.cur]
	q := s.quality.Load()
	game := s.srv.gameMode()
	see := s.sight()
	hub, sub := s.srv.videoSub(hubKey{d: d, q: q, game: game, see: see}, bin, enc)
	defer hub.unsubscribe(sub)
	if rv := s.rtpVideo(); rv != nil {
		return s.rtpLoop(ctx, rv, hub, sub, d, q, game, see)
	}
	s.keyframe.Store(false)
	clearChan(s.vack)

	fl := s.newVideoFlow(game)
	var pf perf
	gen, w, h, rate := 0, 0, 0, 0
	waitKey := true
	// Oyun modunda 10 sn'de bir akış özeti günlüğe yazılır (takılmanın sebebini görmek için).
	var dSent, dSkip int
	dAt := time.Now()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()

	publish := func() {
		sub.full.Store(fl.full())
		sub.good.Store(int64(fl.goodRun))
		if fl.badRun >= fl.badLimit() {
			sub.bad.Store(true)
			fl.badRun = 0
		}
		hub.poke()
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-sub.err:
			return err
		case <-s.poke:
		case <-tick.C:
		case <-s.vack:
			fl.onAck()
			drainAcks(s.vack, fl)
		case hf := <-sub.ch:
			if hf.gen != gen {
				// Yeni kodlayıcı (bit hızı, anahtar kare, çözünürlük): gecikme tabanı yeniden ölçülür.
				gen, rate = hf.gen, hf.rate
				fl = s.newVideoFlow(game)
				if hf.w != w || hf.h != h {
					w, h = hf.w, hf.h
					s.setMapping(d, w, h)
					if err := s.c.WriteJSON(ctx, map[string]any{"t": "init", "w": w, "h": h}); err != nil {
						return err
					}
				}
			}
			if hf.f.Key {
				waitKey = false
			} else if waitKey {
				break
			}
			if fl.inflight() >= fl.limit()+overshoot && !hf.f.Key {
				// Bu izleyici gerçekten yetişemiyor: ara kare atlanırsa sonrakiler çözülemez,
				// anahtar kare beklenir. Bu bir tıkanıklıktır: bit hızı da düşsün.
				// (Pencere doluyken kodlayıcı zaten yeni kare üretmez; ffmpeg'in içindeki birkaç
				// kare yine de gelir. Bu küçük taşma için kare atlanmaz: atlamak anahtar kare,
				// o da donma ve büyük bir kare demekti.)
				waitKey = true
				sub.bad.Store(true)
				hub.requestKey()
				dSkip++
				break
			}
			msg := make([]byte, 2+len(hf.f.Data))
			msg[0] = msgVideo
			if hf.f.Key {
				msg[1] = 1
			}
			copy(msg[2:], hf.f.Data)
			if err := s.c.WriteBinary(ctx, msg); err != nil {
				return err
			}
			fl.onSend()
			pf.frame()
			dSent++
		}
		publish()
		if game && time.Since(dAt) >= 10*time.Second {
			el := time.Since(dAt).Seconds()
			log.Printf("%s: oyun akışı %dx%d, %.0f kare/sn gönderildi, %d atlandı, gecikme %v (en düşük %v), pencere %d, %.1f Mbps",
				s.name, w, h, float64(dSent)/el, dSkip, fl.rtt.Round(time.Millisecond), fl.base.Round(time.Millisecond), fl.limit(), float64(rate)/1e6)
			dSent, dSkip, dAt = 0, 0, time.Now()
		}
		if restart, err := s.applyRequests(ctx); err != nil {
			return err
		} else if restart || s.quality.Load() != q || s.srv.gameMode() != game || s.sight() != see {
			return errRestart
		}
		if s.keyframe.Swap(false) {
			waitKey = true // izleyici çözücüsünü kaybetti: hemen anahtar kare
			hub.joinReq.Store(true)
		}
		if w > 0 {
			pf.report(ctx, s.c, fl, w, h, rate)
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// rtpLoop, kodlanan kareleri RTP video izinden gönderir (bkz. rtpvideo.go).
// Akış penceresi yoktur: kayıp paketleri tarayıcı yeniden ister, kareler bekletilmez.
// Bit hızı, izleyicinin gösterdiği karelerin gecikmesine (gönderim → ekranda) göre ayarlanır.
func (s *session) rtpLoop(ctx context.Context, rv *rtpVideo, hub *videoHub, sub *hubSub, d capture.Display, q int32, game bool, see sight) error {
	s.rtpOn.Store(true)
	defer s.rtpOn.Store(false)
	s.keyframe.Store(false)
	clearRack(s.rack)
	sub.full.Store(false)

	fl := newRTPFlow(maxFPS) // yalnızca gecikme ölçümü ve bit hızı kararı için
	var pf perf
	var sent sentLog
	gen, w, h, rate := 0, 0, 0, 0
	waitKey := true
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var dSent, dPLI int
	dAt := time.Now()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-sub.err:
			return err
		case <-s.poke:
		case <-tick.C:
		case <-rv.pli:
			// Kurtarılamayan kayıp: anahtar kare. Oyun modunda kodlayıcı saniyede bir üretir;
			// normalde anahtar kare seyrek olduğundan hemen istenir (görüntü donmasın).
			dPLI++
			if game {
				hub.requestKey()
			} else {
				hub.joinReq.Store(true)
			}
		case a := <-s.rack:
			if a.has {
				if at, ok := sent.take(a.ts); ok {
					fl.observe(time.Since(at))
				}
			}
		case hf := <-sub.ch:
			if hf.gen != gen {
				gen, rate = hf.gen, hf.rate
				fl = newRTPFlow(maxFPS)
				if hf.w != w || hf.h != h {
					w, h = hf.w, hf.h
					s.setMapping(d, w, h)
					if err := s.c.WriteJSON(ctx, map[string]any{"t": "init", "w": w, "h": h}); err != nil {
						return err
					}
				}
			}
			if hf.f.Key {
				waitKey = false
			} else if waitKey {
				break
			}
			ts, err := rv.writeFrame(hf.f.Data)
			if err != nil {
				return err
			}
			sent.add(ts, time.Now())
			pf.frame()
			dSent++
		}
		sub.good.Store(int64(fl.goodRun))
		if fl.badRun >= fl.badLimit() {
			sub.bad.Store(true)
			fl.badRun = 0
		}
		hub.poke()
		if restart, err := s.applyRequests(ctx); err != nil {
			return err
		} else if restart || s.quality.Load() != q || s.srv.gameMode() != game || s.sight() != see {
			return errRestart
		}
		if s.keyframe.Swap(false) {
			waitKey = true
			hub.joinReq.Store(true)
		}
		if w > 0 {
			pf.report(ctx, s.c, fl, w, h, rate)
		}
		if time.Since(dAt) >= 10*time.Second {
			el := time.Since(dAt).Seconds()
			log.Printf("%s: %s (RTP) %dx%d, %.0f kare/sn gönderildi, %d anahtar kare isteği, gecikme %v (en düşük %v), %.1f Mbps",
				s.name, map[bool]string{true: "oyun akışı", false: "görüntü"}[game], w, h, float64(dSent)/el, dPLI, fl.rtt.Round(time.Millisecond), fl.floor.Round(time.Millisecond), float64(rate)/1e6)
			dSent, dPLI, dAt = 0, 0, time.Now()
		}
	}
}

func clearRack(ch chan rtpAck) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}
