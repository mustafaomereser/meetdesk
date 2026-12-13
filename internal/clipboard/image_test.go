package clipboard

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func sample(w, h int) *image.NRGBA {
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			m.SetNRGBA(x, y, color.NRGBA{byte(x * 7), byte(y * 11), byte(x ^ y), 255})
		}
	}
	return m
}

func same(t *testing.T, a, b image.Image) {
	t.Helper()
	if a.Bounds() != b.Bounds() {
		t.Fatalf("boyut: %v, %v", a.Bounds(), b.Bounds())
	}
	for y := range a.Bounds().Dy() {
		for x := range a.Bounds().Dx() {
			r1, g1, b1, _ := a.At(x, y).RGBA()
			r2, g2, b2, _ := b.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 {
				t.Fatalf("%d,%d farklı", x, y)
			}
		}
	}
}

func TestDIB(t *testing.T) {
	for _, w := range []int{1, 2, 3, 5, 64} { // satır hizalama payları
		m := sample(w, 9)
		got, err := decodeDIB(encodeDIB(m))
		if err != nil {
			t.Fatal(err)
		}
		same(t, m, got)
	}
	// Bozuk veri çökertmemeli.
	d := encodeDIB(sample(8, 8))
	for n := range d {
		decodeDIB(d[:n])
	}
	for i := range 40 {
		c := append([]byte(nil), d...)
		c[i] ^= 0xff
		decodeDIB(c)
	}
}

func TestWriteImageRejects(t *testing.T) {
	var buf bytes.Buffer
	png.Encode(&buf, sample(4, 4))
	big := append([]byte(nil), buf.Bytes()...)
	copy(big[16:], []byte{0, 1, 0, 0, 0, 1, 0, 0}) // başlıkta 65536x65536
	for _, b := range [][]byte{nil, []byte("merhaba"), buf.Bytes()[:40], big} {
		if WriteImage(b) == nil {
			t.Fatal("geçersiz resim kabul edildi")
		}
	}
}
