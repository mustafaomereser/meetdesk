package host

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"remotedesk/internal/audio"
)

// Ses: oyun modunda, doğrudan bağlantıda bilgisayarda çalan ses WebRTC ses kanalıyla (Opus)
// gider. Bağlı herkese tek yakalama ve tek kodlayıcı (ffmpeg) paylaştırılır; dinleyen
// kalmayınca birkaç saniye sonra kapanır.

func newAudioTrack(pc *webrtc.PeerConnection) (*webrtc.TrackLocalStaticSample, *webrtc.RTPSender, error) {
	tr, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "audio", "meetdesk")
	if err != nil {
		return nil, nil, err
	}
	sender, err := pc.AddTrack(tr)
	if err != nil {
		return nil, nil, err
	}
	go func() { // RTCP okunmazsa işleyiciler çalışmaz
		buf := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buf); err != nil {
				return
			}
		}
	}()
	return tr, sender, nil
}

func senderHas(pc *webrtc.PeerConnection, s *webrtc.RTPSender, mime string) bool {
	for _, tr := range pc.GetTransceivers() {
		if tr.Sender() != s {
			continue
		}
		if tr.Direction() == webrtc.RTPTransceiverDirectionInactive || tr.Direction() == webrtc.RTPTransceiverDirectionRecvonly {
			return false
		}
		for _, c := range s.GetParameters().Codecs {
			if strings.EqualFold(c.MimeType, mime) {
				return true
			}
		}
	}
	return false
}

type audioHub struct {
	mu      sync.Mutex
	subs    map[*webrtc.TrackLocalStaticSample]struct{}
	running bool // yakalama + kodlayıcı çalışıyor (kapanma kararı kilit altında verilir)
	idleAt  time.Time
}

// audioSub, izi paylaşılan ses akışına ekler (gerekirse başlatır).
func (srv *Server) audioSub(t *webrtc.TrackLocalStaticSample, bin string) {
	srv.amu.Lock()
	if srv.ahub == nil {
		srv.ahub = &audioHub{subs: map[*webrtc.TrackLocalStaticSample]struct{}{}}
	}
	h := srv.ahub
	srv.amu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.subs[t] = struct{}{}
	if !h.running {
		h.running = true
		go h.run(bin)
	}
}

func (srv *Server) audioUnsub(t *webrtc.TrackLocalStaticSample) {
	srv.amu.Lock()
	h := srv.ahub
	srv.amu.Unlock()
	if h == nil {
		return
	}
	h.mu.Lock()
	delete(h.subs, t)
	if len(h.subs) == 0 {
		h.idleAt = time.Now()
	}
	h.mu.Unlock()
}

// idle, dinleyen 5 sn'dir yoksa akışı kapalı işaretler ve true döner.
func (h *audioHub) idle() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) == 0 && time.Since(h.idleAt) > 5*time.Second {
		h.running = false
		return true
	}
	return false
}

func (h *audioHub) run(bin string) {
	var lastErr string
	for {
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
				if h.idle() {
					stop()
					return
				}
			}
		}()
		err := audio.Run(ctx, bin, func(pkt []byte) {
			h.mu.Lock()
			subs := make([]*webrtc.TrackLocalStaticSample, 0, len(h.subs))
			for t := range h.subs {
				subs = append(subs, t)
			}
			h.mu.Unlock()
			for _, t := range subs {
				t.WriteSample(media.Sample{Data: pkt, Duration: audio.FrameDur})
			}
		})
		idled := ctx.Err() != nil
		stop()
		<-done
		if idled {
			return // dinleyen kalmadı (running=false; yeni gelen yeni bir akış başlatır)
		}
		// Aygıt değişti (kulaklık takıldı) ya da ffmpeg kapandı: biraz bekleyip yeniden.
		if err != nil {
			if msg := err.Error(); msg != lastErr {
				lastErr = msg
				log.Printf("ses yakalama durdu, yeniden deneniyor: %v", err)
			}
		}
		time.Sleep(time.Second)
		if h.idle() {
			return
		}
	}
}

// audioLoop, oyun modu açıkken bu oturumun ses izini paylaşılan ses akışına bağlar.
func (s *session) audioLoop(ctx context.Context) {
	c, ok := s.c.(interface {
		sound() *webrtc.TrackLocalStaticSample
	})
	if !ok || c.sound() == nil || s.srv == nil {
		return
	}
	t := c.sound()
	on := false
	defer func() {
		if on {
			s.srv.audioUnsub(t)
		}
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		bin, _, ok := s.videoReady()
		want := ok && s.srv.gameMode() && !s.muted.Load()
		if want != on {
			on = want
			if on {
				s.srv.audioSub(t, bin)
				log.Printf("%s: ses gönderiliyor", s.name)
			} else {
				s.srv.audioUnsub(t)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
