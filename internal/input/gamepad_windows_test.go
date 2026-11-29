//go:build windows

package input

import (
	"os"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// RD_PAD_TEST=1 go test -run TestPad ./internal/input
// ViGEmBus kurulu olmalı. Sanal kolu takar, XInput'tan okuyup karşılaştırır, çıkarır.
func TestPad(t *testing.T) {
	if os.Getenv("RD_PAD_TEST") == "" {
		t.Skip("RD_PAD_TEST=1 ile çalıştır (ViGEmBus gerekli)")
	}
	xget := windows.NewLazySystemDLL("xinput1_4.dll").NewProc("XInputGetState")
	type xstate struct {
		Packet uint32
		Pad    PadState
	}
	read := func() map[int]PadState {
		out := map[int]PadState{}
		for i := 0; i < 4; i++ {
			var st xstate
			if r, _, _ := xget.Call(uintptr(i), uintptr(unsafe.Pointer(&st))); r == 0 {
				out[i] = st.Pad
			}
		}
		return out
	}
	before := read()
	p, err := NewPad()
	if err != nil {
		t.Fatal(err)
	}
	want := PadState{Buttons: 0x1000 | 0x0001, LT: 200, RT: 10, LX: 12000, LY: -32768, RX: 32767, RY: -5}
	var got PadState
	found := false
	for i := 0; i < 40 && !found; i++ {
		if err := p.Update(want); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		for idx, s := range read() {
			if _, old := before[idx]; !old && s == want {
				got, found = s, true
				t.Logf("XInput kol %d: %+v", idx, s)
			}
		}
	}
	p.Close()
	if !found {
		t.Fatalf("sanal kol XInput'ta görünmedi (son: %+v, önce: %v, şimdi: %v)", got, before, read())
	}
	time.Sleep(300 * time.Millisecond)
	if n := len(read()); n != len(before) {
		t.Errorf("kol çıkarılmadı: önce %d, sonra %d", len(before), n)
	}
}
