//go:build darwin

package desktop

import (
	"os"
	"runtime"
	"testing"
	"time"

	"remotedesk/internal/capture"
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
