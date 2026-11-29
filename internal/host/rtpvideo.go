package host

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/webrtc/v4"
)

// RTP görüntü: oyun modunda, doğrudan bağlantıda H.264 kareleri veri kanalı yerine
// WebRTC'nin video kanalıyla (RTP) gider. Veri kanalı güvenilir ve sıralıdır: mobil veride
// tek bir kayıp paket, yeniden gelene kadar arkasındaki bütün kareleri bekletir (donma).
// RTP'de kayıp paket tarayıcı tarafından tek tek yeniden istenir (NACK), tarayıcının
// düşük gecikmeli oynatıcısı kareleri hemen gösterir; kurtarılamayan kayıpta anahtar kare
// istenir (PLI). İzleyici gösterdiği her kareyi RTP zaman damgasıyla onaylar: gecikme
// (gönderim → ekranda) buradan ölçülür ve bit hızı buna göre ayarlanır.

// rtpVideo, bir bağlantının video izidir (izleyici teklifinde video alıcısı yoksa nil).
type rtpVideo struct {
	track  *webrtc.TrackLocalStaticRTP
	sender *webrtc.RTPSender

	mu   sync.Mutex
	pk   rtp.Packetizer
	last time.Time

	pli chan struct{} // izleyici anahtar kare istedi (kurtarılamayan kayıp)
}

const rtpMTU = 1200

func newRTPVideo(pc *webrtc.PeerConnection) (*rtpVideo, error) {
	track, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264}, "video", "meetdesk")
	if err != nil {
		return nil, err
	}
	sender, err := pc.AddTrack(track)
	if err != nil {
		return nil, err
	}
	v := &rtpVideo{
		track: track, sender: sender,
		// Yük türü ve SSRC izin bağlandığı yerde yazılır; burada yalnızca parçalama ve
		// zaman damgası (90 kHz) üretilir.
		pk:  rtp.NewPacketizer(rtpMTU, 0, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000),
		pli: make(chan struct{}, 1),
	}
	go func() {
		for {
			pkts, _, err := sender.ReadRTCP()
			if err != nil {
				return
			}
			for _, p := range pkts {
				switch p.(type) {
				case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
					select {
					case v.pli <- struct{}{}:
					default:
					}
				}
			}
		}
	}()
	return v, nil
}

var errNoRTP = errors.New("video izi yok")

// writeFrame, Annex B biçimindeki bir kareyi RTP paketleri olarak gönderir ve karenin
// RTP zaman damgasını döner (izleyicinin onayı bununla eşleşir).
func (v *rtpVideo) writeFrame(data []byte) (uint32, error) {
	if v == nil {
		return 0, errNoRTP
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Now()
	samples := uint32(90000 / maxFPS)
	if !v.last.IsZero() {
		// Gerçek kare aralığı (en az 1 ms, en çok 1 sn): oynatıcı kareleri doğru hızda gösterir.
		d := min(max(now.Sub(v.last), time.Millisecond), time.Second)
		samples = uint32(d * 90000 / time.Second)
	}
	v.last = now
	pkts := v.pk.Packetize(data, samples)
	if len(pkts) == 0 {
		return 0, nil
	}
	ts := pkts[0].Timestamp
	for _, p := range pkts {
		if err := v.track.WriteRTP(p); err != nil {
			return ts, err
		}
	}
	return ts, nil
}

// rtpAck, izleyicinin gösterdiği kare(ler)in onayıdır.
type rtpAck struct {
	ts  uint32 // gösterilen son karenin RTP zaman damgası (0: bilinmiyor)
	has bool
}

// sentLog, gönderilen karelerin RTP zaman damgası → gönderim anı eşlemesidir (son 2 sn).
type sentLog struct {
	ts []uint32
	at []time.Time
}

func (l *sentLog) add(ts uint32, at time.Time) {
	l.ts = append(l.ts, ts)
	l.at = append(l.at, at)
	// 2 sn'den eskileri at
	i := 0
	for i < len(l.at) && at.Sub(l.at[i]) > 2*time.Second {
		i++
	}
	if i > 0 {
		l.ts, l.at = l.ts[i:], l.at[i:]
	}
}

// take, ts'li karenin gönderim anını döner ve ondan öncekileri siler.
func (l *sentLog) take(ts uint32) (time.Time, bool) {
	for i, t := range l.ts {
		if t == ts {
			at := l.at[i]
			l.ts, l.at = l.ts[i+1:], l.at[i+1:]
			return at, true
		}
	}
	return time.Time{}, false
}

// negotiated, izin H.264 ile anlaşılıp anlaşılmadığını söyler (yanıt oluşturulduktan sonra).
func (v *rtpVideo) negotiated(pc *webrtc.PeerConnection) bool {
	for _, tr := range pc.GetTransceivers() {
		if tr.Sender() != v.sender {
			continue
		}
		if tr.Direction() == webrtc.RTPTransceiverDirectionInactive || tr.Direction() == webrtc.RTPTransceiverDirectionRecvonly {
			return false
		}
		for _, c := range v.sender.GetParameters().Codecs {
			if strings.EqualFold(c.MimeType, webrtc.MimeTypeH264) {
				return true
			}
		}
	}
	return false
}
