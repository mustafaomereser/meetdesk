package capture

import (
	"testing"
	"time"
)

// Yapay kart: her kopya d sürer, kopyalar üst üste binebilir. 60 hızında çağıran bir yakalayıcıya
// saniyede kaç kare düştüğü ve karenin yaşı ölçülür. Gerçek ekran kartı kullanılmaz.
func runPipe(d time.Duration, slots int) (fps, ageMs float64, maxStarts int) {
	done := map[int]time.Time{}
	starts := 0
	p := &copyPipe{slots: slots, every: copyEvery}
	p.start = func(s int, _ time.Duration) dxgiResult {
		starts++
		done[s] = time.Now().Add(d)
		return dxgiNew
	}
	p.ready = func(s int, block bool) (bool, error) {
		if block {
			time.Sleep(time.Until(done[s]))
		}
		return !time.Now().Before(done[s]), nil
	}
	t0, n, age := time.Now(), 0, time.Duration(0)
	due := t0
	for time.Since(t0) < time.Second {
		c, r := p.next(40 * time.Millisecond)
		if r != dxgiNew {
			panic(r)
		}
		n++
		age += time.Since(c.at)
		time.Sleep(1500 * time.Microsecond) // karartma, imleç, kopya
		due = due.Add(time.Second / 60)
		if now := time.Now(); now.Sub(due) > time.Second/60 {
			due = now
		}
		time.Sleep(time.Until(due))
	}
	return float64(n) / time.Since(t0).Seconds(), float64(age.Microseconds()) / 1000 / float64(n), starts
}

func TestCopyPipe(t *testing.T) {
	for _, ms := range []int{1, 4, 10, 14, 15, 16, 20, 30, 40} {
		d := time.Duration(ms) * time.Millisecond
		f1, a1, _ := runPipe(d, 1)
		f3, a3, starts := runPipe(d, copyTestSlots)
		t.Logf("kopya %2d ms: eski %.0f kare/sn, yaş %.1f ms | yeni %.0f kare/sn, yaş %.1f ms (%d kopya)", ms, f1, a1, f3, a3, starts)
		if f3 < 57 {
			t.Errorf("kopya %d ms: %.0f kare/sn", ms, f3)
		}
		if a3 > a1+6 {
			t.Errorf("kopya %d ms: gecikme arttı %.1f -> %.1f ms", ms, a1, a3)
		}
		if starts > 75 {
			t.Errorf("kopya %d ms: gereksiz kopya (%d)", ms, starts)
		}
	}
}

const copyTestSlots = 3

func TestCopyPipeStillScreen(t *testing.T) {
	calls := 0
	p := &copyPipe{slots: 3, every: copyEvery}
	p.ready = func(int, bool) (bool, error) { return calls == 1, nil }
	p.start = func(_ int, w time.Duration) dxgiResult {
		if calls++; calls == 1 {
			return dxgiNew
		}
		if w == 0 {
			t.Error("yolda kopya yokken beklemeden soruldu")
		}
		return dxgiSame
	}
	if _, r := p.next(time.Millisecond); r != dxgiNew {
		t.Fatal(r)
	}
	if _, r := p.next(time.Millisecond); r != dxgiSame {
		t.Fatal(r)
	}
}
