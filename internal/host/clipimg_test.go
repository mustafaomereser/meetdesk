package host

import (
	"testing"
)

// Sabit şifreyle gelene uyandırma bilgisi gider, diğerlerine gitmez.
func TestWakeOnlyForFixed(t *testing.T) {
	r := newResumeRig()
	fixed := false
	r.s.Auth = func(string) (bool, string) {
		if fixed {
			return true, "p1"
		}
		return true, ""
	}
	r.s.Wake = func() *WakeInfo { return &WakeInfo{MACs: []string{"aa"}, Key: "k"} }
	var hows []string
	r.s.OnEnter = func(e Enter) { hows = append(hows, e.How) }
	see := func() bool {
		c := r.connect(message{Pw: "x"})
		c.want(t, "resume")
		got := false
		for done := false; !done; {
			m := <-c.out
			got = got || m["t"] == "wake"
			done = m["t"] == "perm"
		}
		c.in <- message{T: "bye"}
		r.waitGone(t)
		return got
	}
	if see() {
		t.Fatal("tek kullanımlık şifreyle gelene uyandırma bilgisi verildi")
	}
	fixed = true
	if !see() {
		t.Fatal("sabit şifreyle gelene uyandırma bilgisi gitmedi")
	}
	if len(hows) != 2 || hows[0] != "password" || hows[1] != "fixed" {
		t.Fatal(hows)
	}
}

// Bozuk ya da sırasız parçalar panoya ulaşmadan reddedilir.
func TestRecvImageRejects(t *testing.T) {
	r := newResumeRig()
	r.s.Perms = func(string, string) Perms { return Perms{Clipboard: true} }
	c := r.connect(message{Pw: "dogru-sifre"})
	c.want(t, "resume")
	for _, m := range []message{
		{T: "cimd", N: 0, Size: 1 << 30, Data: "AAAA"},
		{T: "cimd", N: 5, Size: 10, Data: "AAAA"},
		{T: "cimd", N: 0, Size: 2, Data: "AAAA"},
		{T: "cimd", N: 0, Size: 3, Data: "AAAA"}, // tam ama PNG değil
		{T: "cimd", N: 0, Size: 3, Data: "?"},
	} {
		c.in <- m
		if got := c.want(t, "cimok"); got["err"] == nil {
			t.Fatalf("kabul edildi: %+v", m)
		}
	}
	c.in <- message{T: "bye"}
	r.waitGone(t)
}
