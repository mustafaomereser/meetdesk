package app

import (
	"remotedesk/internal/i18n"
	"strings"

	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"remotedesk/internal/capture"
	"time"

	"remotedesk/internal/hub"
	"remotedesk/internal/sysutil"
)

// Settings, kullanıcının kalıcı ayarlarıdır (veri klasöründe settings.json).
type Settings struct {
	OnlineAtStart  bool   `json:"onlineAtStart"`  // uygulama açılınca gelen bağlantılara açık
	AutoAccept     bool   `json:"autoAccept"`     // tek kullanımlık şifreyle gelene de onay sorma
	Concurrent     bool   `json:"concurrent"`     // aynı anda kullanım
	AllowControl   bool   `json:"allowControl"`   // bağlanan kişi fare/klavye kullanabilir
	AllowClipboard bool   `json:"allowClipboard"` // pano paylaşımı
	AllowBrowser   bool   `json:"allowBrowser"`   // tünel adresi tarayıcıda açılabilir (şifreyle)
	MaxViewers     int    `json:"maxViewers"`     // aynı anda bağlanabilecek kişi (0: varsayılan)
	AllowFiles     bool   `json:"allowFiles"`     // bağlanan kişi dosya gönderebilir
	QuitOnClose    bool   `json:"quitOnClose"`    // ana pencere kapanınca uygulamadan çık (varsayılan: arka planda çalış)
	AutoFiles      bool   `json:"autoFiles"`      // gelen dosyalar sorulmadan indirilir (varsayılan: kapalı)
	AllowDraw      bool   `json:"allowDraw"`      // bağlananlar izin istemeden çizebilir (varsayılan: kapalı)
	GameMode       bool   `json:"gameMode"`       // oyun modu: düşük gecikmeli, yüksek bit hızlı görüntü
	PasswordOnly   bool   `json:"passwordOnly"`   // yalnızca şifreyle bağlanılır (şifresiz istek reddedilir)
	NoTempPass     bool   `json:"noTempPass"`
	TranslateKey   string `json:"translateKey,omitempty"` // sohbet çevirisi: Google Cloud Translation anahtarı (isteğe bağlı)
	Lang           string `json:"lang,omitempty"`         // arayüz dili: "" otomatik (sistem), "tr", "en"     // değişken şifre kapalı: yalnızca sabit şifreyle ya da onayla girilir
	ShowSelf       bool   `json:"showSelf"`               // Meetdesk'in kendi pencereleri bağlananlara görünür (varsayılan: karartılır)

	NoWake bool `json:"noWake"` // uzaktan uyandırma kapalı (açıksa da yalnızca sabit şifre varken)

	// Access: giriş türüne göre yetkiler (access.go). AllowControl, AllowClipboard, AllowFiles,
	// AutoFiles ve AllowDraw yalnızca eski ayar dosyalarını taşımak için durur.
	Access *Access `json:"access,omitempty"`

	HiddenApps []HiddenApp `json:"hiddenApps,omitempty"` // bağlananlara karartılarak gösterilen programlar
	// HiddenDisplays: bağlananlara kapalı monitörler ("x,y,g,y" konum ve boyut).
	HiddenDisplays []string `json:"hiddenDisplays,omitempty"`

	// Passwords: sabit şifreler (gözetimsiz erişim, access.go); yalnızca PBKDF2 özetleri saklanır.
	// FixedHash / FixedSalt: eski tek sabit şifre (ilk açılışta Passwords'e taşınır).
	Passwords []FixedPass `json:"passwords,omitempty"`
	FixedHash string      `json:"fixedHash,omitempty"`
	FixedSalt string      `json:"fixedSalt,omitempty"`
	WakeKey   string      `json:"wakeKey,omitempty"` // uyandırma anahtarı (wake.go); sabit şifreyle birlikte değişir
}

func defaultSettings() Settings {
	return Settings{OnlineAtStart: true, AllowControl: true, AllowClipboard: true, AllowFiles: true}
}

func (a *App) settingsPath() string { return filepath.Join(a.opts.DataDir, "settings.json") }

func (a *App) loadSettings() Settings {
	s := defaultSettings()
	if b, err := os.ReadFile(a.settingsPath()); err == nil {
		if err := json.Unmarshal(b, &s); err != nil {
			log.Printf("ayarlar okunamadı, varsayılanlar kullanılıyor: %v", err)
			s = defaultSettings()
		}
	}
	s.upgradeAccess()
	i18n.Set(s.Lang)
	return s
}

// saveSettingsLocked, a.mu tutulurken çağrılır.
func (a *App) saveSettingsLocked() {
	b, _ := json.MarshalIndent(a.set, "", "  ")
	if err := os.WriteFile(a.settingsPath(), b, 0o600); err != nil {
		log.Printf("ayarlar kaydedilemedi: %v", err)
	}
}

// syncStateLocked, ayarların arayüze gösterilen kısmını State'e yansıtır.
func (a *App) syncStateLocked() {
	a.st.OnlineAtStart = a.set.OnlineAtStart
	a.st.AutoAccept = a.set.AutoAccept
	a.st.Concurrent = a.set.Concurrent
	if a.set.Access != nil {
		a.st.Access = *a.set.Access
	}
	a.st.FixedPassword = len(a.set.Passwords) > 0
	a.st.Passwords = make([]PassInfo, len(a.set.Passwords))
	for i, p := range a.set.Passwords {
		a.st.Passwords[i] = PassInfo{ID: p.ID, Name: p.Name, Perms: p.Perms}
	}
	a.st.AllowBrowser = a.set.AllowBrowser
	a.st.QuitOnClose = a.set.QuitOnClose
	a.st.PasswordOnly = a.set.PasswordOnly
	a.st.TempPass = !a.set.NoTempPass
	a.st.Lang, a.st.LangSetting = i18n.Lang(), a.set.Lang
	a.st.TranslateKey = a.set.TranslateKey != ""
	a.st.GameMode = a.set.GameMode
	a.st.ShowSelf = a.set.ShowSelf
	a.st.AllowWake = !a.set.NoWake
	a.st.ShareWinOK = capture.ShareSupported
	a.st.MaxViewers = a.maxViewersLocked()
	a.applyHiddenLocked()
}

const defaultMaxViewers = 10

func (a *App) maxViewersLocked() int {
	if a.set.MaxViewers <= 0 {
		return defaultMaxViewers
	}
	return min(a.set.MaxViewers, 30)
}

func (a *App) maxViewers() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.maxViewersLocked()
}

func fixedHash(pw, saltHex string) string {
	salt, _ := hex.DecodeString(saltHex)
	k, _ := pbkdf2.Key(sha256.New, pw, salt, 120_000, 32)
	return hex.EncodeToString(k)
}

func (a *App) browserAllowed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.set.AllowBrowser
}

// setOnline, gelen bağlantılara açık/kapalı durumunu değiştirir.
// Sunuculu modda sunucu bağlantısını, sunucusuz modda tüneli açar/kapatır.
func (a *App) setOnline(on bool) {
	a.mu.Lock()
	changed := a.st.Online != on
	a.st.Online = on
	a.broadcastLocked()
	a.mu.Unlock()
	if !changed {
		return
	}
	select {
	case a.onlineCh <- struct{}{}:
	default:
	}
	if a.opts.Server == "" || !on {
		a.tunnelAuto.Store(false)
		select {
		case a.tunnelReq <- on:
		default:
		}
	}
	if !on {
		a.host.Kick()
	}
}

func (a *App) isOnline() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.st.Online
}

// ---- API ----

func (a *App) handleSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Online        *bool   `json:"online"`
		OnlineAtStart *bool   `json:"onlineAtStart"`
		AutoAccept    *bool   `json:"autoAccept"`
		Concurrent    *bool   `json:"concurrent"`
		AllowBrowser  *bool   `json:"allowBrowser"`
		QuitOnClose   *bool   `json:"quitOnClose"`
		PasswordOnly  *bool   `json:"passwordOnly"`
		TempPass      *bool   `json:"tempPass"`
		Lang          *string `json:"lang"`
		TranslateKey  *string `json:"translateKey"`
		GameMode      *bool   `json:"gameMode"`
		ShowSelf      *bool   `json:"showSelf"`
		AllowWake     *bool   `json:"allowWake"`
		MaxViewers    *int    `json:"maxViewers"`
		AutoStart     *bool   `json:"autoStart"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if body.AutoStart != nil {
		if err := sysutil.SetAutoStart(*body.AutoStart); err != nil {
			log.Printf("sistemle başlatma ayarlanamadı: %v", err)
			http.Error(w, "Sistemle başlatma ayarlanamadı.", 500)
			return
		}
		a.update(func(s *State) { s.AutoStart = sysutil.AutoStart() })
	}
	if body.TranslateKey != nil {
		k := strings.TrimSpace(*body.TranslateKey)
		if k != "" {
			if err := checkTranslateKey(k); err != nil {
				http.Error(w, "Anahtar çalışmadı: "+err.Error(), 400)
				return
			}
		}
		*body.TranslateKey = k
	}
	a.mu.Lock()
	if body.TranslateKey != nil {
		a.set.TranslateKey = *body.TranslateKey
	}
	set := func(dst *bool, v *bool) {
		if v != nil {
			*dst = *v
		}
	}
	set(&a.set.OnlineAtStart, body.OnlineAtStart)
	set(&a.set.AutoAccept, body.AutoAccept)
	set(&a.set.Concurrent, body.Concurrent)
	set(&a.set.AllowBrowser, body.AllowBrowser)
	set(&a.set.QuitOnClose, body.QuitOnClose)
	set(&a.set.PasswordOnly, body.PasswordOnly)
	if body.Lang != nil && (*body.Lang == "" || *body.Lang == "tr" || *body.Lang == "en") {
		a.set.Lang = *body.Lang
		i18n.Set(a.set.Lang)
	}
	if body.TempPass != nil {
		a.set.NoTempPass = !*body.TempPass
		if *body.TempPass {
			a.st.Password = genPassword() // yeniden açınca eski şifre geçmez
		}
	}
	set(&a.set.GameMode, body.GameMode)
	set(&a.set.ShowSelf, body.ShowSelf)
	if body.AllowWake != nil {
		a.set.NoWake = !*body.AllowWake
		a.newWakeKeyLocked() // kapatıp açınca önceden verilmiş anahtarlar geçersiz olur
	}
	if body.MaxViewers != nil {
		a.set.MaxViewers = min(max(*body.MaxViewers, 1), 30)
	}
	a.saveSettingsLocked()
	a.syncStateLocked()
	a.broadcastLocked()
	a.mu.Unlock()
	if body.Online != nil {
		a.setOnline(*body.Online)
	}
	if body.TempPass != nil && !*body.TempPass {
		go a.host.KickHow("password", "Karşı taraf değişken şifreyi kapattı; bağlantın kesildi.")
	}
	if body.AllowWake != nil {
		go a.hubHello()
	}
	writeOK(w)
}

func (a *App) handleRename(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"` // boş: rastgele yeni ID
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	newID := hub.NormalizeID(body.ID)
	if newID != "" && !hub.ValidID(newID) {
		http.Error(w, "ID harfle başlamalı; küçük harf, rakam ve tire içerebilir (4-24 karakter).", 400)
		return
	}
	a.mu.Lock()
	dev := a.dev
	a.mu.Unlock()
	if dev.ID == "" {
		http.Error(w, "Sunucuya bağlı değil.", 400)
		return
	}
	ctx, cancel := contextWithTimeout(r, 20*time.Second)
	defer cancel()
	id, err := hub.Rename(ctx, dev, newID)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	dev.ID = id
	if err := dev.Save(a.opts.DataDir); err != nil {
		log.Printf("yeni ID kaydedilemedi: %v", err)
	}
	a.mu.Lock()
	a.dev = dev
	a.st.DeviceID = id
	a.broadcastLocked()
	a.mu.Unlock()
	log.Printf("cihaz ID değişti: %s", id)
	select {
	case a.onlineCh <- struct{}{}: // sunucu bağlantısını yeni ID ile yeniden kur
	default:
	}
	writeOK(w)
}

func (a *App) handleElevate(w http.ResponseWriter, r *http.Request) {
	if !sysutil.CanElevate() {
		http.Error(w, "Zaten yönetici olarak çalışıyor.", 400)
		return
	}
	if err := sysutil.RestartElevated(); err != nil {
		http.Error(w, errors.New("Yönetici izni verilmedi.").Error(), 400)
		return
	}
	writeOK(w)
	go func() { time.Sleep(300 * time.Millisecond); a.Quit() }()
}

func (a *App) passwordOnly() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.set.PasswordOnly
}

func (a *App) gameMode() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.set.GameMode
}
