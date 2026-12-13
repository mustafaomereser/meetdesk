package app

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"

	"remotedesk/internal/host"
)

func TestAccess(t *testing.T) {
	// Eski ayar dosyası: tek izin kümesi giriş türlerine, tek sabit şifre ilk şifreye taşınır.
	salt := hex.EncodeToString([]byte("0123456789abcdef"))
	s := defaultSettings()
	old := fmt.Sprintf(`{"allowControl":false,"allowClipboard":true,"allowFiles":true,"autoFiles":true,"fixedHash":%q,"fixedSalt":%q}`, fixedHash("eskisifre123", salt), salt)
	if err := json.Unmarshal([]byte(old), &s); err != nil {
		t.Fatal(err)
	}
	s.upgradeAccess()
	want := host.Perms{Clipboard: true, Files: true, AutoFiles: true}
	withLock := want
	withLock.Lock = true
	if len(s.Passwords) != 1 || s.FixedHash != "" || s.Passwords[0].Name != "Sabit şifre" {
		t.Fatalf("sabit şifre taşınmadı: %+v", s.Passwords)
	}
	p1 := s.Passwords[0].ID
	if s.perms("fixed", p1) != withLock || s.perms("password", "") != want || s.perms("request", "") != want || s.perms("meeting", "") != want {
		t.Fatalf("taşınamadı: %+v", s.Access)
	}
	a := &App{set: s}
	a.st.Password = "degisken1"
	if ok, pass := a.checkPassword("eskisifre123"); !ok || pass != p1 {
		t.Fatal("taşınan şifreyle girilemedi")
	}
	if ok, _ := a.checkPassword("degisken1"); !ok {
		t.Fatal("değişken şifreyle girilemedi")
	}
	a.set.NoTempPass = true // değişken şifre kapalı: onunla girilmez, sabit şifre çalışır
	if ok, _ := a.checkPassword("degisken1"); ok {
		t.Fatal("kapalı değişken şifreyle girildi")
	}
	if ok, pass := a.checkPassword("eskisifre123"); !ok || pass != p1 {
		t.Fatal("değişken şifre kapalıyken sabit şifre çalışmadı")
	}
	a.set.NoTempPass = false

	// Birden fazla şifre: her biri kendi yetkisiyle.
	if err := a.passOpLocked("add", "", " Arkadaş  ", "arkadas1234", &host.Perms{Clipboard: true}); err != nil {
		t.Fatal(err)
	}
	p2 := a.set.Passwords[1].ID
	if a.set.Passwords[1].Name != "Arkadaş" || a.set.perms("fixed", p2) != (host.Perms{Clipboard: true}) {
		t.Fatalf("yeni şifre: %+v", a.set.Passwords[1])
	}
	for _, c := range []struct{ name, pw string }{{"kısa", "kisa"}, {"aynı", "arkadas1234"}, {"eski", "eskisifre123"}, {"değişken", "degisken1"}} {
		if a.passOpLocked("add", "", c.name, c.pw, nil) == nil {
			t.Fatalf("kabul edildi: %s", c.name)
		}
	}
	if ok, pass := a.checkPassword("arkadas1234"); !ok || pass != p2 {
		t.Fatal("ikinci şifre tanınmadı")
	}
	if ok, pass := a.checkPassword("degisken1"); !ok || pass != "" {
		t.Fatal("değişken şifre sabit sayıldı")
	}
	if !a.set.setPerms("fixed", p2, host.Perms{Control: true}) || a.set.perms("fixed", p1).Control || !a.set.perms("fixed", p2).Control {
		t.Fatal("şifrelerin yetkileri karıştı")
	}
	if a.set.setPerms("fixed", "yok", host.Perms{Control: true}) {
		t.Fatal("olmayan şifreye yetki verildi")
	}

	// Kaydedilip okununca korunur, yeniden taşınmaz.
	b, _ := json.Marshal(a.set)
	var r Settings
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	r.upgradeAccess()
	if len(r.Passwords) != 2 || r.perms("fixed", p1) != withLock || !r.perms("fixed", p2).Control {
		t.Fatalf("kayıt: %+v", r.Passwords)
	}

	// Şifresiz gelene kilit ekranı ve gizlenenler verilemez; dosya elle değiştirilse bile.
	if r.setPerms("x", "", host.Perms{Control: true}) {
		t.Fatal("geçersiz tür kabul edildi")
	}
	if !r.setPerms("request", "", host.Perms{Control: true, Lock: true, Hidden: true}) || r.Access.Request != (host.Perms{Control: true}) {
		t.Fatalf("şifresize kilit ekranı kaydedildi: %+v", r.Access.Request)
	}
	r.Access.Request.Lock, r.Access.Request.Hidden = true, true
	if p := r.perms("request", ""); p.Lock || p.Hidden {
		t.Fatal("şifresiz gelene verildi")
	}

	// Ad değiştirmek uyandırma anahtarını değiştirmez; şifre değiştirmek ve silmek değiştirir.
	a.set.WakeKey = "k"
	if a.passOpLocked("edit", p2, "Ali", "", nil) != nil || a.set.WakeKey != "k" || a.set.Passwords[1].Name != "Ali" || !a.set.Passwords[1].Perms.Control {
		t.Fatal("ad değişmedi ya da anahtar değişti")
	}
	if a.passOpLocked("edit", p2, "", "yenisifre99", nil) != nil || a.set.WakeKey == "k" {
		t.Fatal("şifre değişince anahtar yenilenmedi")
	}
	if ok, _ := a.checkPassword("arkadas1234"); ok {
		t.Fatal("eski şifre hâlâ geçiyor")
	}
	// Silinen şifreyle bağlı olanın ayrıcalığı düşer.
	if a.passOpLocked("remove", p1, "", "", nil) != nil {
		t.Fatal("silinemedi")
	}
	if ok, _ := a.checkPassword("eskisifre123"); ok || a.set.perms("fixed", p1).Lock {
		t.Fatal("silinen şifre çalışıyor")
	}
}
