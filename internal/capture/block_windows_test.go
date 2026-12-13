//go:build windows

package capture

import (
	"os"
	"strconv"
	"testing"
)

// RD_BLOCK_TEST=1 RD_BLOCK_X=.. RD_BLOCK_Y=.. RD_BLOCK_TITLE=..: ekranda (x,y) noktasında başlığı
// RD_BLOCK_TITLE olan bir Edge penceresi açıkken tıklama engeli kararını sınar (girdi üretmez).
func TestBlockedAt(t *testing.T) {
	if os.Getenv("RD_BLOCK_TEST") == "" {
		t.Skip("RD_BLOCK_TEST yok")
	}
	x, _ := strconv.Atoi(os.Getenv("RD_BLOCK_X"))
	y, _ := strconv.Atoi(os.Getenv("RD_BLOCK_Y"))
	title := os.Getenv("RD_BLOCK_TITLE")
	defer SetBlocked(nil)

	SetBlocked(nil)
	if BlockedAt(x, y, false) {
		t.Fatal("kural yokken engellendi")
	}
	SetBlocked([]HideRule{{Exe: "msedge.exe", Title: title}})
	if !BlockedAt(x, y, false) {
		t.Fatal("Edge + başlık kuralı: pencere engellenmedi")
	}
	SetBlocked([]HideRule{{Exe: "msedge.exe"}})
	if !BlockedAt(x, y, false) {
		t.Fatal("programın tüm pencereleri kuralı: engellenmedi")
	}
	SetBlocked([]HideRule{{Exe: "msedge.exe", Title: "bambaşka bir başlık"}})
	if BlockedAt(x, y, false) {
		t.Fatal("başka başlık kuralı: yanlışlıkla engellendi")
	}
	SetBlocked([]HideRule{{Exe: "notepad.exe"}})
	if BlockedAt(x, y, false) {
		t.Fatal("başka program kuralı: yanlışlıkla engellendi")
	}
}
