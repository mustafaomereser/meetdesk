//go:build windows

package capture

import (
	"bytes"
	"os"
	"testing"
	"time"
)

// Gerçek ekrandan 3 sn yakalar (ekrana dokunmaz, görüntü kaydetmez): RD_DXGI_TEST=1 ile çalışır.
func TestDXGILive(t *testing.T) {
	if os.Getenv("RD_DXGI_TEST") != "1" {
		t.Skip("RD_DXGI_TEST=1 değil")
	}
	ds, err := Displays()
	if err != nil {
		t.Fatal(err)
	}
	d := ds[PrimaryIndex(ds)]
	SetHideOwn(true)
	defer SetHideOwn(false)
	t0 := time.Now()
	for range 100 {
		hiddenRects(d)
	}
	t.Logf("karartma hesabı: %v", time.Since(t0)/100)
	c, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	TakeStats()
	n := 0
	for t0 = time.Now(); time.Since(t0) < 3*time.Second; n++ {
		f, err := c.Capture(d)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 && bytes.Count(f.Pix, []byte{0}) == len(f.Pix) {
			t.Error("ilk kare boş")
		}
		time.Sleep(10 * time.Millisecond)
	}
	s := TakeStats()
	if c.dx == nil || c.dx.x == nil || s.New == 0 {
		t.Fatal("DXGI kullanılmadı")
	}
	t.Logf("%d yakalama, %d yeni, %d aynı, kopya ort %v", n, s.New, s.Same, s.Copy/time.Duration(s.New))
	// Aynı ekran GDI ile de alınır: içerik örtüşmeli (arada değişen birkaç piksel olabilir).
	a := bytes.Clone(c.frame.Pix)
	procBitBlt.Call(c.memDC, 0, 0, uintptr(d.W), uintptr(d.H), c.screenDC, uintptr(d.X), uintptr(d.Y), srcCopy)
	procGdiFlush.Call()
	diff := 0
	for i := 0; i < len(a); i += 4 {
		if a[i] != c.frame.Pix[i] || a[i+1] != c.frame.Pix[i+1] || a[i+2] != c.frame.Pix[i+2] {
			diff++
		}
	}
	p := 100 * float64(diff) / float64(d.W*d.H)
	t.Logf("GDI ile farklı piksel: %%%.2f", p)
	if p > 20 {
		t.Error("görüntü GDI ile uyuşmuyor")
	}
}

// Aynı monitörü iki izleyici paylaşınca ikisi de aynı görüntüyü almalı.
func TestDXGILiveShared(t *testing.T) {
	if os.Getenv("RD_DXGI_TEST") != "1" {
		t.Skip("RD_DXGI_TEST=1 değil")
	}
	ds, err := Displays()
	if err != nil {
		t.Fatal(err)
	}
	d := ds[PrimaryIndex(ds)]
	a, err := New()
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := New()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 60 {
		if _, err := a.Capture(d); err != nil {
			t.Fatal(err)
		}
		if i >= 10 && i < 50 {
			if _, err := b.Capture(d); err != nil {
				t.Fatal(err)
			}
		}
		if i == 49 {
			diff := 0
			for j := 0; j < len(a.frame.Pix); j += 4 {
				if !bytes.Equal(a.frame.Pix[j:j+3], b.frame.Pix[j:j+3]) {
					diff++
				}
			}
			p := 100 * float64(diff) / float64(d.W*d.H)
			t.Logf("iki izleyici arasında farklı piksel: %%%.2f", p)
			if p > 20 {
				t.Error("izleyiciler farklı görüntü alıyor")
			}
			b.Close()
		}
	}
}
