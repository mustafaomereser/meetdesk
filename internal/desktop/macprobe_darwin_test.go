//go:build darwin

package desktop

import (
	"image"
	"image/png"
	"os"
	"runtime"
	"testing"
	"time"

	"remotedesk/internal/capture"
	"remotedesk/internal/sysutil"
)

// Bu testler gerçek bir Mac'te (GitHub macos runner, .github/workflows/mac-test.yml) AppKit'le
// çalışır: ana iş parçacığında olay döngüsü döner, testler ayrı goroutine'de.

func init() { runtime.LockOSThread() }

func TestMain(m *testing.M) {
	RunMain(func() {
		select { // AppKit ana iş parçacığında hazır olsun
		case <-mainReadyCh:
		case <-time.After(10 * time.Second):
		}
		os.Exit(m.Run())
	})
}

// redWindow: Cocoa koordinatında (sol alt) kırmızı, her şeyin üstünde bir pencere.
func redWindow(x, y, w, h float64, sharing int) uintptr {
	res := make(chan uintptr, 1)
	onMain(func() {
		win := msgInitWin(msgID(class("NSWindow"), sel("alloc")), sel("initWithContentRect:styleMask:backing:defer:"),
			cgRect{cgPoint{x, y}, cgSize{w, h}}, 0, 2, false)
		msgBool(win, sel("setOpaque:"), true)
		msgID1(win, sel("setBackgroundColor:"), msgColor(class("NSColor"), sel("colorWithSRGBRed:green:blue:alpha:"), 1, 0, 0, 1))
		msgInt(win, sel("setLevel:"), 1000)
		msgInt(win, sel("setSharingType:"), sharing)
		msgBool(win, sel("setReleasedWhenClosed:"), false)
		msgID1(win, sel("orderFrontRegardless"), 0)
		res <- win
	})
	return <-res
}

func closeWin(win uintptr) {
	done := make(chan struct{})
	onMain(func() { msgID1(win, sel("orderOut:"), 0); close(done) })
	<-done
}

// redAt: yakalanan karede (nokta koordinatı, sol üst) kırmızı var mı.
func redAt(t *testing.T, c *capture.Capturer, d capture.Display, x, y float64) (bool, bool) {
	var f *capture.Frame
	for i := 0; i < 30; i++ {
		var err error
		if f, err = c.Capture(d); err == nil && f != nil && f.W > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if f == nil || f.W == 0 {
		return false, false
	}
	sx, sy := float64(f.W)/float64(d.W), float64(f.H)/float64(d.H)
	px, py := int(x*sx), int(y*sy)
	i := py*f.Stride + px*4
	b, g, r := f.Pix[i], f.Pix[i+1], f.Pix[i+2]
	t.Logf("  piksel (%d,%d) kare %dx%d: R=%d G=%d B=%d", px, py, f.W, f.H, r, g, b)
	return r > 200 && g < 70 && b < 70, true
}

func TestOverlayCapture(t *testing.T) {
	ds, err := capture.Displays()
	if err != nil || len(ds) == 0 {
		t.Skipf("monitör yok: %v", err)
	}
	d := ds[0]
	c, err := capture.New()
	if err != nil {
		t.Skip(err)
	}
	defer c.Close()
	mainH := float64(d.H)
	for _, tc := range []struct {
		name    string
		sharing int
	}{{"varsayılan (readOnly)", 1}, {"sharingType=none", 0}} {
		win := redWindow(200, mainH-500, 300, 300, tc.sharing)
		time.Sleep(1500 * time.Millisecond)
		red, ok := redAt(t, c, d, 350, 350)
		closeWin(win)
		time.Sleep(500 * time.Millisecond)
		t.Logf("SONUÇ %s: yakalandı=%v kırmızı görünüyor=%v", tc.name, ok, red)
	}
}

func TestStatusItem(t *testing.T) {
	icon, _ := os.ReadFile("../../web/icon.png")
	clicked := make(chan int, 4)
	ok := StatusItem(icon, "Meetdesk test", func() []MenuItem {
		return []MenuItem{
			{Label: "Aç", Bold: true, OnClick: func() { clicked <- 0 }},
			{},
			{Label: "Açık", Checked: true, OnClick: func() { clicked <- 2 }},
			{Label: "Kapalı öğe", Disabled: true},
		}
	})
	if !ok {
		t.Fatal("menü çubuğu simgesi kurulamadı")
	}
	SetStatusBadge(true)
	SetStatusTooltip("2 kişi bağlı")
	res := make(chan [3]int, 1)
	onMain(func() {
		m := msgID(stItem, sel("menu"))
		msgID1(stDelegate, sel("menuNeedsUpdate:"), m)
		n := int(msgID(m, sel("numberOfItems")))
		st := int(msgID(msgID1(m, sel("itemAtIndex:"), 2), sel("state")))
		en := int(msgID(msgID1(m, sel("itemAtIndex:"), 3), sel("isEnabled"))) & 0xff
		msgID1(stDelegate, sel("rdStatusClick:"), msgID1(m, sel("itemAtIndex:"), 2))
		res <- [3]int{n, st, en}
	})
	r := <-res
	if r[0] != 4 || r[1] != 1 || r[2] != 0 {
		t.Fatalf("menü: öğe=%d işaret=%d kapalı öğe etkin=%d", r[0], r[1], r[2])
	}
	select {
	case i := <-clicked:
		if i != 2 {
			t.Fatalf("yanlış öğe tıklandı: %d", i)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tıklama gelmedi")
	}
	if !StatusOn() {
		t.Fatal("StatusOn false")
	}
	time.Sleep(500 * time.Millisecond) // ekran görüntüsünde menü çubuğu görünsün
}

func TestPanelWindow(t *testing.T) {
	win, ok := OpenPanelWindow("about:blank", "Panel", 360, 560, nil)
	if !ok {
		t.Fatal("panel açılamadı")
	}
	res := make(chan [3]float64, 1)
	onMain(func() {
		var fr func(id, sel uintptr) cgRect
		if runtime.GOARCH == "arm64" {
			registerRectGetter(&fr)
			r := fr(win, sel("frame"))
			res <- [3]float64{r.Origin.X, r.Origin.Y, float64(msgID(win, sel("level")))}
			return
		}
		res <- [3]float64{-1, -1, float64(msgID(win, sel("level")))}
	})
	r := <-res
	loadCG()
	b := cgDisplayBounds(cgMainDisplayID())
	t.Logf("panel: x=%.0f y=%.0f seviye=%.0f ekran %.0fx%.0f", r[0], r[1], r[2], b.Size.W, b.Size.H)
	if r[2] != 3 {
		t.Fatal("panel üstte durmuyor")
	}
	if r[0] >= 0 && (r[0] < b.Size.W/2 || r[1] > b.Size.H/2) {
		t.Fatal("panel sağ altta değil")
	}
	CloseWebWindow(win)
}

// colorAt: yakalanan karede (nokta koordinatı) pikselin rengi.
func colorAt(t *testing.T, c *capture.Capturer, d capture.Display, x, y float64) (r, g, b int) {
	f, err := c.Capture(d)
	if err != nil || f == nil {
		t.Fatalf("yakalanamadı: %v", err)
	}
	sx, sy := float64(f.W)/float64(d.W), float64(f.H)/float64(d.H)
	i := int(y*sy)*f.Stride + int(x*sx)*4
	return int(f.Pix[i+2]), int(f.Pix[i+1]), int(f.Pix[i])
}

func onMainWait(f func()) {
	done := make(chan struct{})
	onMain(func() { f(); close(done) })
	<-done
}

func TestInkOverlay(t *testing.T) {
	ds, _ := capture.Displays()
	if len(ds) == 0 {
		t.Skip("monitör yok")
	}
	d := ds[0]
	c, err := capture.New()
	if err != nil {
		t.Skip(err)
	}
	defer c.Close()
	// Ortadan geçen kalın kırmızı yatay çizgi (noktalar 0..10000).
	inkAdd("kalem", false, "#ff0000", 60, d.X, d.Y, d.W, d.H, []int{2000, 5000, 8000, 5000}, true)
	time.Sleep(800 * time.Millisecond)
	onMainWait(func() {
		for k, sc := range inkScreens {
			subs := msgID(sc.root, sel("sublayers"))
			n := 0
			if subs != 0 {
				n = int(msgID(subs, sel("count")))
			}
			t.Logf("katman penceresi %s: pencere=%x görünür=%d kök=%x alt katman=%d", k, sc.win, msgID(sc.win, sel("isVisible"))&0xff, sc.root, n)
		}
		for id, l := range inkLines {
			t.Logf("çizgi %s: katman=%x nokta=%v yol=%x", id, l.layer, l.pts, msgID(l.layer, sel("path")))
		}
	})
	// CGDisplayStream ilk karelerde eskiyi verebilir: birkaç kez bak.
	var r, g, b int
	for i := 0; i < 20; i++ {
		if r, g, b = colorAt(t, c, d, float64(d.W)/2, float64(d.H)/2); r > 200 && g < 80 && b < 80 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	savePNG(t, c, d, "../../shots/ink.png")
	t.Logf("çizgi ortası: R=%d G=%d B=%d", r, g, b)
	if r < 200 || g > 80 || b > 80 {
		t.Fatal("çizgi ekranda görünmüyor")
	}
	inkRemove("kalem")
	gone := false
	for i := 0; i < 20 && !gone; i++ {
		time.Sleep(100 * time.Millisecond)
		r, g, b = colorAt(t, c, d, float64(d.W)/2, float64(d.H)/2)
		gone = !(r > 200 && g < 80 && b < 80)
	}
	if !gone {
		t.Fatal("silinen çizgi duruyor")
	}
	// Lazer: biter bitmez söner, 1,5 sn sonra kaybolur.
	inkAdd("lazer", true, "#00ff00", 10, d.X, d.Y, d.W, d.H, []int{1000, 1000, 3000, 1000}, true)
	time.Sleep(2200 * time.Millisecond)
	var n int
	onMainWait(func() { n = len(inkLines) })
	if n != 0 {
		t.Fatalf("lazer sönmedi: %d çizgi", n)
	}
	// İşaret dairesi: 1,2 sn'de sabit yanar; halka merkezden ~29 nokta uzakta.
	ping(500, 400, "#0000ff")
	time.Sleep(1000 * time.Millisecond)
	for i := 0; i < 10; i++ {
		if r, g, b = colorAt(t, c, d, 500+29, 400); b > 180 && r < 90 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("işaret halkası: R=%d G=%d B=%d", r, g, b)
	if b < 180 || r > 90 {
		t.Fatal("işaret dairesi görünmüyor")
	}
	clickRipple(300, 300)
	time.Sleep(900 * time.Millisecond)
	if SetPrivacy(true, nil) {
		t.Fatal("gizlilik perdesi macOS'ta açılmamalı")
	}
}

func savePNG(t *testing.T, c *capture.Capturer, d capture.Display, path string) {
	f, err := c.Capture(d)
	if err != nil {
		return
	}
	img := image.NewRGBA(image.Rect(0, 0, f.W, f.H))
	for y := 0; y < f.H; y++ {
		for x := 0; x < f.W; x++ {
			i, j := y*f.Stride+x*4, y*img.Stride+x*4
			img.Pix[j], img.Pix[j+1], img.Pix[j+2], img.Pix[j+3] = f.Pix[i+2], f.Pix[i+1], f.Pix[i], 255
		}
	}
	os.MkdirAll("../../shots", 0o755)
	if w, err := os.Create(path); err == nil {
		png.Encode(w, img)
		w.Close()
	}
}

// Meetdesk'in kendi penceresi ve yazı alanı algılama (sysutil, AppKit'li süreçte).
func TestOwnWindowAndTextFocus(t *testing.T) {
	type res struct{ win, field uintptr }
	ch := make(chan res, 1)
	onMain(func() {
		const titled = 1
		r := cgRect{cgPoint{300, 200}, cgSize{400, 200}} // Cocoa: sol alt
		win := msgInitWin(msgID(class("NSWindow"), sel("alloc")), sel("initWithContentRect:styleMask:backing:defer:"), r, titled, 2, false)
		msgBool(win, sel("setReleasedWhenClosed:"), false)
		f := msgFrame(msgID(class("NSTextField"), sel("alloc")), sel("initWithFrame:"), cgRect{cgPoint{20, 80}, cgSize{300, 24}})
		msgID1(msgID(win, sel("contentView")), sel("addSubview:"), f)
		app := msgID(class("NSApplication"), sel("sharedApplication"))
		msgInt(app, sel("setActivationPolicy:"), 0)
		msgID1(win, sel("makeKeyAndOrderFront:"), 0)
		msgBool(app, sel("activateIgnoringOtherApps:"), true)
		msgID1(win, sel("makeFirstResponder:"), f)
		ch <- res{win, f}
	})
	r := <-ch
	time.Sleep(1500 * time.Millisecond)
	loadCG()
	mainH := cgDisplayBounds(cgMainDisplayID()).Size.H
	// Pencerenin ortası (bizim koordinat: sol üst)
	x, y := 500, int(mainH-300)
	t.Logf("kendi penceresi (%d,%d): %v, öndeki biz miyiz: %v, yazı odağı: %v", x, y, sysutil.OwnWindowAt(x, y), sysutil.OwnForeground(), sysutil.TextFocus())
	if !sysutil.OwnWindowAt(x, y) {
		t.Errorf("kendi penceremiz tanınmadı (biz pid=%d):%s", os.Getpid(), sysutil.DebugWindows())
	}
	if sysutil.OwnWindowAt(5, int(mainH)-5) {
		t.Error("Dock bizim sayıldı")
	}
	if !sysutil.OwnForeground() {
		t.Error("öndeki uygulama biz değiliz")
	}
	if !sysutil.TextFocus() {
		t.Log("yazı odağı algılanmadı: bu makinede Erişilebilirlik izni olmayabilir")
	}
	closeWin(r.win)
}
