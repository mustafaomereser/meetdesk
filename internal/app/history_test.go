package app

import (
	"net/http/httptest"
	"strings"
	"testing"

	"remotedesk/internal/host"
)

func TestHistory(t *testing.T) {
	dir := t.TempDir()
	var h history
	h.load(dir)
	h.enter(host.Enter{SID: 1, Name: "Ali", Remote: "r", Kind: "direct", How: "fixed"})
	h.leave(1)
	h.enter(host.Enter{SID: 2, First: 1, Name: "Ali", Remote: "r2", Kind: "tunnel", How: "fixed"}) // kopup döndü
	if len(h.list) != 1 || !h.list[0].Live || h.list[0].End != 0 || h.list[0].Kind != "tunnel" {
		t.Fatalf("dönen kişi yeni satır açtı: %+v", h.list[0])
	}
	h.leave(2)
	for range 1000 {
		h.fail("r", "x", "wrong")
	}
	if len(h.list) != 2 || h.list[1].N != 1000 {
		t.Fatalf("denemeler tek satırda değil: %d", len(h.list))
	}
	for i := range 100 {
		h.fail(string(rune('a'+i)), "x", "wrong")
	}
	if len(h.list) != 1+histFailMax || h.list[0].Name != "Ali" {
		t.Fatalf("deneme yağmuru bağlantıyı sildi: %d", len(h.list))
	}
	for i := range 300 {
		h.enter(host.Enter{SID: 10 + i, Name: "Veli"})
	}
	var h2 history
	h2.load(dir)
	if len(h2.list) != histMax+histFailMax || h2.list[len(h2.list)-1].Live {
		t.Fatalf("kayıt: %d", len(h2.list))
	}
}

func TestMagicPacket(t *testing.T) {
	p := magicPacket([]byte{1, 2, 3, 4, 5, 6})
	if len(p) != 102 || p[0] != 0xff || p[6] != 1 || p[101] != 6 {
		t.Fatal("paket biçimi yanlış")
	}
}

// Uyandırma anahtarı arayüze gitmez; yalnızca "uyandırılabilir" bilgisi gider.
func TestWakeSaveHidden(t *testing.T) {
	a := &App{}
	a.peers.path = t.TempDir() + "/peers.json"
	a.peers.peers = []Peer{{ID: "123456789"}}
	w := httptest.NewRecorder()
	a.handleWakeSave(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"id":"123456789","macs":["AA:BB:CC:DD:EE:FF","bozuk"],"key":"gizli"}`)))
	if w.Code != 200 || len(a.peers.peers[0].MACs) != 1 || a.peers.peers[0].MACs[0] != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("%d %+v", w.Code, a.peers.peers[0])
	}
	w = httptest.NewRecorder()
	a.handlePeers(w, httptest.NewRequest("GET", "/", nil))
	if s := w.Body.String(); strings.Contains(s, "gizli") || strings.Contains(s, "aa:bb") || !strings.Contains(s, `"canWake":true`) {
		t.Fatal(s)
	}
	if a.peers.peers[0].WakeKey != "gizli" {
		t.Fatal("liste okununca anahtar silindi")
	}
}
