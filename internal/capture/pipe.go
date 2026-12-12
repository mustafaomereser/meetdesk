package capture

import "time"

// copyPipe, ekran kartından kopyalamaları üst üste bindirir. Oyun kartı doldurunca bir kopya
// 15-40 ms sürebiliyor; her birinin bitmesi beklenip sonra yenisi istenirse kare hızı 60'ın
// altına düşer. Burada kopya hâlâ sürerken kare aralığı dolduysa sıradaki de başlatılır.
// Kopya çabuk bitiyorsa tek kopya yolda olur: gecikme artmaz.
type copyPipe struct {
	slots   int           // aynı anda en çok bu kadar kopya
	every   time.Duration // iki kopya başlangıcı arasındaki en kısa süre
	pending []pendingCopy // başlatılmış kopyalar, eskiden yeniye

	// start, yeni ekran görüntüsünü (en çok wait bekleyerek) slot'a kopyalamaya başlar.
	start func(slot int, wait time.Duration) dxgiResult
	// ready, slot'taki kopya bittiyse true döner; block ise bitmesini bekler.
	ready func(slot int, block bool) (bool, error)
}

type pendingCopy struct {
	slot int
	at   time.Time
}

// copyEvery, 60 kare/sn aralığından (16,7 ms) biraz kısadır: kopyadan sonra karartma, imleç ve
// belleğe taşıma da zaman alır; sıradaki kopya bunları karşılayacak kadar erken başlar.
const copyEvery = 13 * time.Millisecond

const copyStall = 250 * time.Millisecond // bundan uzun süren kopya yoklanmaz, bitmesi beklenir

func (p *copyPipe) freeSlot() int {
	for s := range p.slots {
		used := false
		for _, c := range p.pending {
			used = used || c.slot == s
		}
		if !used {
			return s
		}
	}
	return -1
}

// next, biten en yeni kopyayı döner (daha eskileri atılır). Ekran değişmediyse dxgiSame.
func (p *copyPipe) next(wait time.Duration) (pendingCopy, dxgiResult) {
	for {
		now := time.Now()
		for i := len(p.pending) - 1; i >= 0; i-- {
			c := p.pending[i]
			ok, err := p.ready(c.slot, i == 0 && now.Sub(c.at) > copyStall)
			if err != nil {
				return c, dxgiFail
			}
			if ok {
				p.pending = append(p.pending[:0], p.pending[i+1:]...)
				return c, dxgiNew
			}
		}
		n := len(p.pending)
		if slot := p.freeSlot(); slot >= 0 && (n == 0 || now.Sub(p.pending[n-1].at) >= p.every) {
			w := wait
			if n > 0 {
				w = 0 // yoldaki kopya bekletilmez
			}
			switch r := p.start(slot, w); r {
			case dxgiNew:
				p.pending = append(p.pending, pendingCopy{slot, time.Now()})
				continue
			case dxgiSame:
				if n == 0 {
					return pendingCopy{}, dxgiSame
				}
			default:
				return pendingCopy{}, r
			}
		}
		time.Sleep(500 * time.Microsecond)
	}
}

type dxgiResult int

const (
	dxgiFail dxgiResult = iota
	dxgiNew
	dxgiSame
	dxgiStale // paylaşımlı kopyalama: bu izleyici için kare yok, bir kez GDI ile alınmalı
)
