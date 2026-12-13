package app

import (
	"encoding/json"
	"testing"

	"remotedesk/internal/host"
)

func TestAccess(t *testing.T) {
	// Eski ayar dosyası: tek izin kümesi üç giriş türüne de taşınır.
	s := defaultSettings()
	if err := json.Unmarshal([]byte(`{"allowControl":false,"allowClipboard":true,"allowFiles":true,"autoFiles":true,"fixedHash":"x"}`), &s); err != nil {
		t.Fatal(err)
	}
	s.upgradeAccess()
	old := host.Perms{Clipboard: true, Files: true, AutoFiles: true}
	withLock := old
	withLock.Lock = true
	if s.perms("fixed") != withLock || s.perms("password") != old || s.perms("request") != old || s.perms("meeting") != old {
		t.Fatalf("taşınamadı: %+v", s.Access)
	}
	// Kaydedilip okununca korunur, yeniden taşınmaz.
	if !s.setAccess("password", "control", true) || !s.setAccess("fixed", "hidden", true) {
		t.Fatal("değiştirilemedi")
	}
	b, _ := json.Marshal(s)
	var r Settings
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	r.upgradeAccess()
	if !r.perms("password").Control || r.perms("fixed").Control || !r.perms("fixed").Hidden || r.perms("password").Hidden {
		t.Fatalf("türler karıştı: %+v", r.Access)
	}
	// Şifresiz gelene kilit ekranı ve gizlenenler verilemez; dosya elle değiştirilse bile.
	if r.setAccess("request", "lock", true) || r.setAccess("request", "hidden", true) || r.setAccess("x", "control", true) || r.setAccess("fixed", "x", true) {
		t.Fatal("geçersiz yetki kabul edildi")
	}
	r.Access.Request.Lock, r.Access.Request.Hidden = true, true
	if p := r.perms("request"); p.Lock || p.Hidden {
		t.Fatal("şifresiz gelene verildi")
	}
	// Sabit şifre kaldırılınca onunla girmiş olanın ayrıcalığı düşer.
	r.FixedHash = ""
	if p := r.perms("fixed"); p.Lock || p.Hidden {
		t.Fatal("ayrıcalık kaldı")
	}
}
