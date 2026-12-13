//go:build darwin

package clipboard

import (
	"bytes"
	"image/png"
	"testing"

	"github.com/ebitengine/purego/objc"
)

// Gerçek Mac panosu (mac-test): PNG yaz/oku, ekran görüntüsü gibi TIFF koyan programlar, metin.
func TestMacImageRoundtrip(t *testing.T) {
	var buf bytes.Buffer
	png.Encode(&buf, sample(40, 30))
	if err := WriteImage(buf.Bytes()); err != nil {
		t.Fatal(err)
	}
	got, h := Image()
	if got == nil || h == "" {
		t.Fatal("yazılan resim okunamadı")
	}
	img, err := png.Decode(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	same(t, sample(40, 30), img)

	// TIFF (macOS ekran görüntüsü): PNG'ye çevrilip okunmalı.
	withPool(func() {
		d := objc.ID(objc.GetClass("NSData")).Send(sel("dataWithBytes:length:"), &buf.Bytes()[0], uint(buf.Len()))
		rep := objc.ID(objc.GetClass("NSBitmapImageRep")).Send(sel("imageRepWithData:"), d)
		tiff := rep.Send(sel("TIFFRepresentation"))
		pb.Send(sel("clearContents"))
		objc.Send[bool](pb, sel("setData:forType:"), tiff, nsString("public.tiff"))
	})
	got, _ = Image()
	if got == nil {
		t.Fatal("TIFF resim okunamadı")
	}
	if img, err = png.Decode(bytes.NewReader(got)); err != nil {
		t.Fatal(err)
	}
	same(t, sample(40, 30), img)

	// Metin kopyalanınca resim yok sayılır.
	if err := Write("merhaba ğüşİ"); err != nil {
		t.Fatal(err)
	}
	if got, _ = Image(); got != nil {
		t.Fatal("metin varken resim döndü")
	}
	if s, _ := Read(); s != "merhaba ğüşİ" {
		t.Fatalf("metin: %q", s)
	}
}
