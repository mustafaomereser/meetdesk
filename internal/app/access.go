package app

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"

	"remotedesk/internal/host"
)

// Yetkiler, kişinin nasıl girdiğine göre ayrıdır: sabit şifrelerin her biri, değişken (ana
// sayfada yazan) şifre ve şifresiz (onayla gelen ve toplantı anahtarıyla katılan).

// FixedPass, adlandırılmış bir sabit şifredir (gözetimsiz erişim). Şifrenin kendisi saklanmaz.
type FixedPass struct {
	ID    string     `json:"id"`
	Name  string     `json:"name"`
	Hash  string     `json:"hash"`
	Salt  string     `json:"salt"`
	Perms host.Perms `json:"perms"`
}

// PassInfo, arayüze gösterilen kısmıdır.
type PassInfo struct {
	ID    string     `json:"id"`
	Name  string     `json:"name"`
	Perms host.Perms `json:"perms"`
}

const maxPasswords = 10

// Access, değişken şifrenin ve şifresiz gelenlerin yetkileridir. Fixed yalnızca eski ayar
// dosyalarını taşımak için durur (yeni: her sabit şifrenin kendi yetkileri).
type Access struct {
	Fixed    host.Perms `json:"fixed"`
	Password host.Perms `json:"password"`
	Request  host.Perms `json:"request"`
}

// upgradeAccess, eski ayar dosyalarını taşır: tek izin kümesi giriş türlerine, tek sabit şifre
// "Sabit şifre" adlı ilk şifreye.
func (s *Settings) upgradeAccess() {
	if s.Access == nil {
		p := host.Perms{Control: s.AllowControl, Clipboard: s.AllowClipboard, Files: s.AllowFiles, AutoFiles: s.AutoFiles, Draw: s.AllowDraw}
		s.Access = &Access{Fixed: p, Password: p, Request: p}
		s.Access.Fixed.Lock = true // servis kuruluysa (varsayılan: değil)
	}
	if s.FixedHash != "" {
		if len(s.Passwords) == 0 {
			s.Passwords = []FixedPass{{ID: newPassID(), Name: "Sabit şifre", Hash: s.FixedHash, Salt: s.FixedSalt, Perms: s.Access.Fixed}}
		}
		s.FixedHash, s.FixedSalt = "", ""
	}
}

func newPassID() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Settings) pass(id string) *FixedPass {
	if i := slices.IndexFunc(s.Passwords, func(p FixedPass) bool { return p.ID == id }); i >= 0 {
		return &s.Passwords[i]
	}
	return nil
}

// perms, how ve pass (host.Enter) ile giren kişinin yetkileridir.
func (s *Settings) perms(how, pass string) host.Perms {
	if s.Access == nil {
		return host.Perms{}
	}
	switch how {
	case "fixed":
		if p := s.pass(pass); p != nil {
			return p.Perms
		}
		return s.Access.Password // şifre silindiyse onunla girmiş olanın ayrıcalığı kalmaz
	case "password":
		return s.Access.Password
	}
	p := s.Access.Request
	p.Lock, p.Hidden = false, false // şifresiz gelene hiçbir zaman verilmez
	return p
}

func (a *App) permissions(how, pass string) host.Perms {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.set.perms(how, pass)
}

// passName, sabit şifrenin adıdır (geçmişte gösterilir).
func (a *App) passName(id string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p := a.set.pass(id); p != nil {
		return p.Name
	}
	return ""
}

// checkPassword: önce değişken şifre, sonra sabit şifreler.
func (a *App) checkPassword(pw string) (ok bool, pass string) {
	a.mu.Lock()
	want, temp := a.st.Password, !a.set.NoTempPass
	list := slices.Clone(a.set.Passwords)
	a.mu.Unlock()
	if temp && want != "" && subtle.ConstantTimeCompare([]byte(pw), []byte(want)) == 1 {
		return true, ""
	}
	if pw == "" {
		return false, ""
	}
	for _, p := range list {
		if subtle.ConstantTimeCompare([]byte(fixedHash(pw, p.Salt)), []byte(p.Hash)) == 1 {
			return true, p.ID
		}
	}
	return false, ""
}

// POST /api/access {how, pass, perms}: değişken şifrenin, şifresiz gelenlerin ya da bir sabit
// şifrenin yetkilerini kaydeder.
func (a *App) handleAccess(w http.ResponseWriter, r *http.Request) {
	var body struct {
		How   string     `json:"how"`
		Pass  string     `json:"pass"`
		Perms host.Perms `json:"perms"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	a.mu.Lock()
	ok := a.set.setPerms(body.How, body.Pass, body.Perms)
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
	log.Printf("yetkiler değişti: %s %+v", body.How, body.Perms)
	go a.refreshDraw()
	writeOK(w)
}

// setPerms: şifresiz gelene kilit ekranı ve gizlenenler verilmez.
func (s *Settings) setPerms(how, pass string, p host.Perms) bool {
	ac := *s.Access // State'teki kopya değişmesin
	switch how {
	case "fixed":
		fp := s.pass(pass)
		if fp == nil {
			return false
		}
		fp.Perms = p
	case "password":
		ac.Password = p
	case "request":
		p.Lock, p.Hidden = false, false
		ac.Request = p
	default:
		return false
	}
	s.Access = &ac
	return true
}

// ---- sabit şifreler ----

func cleanPassName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 32 {
		s = string(r[:32])
	}
	return s
}

// addPass, yeni bir sabit şifreyi yetkileriyle ekler.
func (s *Settings) addPass(name, pw, oneTime string, perms host.Perms) (string, error) {
	if len(s.Passwords) >= maxPasswords {
		return "", fmt.Errorf("En çok %d sabit şifre olabilir.", maxPasswords)
	}
	if err := s.checkNewPass(pw, oneTime, ""); err != nil {
		return "", err
	}
	name = cleanPassName(name)
	if name == "" {
		name = fmt.Sprintf("Şifre %d", len(s.Passwords)+1)
	}
	p := FixedPass{ID: newPassID(), Name: name, Perms: perms}
	p.Salt, p.Hash = hashPass(pw)
	s.Passwords = append(s.Passwords, p)
	return p.ID, nil
}

func hashPass(pw string) (salt, hash string) {
	b := make([]byte, 16)
	rand.Read(b)
	salt = hex.EncodeToString(b)
	return salt, fixedHash(pw, salt)
}

// checkNewPass: en az 8 karakter; başka bir şifreyle aynı olamaz (hangisiyle girildiği bilinmezdi).
func (s *Settings) checkNewPass(pw, oneTime, except string) error {
	if len([]rune(pw)) < 8 {
		return errors.New("Sabit şifre en az 8 karakter olmalı.")
	}
	if len([]rune(pw)) > 128 {
		return errors.New("Şifre çok uzun.")
	}
	if pw == oneTime {
		return errors.New("Bu, değişken şifreyle aynı.")
	}
	for _, p := range s.Passwords {
		if p.ID != except && fixedHash(pw, p.Salt) == p.Hash {
			return fmt.Errorf("Bu şifre zaten var: %s.", p.Name)
		}
	}
	return nil
}

// POST /api/passwords {op: add|edit|remove, id, name, password, perms}
func (a *App) handlePasswords(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Op       string      `json:"op"`
		ID       string      `json:"id"`
		Name     string      `json:"name"`
		Password string      `json:"password"`
		Perms    *host.Perms `json:"perms"` // add / edit: şifrenin yetkileri (edit'te boşsa değişmez)
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	a.mu.Lock()
	err := a.passOpLocked(body.Op, body.ID, body.Name, body.Password, body.Perms)
	if err == nil {
		a.saveSettingsLocked()
		a.syncStateLocked()
		a.broadcastLocked()
	}
	a.mu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	log.Printf("sabit şifre: %s", body.Op)
	go a.hubHello() // uyandırma anahtarı değişmiş olabilir
	go a.refreshDraw()
	writeOK(w)
}

func (a *App) passOpLocked(op, id, name, pw string, perms *host.Perms) error {
	s := &a.set
	switch op {
	case "add":
		if perms == nil {
			perms = &host.Perms{Control: true, Clipboard: true, Files: true}
		}
		if _, err := s.addPass(name, pw, a.st.Password, *perms); err != nil {
			return err
		}
	case "edit":
		p := s.pass(id)
		if p == nil {
			return errors.New("Şifre bulunamadı.")
		}
		if n := cleanPassName(name); n != "" {
			p.Name = n
		}
		if perms != nil {
			p.Perms = *perms
		}
		if pw == "" {
			return nil // yalnızca ad: uyandırma anahtarı değişmez
		}
		if err := s.checkNewPass(pw, a.st.Password, id); err != nil {
			return err
		}
		p.Salt, p.Hash = hashPass(pw)
	case "remove":
		i := slices.IndexFunc(s.Passwords, func(p FixedPass) bool { return p.ID == id })
		if i < 0 {
			return errors.New("Şifre bulunamadı.")
		}
		s.Passwords = slices.Delete(s.Passwords, i, i+1)
	default:
		return errors.New("geçersiz işlem")
	}
	a.newWakeKeyLocked() // önceden verilmiş uyandırma anahtarları geçersiz olur
	return nil
}
