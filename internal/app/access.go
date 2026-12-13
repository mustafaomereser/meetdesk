package app

import (
	"log"
	"net/http"

	"remotedesk/internal/host"
)

// Yetkiler, kişinin nasıl girdiğine göre ayrıdır: sabit şifre, değişken (ana sayfada yazan)
// şifre ya da şifresiz (onayla gelen ve toplantı anahtarıyla katılan).

// Access, giriş türlerinin yetkileridir.
type Access struct {
	Fixed    host.Perms `json:"fixed"`
	Password host.Perms `json:"password"`
	Request  host.Perms `json:"request"`
}

// upgradeAccess, giriş türüne göre ayrım yokken kaydedilmiş ayarları üçüne de taşır.
func (s *Settings) upgradeAccess() {
	if s.Access != nil {
		return
	}
	p := host.Perms{Control: s.AllowControl, Clipboard: s.AllowClipboard, Files: s.AllowFiles, AutoFiles: s.AutoFiles, Draw: s.AllowDraw}
	s.Access = &Access{Fixed: p, Password: p, Request: p}
	s.Access.Fixed.Lock = true // servis kuruluysa (varsayılan: değil)
}

// perms, how (host.Enter.How) ile giren kişinin yetkileridir.
func (s *Settings) perms(how string) host.Perms {
	if s.Access == nil {
		return host.Perms{}
	}
	switch {
	case how == "fixed" && s.FixedHash != "":
		return s.Access.Fixed
	case how == "fixed" || how == "password": // sabit şifre kaldırıldıysa onunla girmiş olanın ayrıcalığı kalmaz
		return s.Access.Password
	}
	p := s.Access.Request
	p.Lock, p.Hidden = false, false // şifresiz gelene hiçbir zaman verilmez
	return p
}

func (a *App) permissions(how string) host.Perms {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.set.perms(how)
}

// POST /api/access {how, key, on}: bir giriş türünün tek bir yetkisini değiştirir.
func (a *App) handleAccess(w http.ResponseWriter, r *http.Request) {
	var body struct {
		How string `json:"how"`
		Key string `json:"key"`
		On  bool   `json:"on"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	a.mu.Lock()
	ok := a.set.setAccess(body.How, body.Key, body.On)
	if ok {
		a.saveSettingsLocked()
		a.syncStateLocked()
		a.broadcastLocked()
	}
	a.mu.Unlock()
	if !ok {
		http.Error(w, "geçersiz yetki", 400)
		return
	}
	log.Printf("yetki: %s %s=%v", body.How, body.Key, body.On)
	if body.Key == "draw" {
		go a.refreshDraw()
	}
	writeOK(w)
}

func (s *Settings) setAccess(how, key string, on bool) bool {
	ac := *s.Access // State'teki kopya değişmesin
	p := map[string]*host.Perms{"fixed": &ac.Fixed, "password": &ac.Password, "request": &ac.Request}[how]
	if p == nil || how == "request" && (key == "lock" || key == "hidden") {
		return false
	}
	f := map[string]*bool{"control": &p.Control, "clipboard": &p.Clipboard, "files": &p.Files, "autoFiles": &p.AutoFiles,
		"draw": &p.Draw, "lock": &p.Lock, "hidden": &p.Hidden}[key]
	if f == nil {
		return false
	}
	*f = on
	s.Access = &ac
	return true
}
