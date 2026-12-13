//go:build darwin

package sysutil

import (
	"os"
	"testing"
)

func TestWindowList(t *testing.T) {
	ws := windows()
	if len(ws) == 0 {
		t.Fatal("pencere listesi boş")
	}
	for i, w := range ws {
		if i < 8 {
			t.Logf("pid=%d katman=%d %+v", w.pid, w.layer, w.r)
		}
	}
	pid, ok := ownerAt(10, 5) // menü çubuğu
	t.Logf("menü çubuğundaki pencerenin sahibi: %d (%v), öndeki uygulama: %d", pid, ok, frontPID())
	if OwnWindowAt(10, 5) {
		t.Fatal("test süreci menü çubuğunun sahibi sayıldı")
	}
	if OwnForeground() && frontPID() != int64(os.Getpid()) {
		t.Fatal("tutarsız")
	}
	t.Logf("yazı odağı: %v", TextFocus())
}
