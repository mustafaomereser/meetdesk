package host

import (
	"context"
	"time"
)

// flow, gönderilip viewer tarafından henüz onaylanmamış kareleri sayar ve
// gidiş-dönüş süresine (RTT) göre aynı anda yolda olabilecek kare sayısını ayarlar.
// RTT'si 100 ms olan bir tünelde sabit 3 kare sınırı hızı ~30 fps'e kilitlerdi;
// burada sınır ≈ en düşük RTT / kare aralığı + 2 olur (4 ile 12 arası).
type flow struct {
	interval time.Duration
	sent     []time.Time
	rtt      time.Duration // üstel ortalama (gösterim için; kuyruk süresini de içerir)
	base     time.Duration // son birkaç saniyedeki en düşük RTT ≈ kuyruksuz gerçek gecikme
	baseAt   time.Time

	// Uyarlamalı bit hızı için: bu kodlayıcıyla görülen en düşük gecikme ve art arda
	// "kuyruk büyüyor" / "rahat" onay sayıları.
	floor   time.Duration
	badRun  int
	goodRun int

	// strict: oyun modu. Gecikme kuyruğa izin verilmez: tıklamanın sonucu ekranda geç
	// görünür (input lag). Pencere kuyruksuz en düşük gecikmeye göre dar tutulur, gecikme
	// biraz artınca bile bit hızı düşer.
	strict bool
	// badD/goodD: gecikme en düşüğün bu kadar üstündeyse "kötü" / altındaysa "rahat"
	// (0: varsayılan). RTP'de ölçüm ekran yenilemesini ve ağ dalgalanmasını da içerir.
	badD, goodD time.Duration
}

// newRTPFlow: RTP görüntü için yalnızca gecikme ölçümü (pencere yok). Kuyruk birikmediği
// için gerçek tıkanıklık gecikmenin belirgin artmasıyla görünür; eşik daha geniştir.
func newRTPFlow(fps int) *flow {
	f := newGameFlow(fps)
	f.badD, f.goodD = 60*time.Millisecond, 25*time.Millisecond
	return f
}

func newFlow(fps int) *flow { return &flow{interval: time.Second / time.Duration(fps)} }

func newGameFlow(fps int) *flow {
	f := newFlow(fps)
	f.strict = true
	return f
}

// badLimit: art arda bu kadar "gecikme büyüyor" onayı bit hızını düşürür.
func (f *flow) badLimit() int {
	if f.strict {
		return 12
	}
	return 30
}

func (f *flow) onSend() { f.sent = append(f.sent, time.Now()) }

func (f *flow) onAck() {
	if len(f.sent) == 0 {
		return
	}
	d := time.Since(f.sent[0])
	f.sent = f.sent[1:]
	f.observe(d)
}

// observe, bir karenin gönderimden onaya kadar geçen süresini işler (RTT, en düşük
// gecikme, bit hızı için "kuyruk büyüyor / rahat" sayaçları).
func (f *flow) observe(d time.Duration) {
	if f.rtt == 0 {
		f.rtt = d
	} else {
		f.rtt = (f.rtt*7 + d) / 8
	}
	// Pencere ortalamaya göre ayarlanırsa kendi kuyruğunu büyütür (kuyruk → RTT artar →
	// pencere büyür). En düşük RTT kuyruktan etkilenmez; ağ değişirse 5 sn'de bir tazelenir.
	if f.base == 0 || d < f.base || time.Since(f.baseAt) > 5*time.Second {
		f.base, f.baseAt = d, time.Now()
	}
	if f.floor == 0 || d < f.floor {
		f.floor = d
	}
	bad, good := 150*time.Millisecond, 50*time.Millisecond
	if f.strict {
		bad, good = 30*time.Millisecond, 15*time.Millisecond
	}
	if f.badD > 0 {
		bad, good = f.badD, f.goodD
	}
	switch {
	case d > f.floor+bad:
		f.badRun++
		f.goodRun = 0
	case d < f.floor+good:
		f.goodRun++
		f.badRun = 0
	default:
		f.badRun = 0
	}
}

func (f *flow) inflight() int { return len(f.sent) }

func (f *flow) limit() int {
	// Alt sınır 4: ffmpeg ilk çıktıdan önce birkaç giriş karesi biriktirir;
	// daha dar pencere başlangıçta kilitlenmeye yol açar.
	if f.strict {
		// Kuyrukla büyüyen "son 5 sn'nin en düşüğü" değil, bu kodlayıcıyla görülen en düşük
		// gecikme: pencere kendi kuyruğunu büyütmesin.
		n := int(f.floor/f.interval) + 2
		return max(4, min(n, 8))
	}
	n := int(f.base/f.interval) + 2
	return max(4, min(n, 12))
}

// full, yeni kare gönderilmemesi gerekiyorsa true döner. Uzun süredir onay gelmiyorsa
// (viewer bir onayı kaçırdıysa) sayaç sıfırlanır, akış kilitlenmez.
func (f *flow) full() bool {
	if len(f.sent) > 0 && time.Since(f.sent[0]) > time.Second {
		f.sent = f.sent[:0]
	}
	return len(f.sent) >= f.limit()
}

// perf, host tarafındaki gerçek kare hızını ve yakalama süresini viewer'a bildirir.
type perf struct {
	start  time.Time
	frames int
	capSum time.Duration
	caps   int
}

func (p *perf) capture(d time.Duration) { p.capSum += d; p.caps++ }
func (p *perf) frame()                  { p.frames++ }

func (p *perf) report(ctx context.Context, c Conn, fl *flow, w, h, bitrate int) {
	el := time.Since(p.start)
	if p.start.IsZero() {
		p.start = time.Now()
		return
	}
	if el < 2*time.Second {
		return
	}
	var capMs float64
	if p.caps > 0 {
		capMs = float64(p.capSum.Microseconds()) / float64(p.caps) / 1000
	}
	c.WriteJSON(ctx, map[string]any{
		"t":    "hstat",
		"fps":  float64(p.frames) / el.Seconds(),
		"cap":  capMs,
		"rtt":  fl.rtt.Milliseconds(),
		"base": fl.base.Milliseconds(),
		"win":  fl.limit(),
		"br":   bitrate,
		"w":    w, "h": h,
	})
	*p = perf{start: time.Now()}
}

func drainAcks(ch chan struct{}, fl *flow) {
	for {
		select {
		case <-ch:
			fl.onAck()
		default:
			return
		}
	}
}

func clearChan(ch chan struct{}) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}
