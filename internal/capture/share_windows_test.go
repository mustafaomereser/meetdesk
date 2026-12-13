//go:build windows

package capture

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Pencere paylaşma: gerçek bir pencere açar (Edge uygulama penceresi), yalnızca onu paylaşır ve
// karede pencere dışının karartıldığını, içinin görünür olduğunu; tıklama denetiminin pencere
// içinde serbest, dışında engelli olduğunu sınar. Ekranda kısa süre pencere açılır:
// RD_SHARE_TEST=1 ile çalışır.
func TestShareWindow(t *testing.T) {
	if os.Getenv("RD_SHARE_TEST") != "1" {
		t.Skip("RD_SHARE_TEST=1 değil")
	}
	edge := `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`
	title := "meetdesk-share-test"
	cmd := exec.Command(edge, "--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "e"),
		"--window-size=600,400", "--window-position=200,200",
		"--app=data:text/html,<title>"+title+"</title><body style='background:white'>")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	var id uint64
	for i := 0; i < 100 && id == 0; i++ {
		time.Sleep(100 * time.Millisecond)
		for _, a := range Apps() {
			if a.Title == title {
				id = a.ID
			}
		}
	}
	if id == 0 {
		t.Fatal("test penceresi bulunamadı")
	}
	time.Sleep(700 * time.Millisecond)
	ds, err := Displays()
	if err != nil {
		t.Fatal(err)
	}
	SetShareWindow(uintptr(id))
	defer SetShareWindow(0)
	if !ShareAlive() {
		t.Fatal("ShareAlive false")
	}
	di := ShareDisplayIndex(ds)
	if di < 0 {
		t.Fatal("pencerenin monitörü bulunamadı")
	}
	d := ds[di]
	r := frameRect(uintptr(id))
	t.Logf("pencere %v, monitör %d %+v, başlık %q", r, di, d, ShareWindowTitle())

	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var f *Frame
	for i := 0; i < 5; i++ { // DXGI ilk karede boş dönebilir
		if f, err = c.Capture(d); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	masked := func(x, y int) bool {
		x, y = x-d.X, y-d.Y
		p := f.Pix[y*f.Stride+x*4:]
		return p[0] == p[1] && (p[1] == 0x1f || p[1] == 0x27) && p[2] == p[1]+2
	}
	cx, cy := (r.x0+r.x1)/2, (r.y0+r.y1)/2
	if masked(cx, cy) {
		t.Error("pencerenin ortası karartılmış")
	}
	for _, pt := range [][2]int{{d.X + 5, d.Y + 5}, {d.X + d.W - 5, d.Y + d.H - 5}, {r.x1 + 20, cy}, {cx, r.y1 + 20}} {
		if pt[0] >= d.X+d.W || pt[1] >= d.Y+d.H {
			continue
		}
		if !masked(pt[0], pt[1]) {
			t.Errorf("pencere dışı (%d,%d) karartılmamış", pt[0], pt[1])
		}
	}
	if BlockedAt(cx, cy, true) {
		t.Error("pencerenin içine tıklama engellendi")
	}
	if !BlockedAt(r.x1+20, cy, true) {
		t.Error("pencere dışına tıklama engellenmedi")
	}
	SetShareWindow(0)
	if BlockedAt(r.x1+20, cy, true) && !blockAny.Load() {
		t.Error("paylaşım kapanınca hâlâ engelli")
	}
	if rs := hiddenRects(d).all; len(rs) != 0 && !hideAny.Load() && !hideOwn.Load() {
		t.Errorf("paylaşım kapanınca karartma kaldı: %v", rs)
	}
}
