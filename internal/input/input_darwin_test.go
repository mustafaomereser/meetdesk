//go:build darwin

package input

import (
	"math"
	"testing"
	"time"
)

func TestMoveRel(t *testing.T) {
	in := New()
	if !load() {
		t.Skip("CoreGraphics yok")
	}
	at := func() cgPoint {
		ev := cgEventCreate(0)
		defer cfRelease(ev)
		return cgEventGetLocation(ev)
	}
	in.Move(0, 0) // eşleme yoksa ham koordinat
	p0 := at()
	in.MoveRel(40, 30)
	time.Sleep(300 * time.Millisecond)
	p1 := at()
	t.Logf("imleç %v -> %v", p0, p1)
	if p1 == p0 {
		t.Skip("imleç kımıldamadı: bu makinede Erişilebilirlik izni yok olabilir")
	}
	if math.Abs(p1.X-p0.X-40) > 2 || math.Abs(p1.Y-p0.Y-30) > 2 {
		t.Fatalf("göreli hareket yanlış: %v -> %v", p0, p1)
	}
}
