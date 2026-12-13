package host

import (
	"context"
	"time"
)

// Oyunun titreşimi: sanal kola gelen motor güçleri (0-255) izleyiciye "rumble" mesajıyla
// iletilir; izleyici takılı kolu ya da telefonu titretir. Oyunlar saniyede yüzlerce kez
// güncelleyebilir: en yenisi tutulur, en çok 50 Hz gönderilir.

type rumble struct{ big, small uint8 }

const rumbleEvery = 20 * time.Millisecond

// rumble, sürücünün iş parçacığından çağrılır: beklemez, kilit almaz.
func (g *padSlot) rumble(big, small uint8) {
	v := rumble{big, small}
	for {
		select {
		case g.rum <- v:
			return
		default:
		}
		select {
		case <-g.rum: // okunmamış eski değer atılır
		default:
		}
	}
}

func (s *session) rumbleLoop(ctx context.Context) {
	var last rumble
	for {
		select {
		case <-ctx.Done():
			return
		case v := <-s.gp.rum:
			if v == last {
				continue
			}
			last = v
			if s.c.WriteJSON(ctx, map[string]any{"t": "rumble", "l": v.big, "s": v.small}) != nil {
				return
			}
		}
		if !sleepCtx(ctx, rumbleEvery) {
			return
		}
	}
}
