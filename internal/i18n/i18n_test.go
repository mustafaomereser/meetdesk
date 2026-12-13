package i18n

import "testing"

func TestT(t *testing.T) {
	Set("en")
	if T("Kopyala") != "Copy" {
		t.Fatalf("Kopyala -> %q", T("Kopyala"))
	}
	if T("sözlükte olmayan") != "sözlükte olmayan" {
		t.Fatal("bilinmeyen metin değişti")
	}
	Set("tr")
	if T("Kopyala") != "Kopyala" {
		t.Fatal("Türkçede çevrildi")
	}
	for in, want := range map[string]string{"tr_TR.UTF-8": "tr", "tr-TR": "tr", `"tr"`: "tr", "en_US": "en", "": "en", "trk": "en"} {
		if fromLocale(in) != want {
			t.Errorf("%q -> %q", in, fromLocale(in))
		}
	}
	if s := System(); s != "tr" && s != "en" {
		t.Fatal(s)
	}
}
