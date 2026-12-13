package app

import (
	"context"
	"encoding/json"
	"os"
	"testing"
)

func TestParseFree(t *testing.T) {
	var raw []any
	json.Unmarshal([]byte(`[[["hello ","merhaba ",null,null,10],["world","dünya",null,null,10]],null,"tr",null]`), &raw)
	r, err := parseFree(raw)
	if err != nil || r.Text != "hello world" || r.Src != "tr" {
		t.Fatalf("%+v %v", r, err)
	}
	json.Unmarshal([]byte(`[null,null,"tr"]`), &raw)
	if _, err := parseFree(raw); err == nil {
		t.Fatal("boş yanıt hata vermeli")
	}
}

// Ağ gerektirir: MEETDESK_NET=1 go test -run TestTranslateFreeLive ./internal/app
func TestTranslateFreeLive(t *testing.T) {
	if os.Getenv("MEETDESK_NET") == "" {
		t.Skip("ağ testi")
	}
	r, err := translateFree(context.Background(), "Guten Tag", "tr")
	if err != nil || r.Src != "de" || r.Text == "" {
		t.Fatalf("%+v %v", r, err)
	}
	t.Logf("%+v", r)
}
