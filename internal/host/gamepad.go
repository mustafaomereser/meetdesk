package host

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"remotedesk/internal/input"
)

// Oyun kolu: izleyici kolun durumunu XInput düzeninde "pad" mesajıyla gönderir (yalnızca
// değişince, ayrıca saniyede bir canlılık tekrarı). Her bağlanan kişiye ayrı bir sanal
// Xbox 360 kolu takılır (ilk mesajda); oturum bitince sıfırlanıp çıkarılır.

// padTimeout: bu süre mesaj gelmezse (bağlantı takıldı) kol sıfırlanır, basılı tuş kalmaz.
const padTimeout = 2500 * time.Millisecond

type padSlot struct {
	mu    sync.Mutex
	pad   *input.Pad
	at    time.Time   // son "pad" mesajı
	zero  bool        // kola en son sıfır durumu gönderildi
	retry time.Time   // kol takılamadıysa bir sonraki deneme
	err   string      // izleyiciye bildirilen son hata
	gone  bool        // oturum bitti: kol artık bu oturumun değil
	rum   chan rumble // oyunun titreşimi (en yenisi; rumble.go)
}

func clampAxis(v int) int16 { return int16(min(max(v, -32768), 32767)) }
func clampTrig(v int) uint8 { return uint8(min(max(v, 0), 255)) }

// handlePad, izleyiciden gelen kol durumunu sanal kola uygular.
func (s *session) handlePad(ctx context.Context, m *message) {
	st := input.PadState{
		Buttons: uint16(m.B), LT: clampTrig(m.LT), RT: clampTrig(m.RT),
		LX: clampAxis(m.LX), LY: clampAxis(m.LY), RX: clampAxis(m.RX), RY: clampAxis(m.RY),
	}
	g := &s.gp
	g.mu.Lock()
	if g.gone {
		g.mu.Unlock()
		return
	}
	g.at = time.Now()
	var notify map[string]any
	if g.pad == nil {
		if st == (input.PadState{}) || time.Now().Before(g.retry) {
			g.mu.Unlock()
			return
		}
		p, err := input.NewPad()
		if err != nil {
			g.retry = time.Now().Add(5 * time.Second)
			if msg := err.Error(); msg != g.err {
				g.err = msg
				log.Printf("%s: oyun kolu takılamadı: %v", s.name, err)
				notify = map[string]any{"t": "padstat", "ok": false, "msg": msg, "driver": errors.Is(err, input.ErrNoPadDriver)}
			}
			g.mu.Unlock()
			if notify != nil {
				s.c.WriteJSON(ctx, notify)
			}
			return
		}
		g.pad, g.err = p, ""
		p.OnRumble(g.rumble)
		log.Printf("%s: sanal oyun kolu takıldı", s.name)
		s.padEvent(true)
		notify = map[string]any{"t": "padstat", "ok": true}
	}
	if err := g.pad.Update(st); err != nil {
		log.Printf("%s: %v", s.name, err)
	}
	g.zero = st == input.PadState{}
	g.mu.Unlock()
	if notify != nil {
		s.c.WriteJSON(ctx, notify)
	}
}

// padReset, basılı düğme/çubuk kalmasın diye kola sıfır durumu gönderir.
func (s *session) padReset() {
	g := &s.gp
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.pad != nil && !g.zero {
		g.pad.Update(input.PadState{})
		g.zero = true
	}
}

// takePad, biten oturumdan kolu (sıfırlanmış olarak) alır.
func (s *session) takePad() *input.Pad {
	g := &s.gp
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.pad
	g.pad, g.gone = nil, true
	if p != nil {
		p.OnRumble(nil)
		if !g.zero {
			p.Update(input.PadState{})
		}
	}
	return p
}

func closePad(s *session, p *input.Pad) {
	if p == nil {
		return
	}
	p.Close()
	log.Printf("%s: sanal oyun kolu çıkarıldı", s.name)
	s.padEvent(false)
}

// givePad, kopup dönen kişiye bekletilen kolunu geri verir (oyun açısından kol hiç çıkmadı).
func (s *Server) givePad(sess *session, e *resumeEntry) {
	s.mu.Lock()
	p := e.pad
	e.pad = nil
	s.mu.Unlock()
	if p == nil {
		return
	}
	g := &sess.gp
	g.mu.Lock()
	g.pad, g.zero, g.at = p, true, time.Now()
	g.mu.Unlock()
	p.OnRumble(g.rumble)
	if s.OnPad != nil {
		s.OnPad(e.padUser, e.name, false)
	}
	sess.padEvent(true)
}

// padLoop, mesajlar kesilirse kolu sıfırlar (kolu oturum sonunda Server.park alır).
func (s *session) padLoop(ctx context.Context) {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		g := &s.gp
		g.mu.Lock()
		stale := g.pad != nil && !g.zero && time.Since(g.at) > padTimeout
		g.mu.Unlock()
		if stale {
			s.padReset()
		}
	}
}

// padEvent, kolun takıldığını/çıkarıldığını yerel arayüze bildirir (Oyun sayfasındaki liste).
func (s *session) padEvent(on bool) {
	if s.srv != nil && s.srv.OnPad != nil {
		go s.srv.OnPad(s.sid, s.name, on)
	}
}
