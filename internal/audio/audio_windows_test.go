//go:build windows

package audio

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// RD_AUDIO_TEST=<ffmpeg yolu> go test -run TestRun -v ./internal/audio
// Sessizken ve kısa bir sistem sesi çalarken Opus paketlerini sayar.
func TestRun(t *testing.T) {
	bin := os.Getenv("RD_AUDIO_TEST")
	if bin == "" {
		t.Skip("RD_AUDIO_TEST=<ffmpeg> ile çalıştır")
	}
	var mu sync.Mutex
	var n, big int
	var first time.Time
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	go func() {
		time.Sleep(2500 * time.Millisecond)
		exec.Command("powershell", "-NoProfile", "-Command", "(New-Object Media.SoundPlayer 'C:/Windows/Media/Windows Notify System Generic.wav').PlaySync()").Run()
	}()
	err := Run(ctx, bin, func(p []byte) {
		mu.Lock()
		defer mu.Unlock()
		if first.IsZero() {
			first = time.Now()
		}
		n++
		if len(p) > 60 {
			big++
		}
	})
	mu.Lock()
	defer mu.Unlock()
	el := time.Since(first).Seconds()
	t.Logf("hata: %v; %d paket (%.0f/sn), %d tanesi ses içeriyor", err, n, float64(n)/el, big)
	if n < 300 {
		t.Fatalf("çok az paket: %d", n)
	}
	if big == 0 {
		t.Errorf("çalan ses yakalanmadı")
	}
}
