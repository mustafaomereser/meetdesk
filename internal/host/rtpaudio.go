package host

import (
	"context"
	"log"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"remotedesk/internal/audio"
)

// Ses: oyun modunda, doğrudan bağlantıda bilgisayarda çalan ses WebRTC ses kanalıyla (Opus)
// gider. Bağlı herkese tek yakalama ve tek kodlayıcı (ffmpeg) paylaştırılır; dinleyen
// kalmayınca birkaç saniye sonra kapanır.

// Ses paketleri RED (RFC 2198) ile gider: her paket önceki iki paketin kopyasını da taşır.
// Mobil veride kaybolan tek tük (ya da art arda iki) paket alıcıda kopyadan geri gelir,
// ses cızırdamaz. Tarayıcı RED desteklemiyorsa düz Opus gider.
const redCopies = 2

func registerRED(m *webrtc.MediaEngine) error {
	return m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: mimeRED, ClockRate: 48000, Channels: 2, SDPFmtpLine: "111/111"},
		PayloadType:        63,
	}, webrtc.RTPCodecTypeAudio)
}

const mimeRED = "audio/red"

// audioOut, bir izleyiciye giden ses izidir (paketleme burada: sıra no, zaman damgası, RED).
type audioOut struct {
	track  *webrtc.TrackLocalStaticRTP
	sender *webrtc.RTPSender
	red    bool
	mu     sync.Mutex
	seq    uint16
	ts     uint32
	prev   [][]byte // son gönderilen paketler (eskiden yeniye)
	opusPT uint8
	last   time.Time
}

func newAudioTrack(pc *webrtc.PeerConnection, offer string) (*audioOut, *webrtc.RTPSender, error) {
	// Tarayıcı RED önerdiyse (Chrome, Edge, Safari) RED; önermediyse düz Opus.
	red := strings.Contains(strings.ToLower(offer), "red/48000/2")
	c := webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}
	if red {
		c = webrtc.RTPCodecCapability{MimeType: mimeRED, ClockRate: 48000, Channels: 2, SDPFmtpLine: "111/111"}
	}
	// Ayrı akış kimliği: tarayıcı sesi görüntüyle eşlemeye (dudak senkronu) çalışmaz. Eşleme
	// sesi görüntünün değişken gecikmesine göre sürekli hızlandırıp yavaşlatır, ses bozulur.
	tr, err := webrtc.NewTrackLocalStaticRTP(c, "audio", "meetdesk-audio")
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
	return &audioOut{track: tr, sender: sender, red: red, seq: uint16(rand.Uint32()), ts: rand.Uint32()}, sender, nil
}

// write, bir Opus paketini (audio.FrameDur süreli) gönderir.
func (a *audioOut) write(pkt []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	const step = uint32(48000 * audio.FrameDur / time.Second)
	// Ara verildiyse (ses kapatılıp açıldı) zaman damgası geçen süre kadar ilerler; yoksa
	// alıcı aradaki boşluğu ağ gecikmesi sanıp tamponunu büyütür.
	now := time.Now()
	if !a.last.IsZero() && now.Sub(a.last) > 200*time.Millisecond {
		a.ts += uint32(now.Sub(a.last)/time.Second*48000) + uint32(now.Sub(a.last)%time.Second*48000/time.Second)
		a.prev = nil
	}
	a.last = now
	payload := pkt
	if a.red {
		if a.opusPT == 0 {
			for _, c := range a.sender.GetParameters().Codecs {
				if strings.EqualFold(c.MimeType, webrtc.MimeTypeOpus) {
					a.opusPT = uint8(c.PayloadType)
				}
			}
		}
		if a.opusPT != 0 {
			payload = redPayload(a.opusPT, step, a.prev, pkt)
			a.prev = append(a.prev, pkt)
			if len(a.prev) > redCopies {
				a.prev = a.prev[1:]
			}
		}
	}
	a.track.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, Marker: false, SequenceNumber: a.seq, Timestamp: a.ts}, Payload: payload})
	a.seq++
	a.ts += step
}

// redPayload, RFC 2198 yükünü kurar: eski kopyaların başlıkları (4 bayt), asıl paketin
// başlığı (1 bayt), sonra eski kopyalar ve asıl paket.
func redPayload(pt uint8, step uint32, prev [][]byte, pkt []byte) []byte {
	n := 1 + len(pkt)
	for _, p := range prev {
		n += 4 + len(p)
	}
	b := make([]byte, 0, n)
	for i, p := range prev {
		if len(p) > 1023 { // blok uzunluğu 10 bit
			continue
		}
		off := step * uint32(len(prev)-i)
		b = append(b, 0x80|pt, byte(off>>6), byte(off<<2)|byte(len(p)>>8), byte(len(p)))
	}
	b = append(b, pt&0x7f)
	for _, p := range prev {
		if len(p) <= 1023 {
			b = append(b, p...)
		}
	}
	return append(b, pkt...)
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
	subs    map[*audioOut]struct{}
	running bool // yakalama + kodlayıcı çalışıyor (kapanma kararı kilit altında verilir)
	idleAt  time.Time
}

// audioSub, izi paylaşılan ses akışına ekler (gerekirse başlatır).
func (srv *Server) audioSub(t *audioOut, bin string) {
	srv.amu.Lock()
	if srv.ahub == nil {
		srv.ahub = &audioHub{subs: map[*audioOut]struct{}{}}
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

func (srv *Server) audioUnsub(t *audioOut) {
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
			subs := make([]*audioOut, 0, len(h.subs))
			for t := range h.subs {
				subs = append(subs, t)
			}
			h.mu.Unlock()
			for _, t := range subs {
				t.write(pkt)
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
		sound() *audioOut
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
				log.Printf("%s: ses gönderiliyor (%s)", s.name, map[bool]string{true: "RED: kayıp paketler kopyadan", false: "düz Opus, tarayıcı RED desteklemiyor"}[t.red])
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
