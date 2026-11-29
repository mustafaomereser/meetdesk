//go:build lossy

package host

// Mobil ağ benzetimi: iki WebRTC ucu pion'un sanal ağında (gecikme, dalgalanma, kayıp,
// ara sıra kısa kesinti) veri kanalıyla 60 fps kare yollar; uygulamadaki gibi en çok 4 kare
// onaysız yolda olabilir. Ölçülen: ulaşan kare/sn, en uzun donma, 10 fps altı saniyeler.
//
//	go test -tags lossy -run TestLossy -v ./internal/host

import (
	"encoding/binary"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/logging"
	"github.com/pion/transport/v5/vnet"
	"github.com/pion/webrtc/v4"
)

var lossyWindow = 4

type lossyResult struct {
	fps       float64
	maxGap    time.Duration
	slowSecs  int
	perSecond []int
}

func runLossy(t *testing.T, tuned bool, loss float64, dur time.Duration) lossyResult {
	t.Helper()
	router, err := vnet.NewRouter(&vnet.RouterConfig{CIDR: "10.0.0.0/24", MinDelay: 40 * time.Millisecond, MaxJitter: 25 * time.Millisecond, LoggerFactory: logging.NewDefaultLoggerFactory()})
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(7))
	var rmu sync.Mutex
	burstUntil := time.Time{}
	router.AddChunkFilter(func(c vnet.Chunk) bool {
		rmu.Lock()
		defer rmu.Unlock()
		now := time.Now()
		if now.Before(burstUntil) {
			return false
		}
		if rng.Float64() < 0.00025 { // ~10 sn'de bir ~200 ms kesinti (baz istasyonu, sinyal)
			burstUntil = now.Add(200 * time.Millisecond)
			return false
		}
		return rng.Float64() >= loss
	})
	mk := func(ip string) *vnet.Net {
		n, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{ip}})
		if err != nil {
			t.Fatal(err)
		}
		if err := router.AddNet(n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	hostNet, viewNet := mk("10.0.0.1"), mk("10.0.0.2")
	if err := router.Start(); err != nil {
		t.Fatal(err)
	}
	defer router.Stop()

	seHost := webrtc.SettingEngine{}
	seHost.SetNet(hostNet)
	if tuned {
		tuneSCTP(&seHost)
	}
	seView := webrtc.SettingEngine{}
	seView.SetNet(viewNet)
	hostPC, _ := webrtc.NewAPI(webrtc.WithSettingEngine(seHost)).NewPeerConnection(webrtc.Configuration{})
	viewPC, _ := webrtc.NewAPI(webrtc.WithSettingEngine(seView)).NewPeerConnection(webrtc.Configuration{})
	defer hostPC.Close()
	defer viewPC.Close()

	ctl, _ := viewPC.CreateDataChannel("ctl", nil)
	media, _ := viewPC.CreateDataChannel("media", nil)

	var arrivals []time.Time
	var amu sync.Mutex
	media.OnMessage(func(m webrtc.DataChannelMessage) {
		amu.Lock()
		arrivals = append(arrivals, time.Now())
		amu.Unlock()
		ctl.Send([]byte{1}) // vack
	})

	var hostMedia *webrtc.DataChannel
	ready := make(chan struct{})
	var inflight atomic.Int32
	hostPC.OnDataChannel(func(dc *webrtc.DataChannel) {
		switch dc.Label() {
		case "media":
			hostMedia = dc
			dc.OnOpen(func() { close(ready) })
		case "ctl":
			dc.OnMessage(func(webrtc.DataChannelMessage) { inflight.Add(-1) })
		}
	})

	offer, _ := viewPC.CreateOffer(nil)
	g1 := webrtc.GatheringCompletePromise(viewPC)
	viewPC.SetLocalDescription(offer)
	<-g1
	hostPC.SetRemoteDescription(*viewPC.LocalDescription())
	ans, _ := hostPC.CreateAnswer(nil)
	g2 := webrtc.GatheringCompletePromise(hostPC)
	hostPC.SetLocalDescription(ans)
	<-g2
	viewPC.SetRemoteDescription(*hostPC.LocalDescription())
	select {
	case <-ready:
	case <-time.After(15 * time.Second):
		t.Fatal("kanal açılmadı")
	}

	// 4 Mbps, 60 fps: ~8 KB kare, saniyede bir ~40 KB anahtar kare.
	frame := make([]byte, 8<<10)
	key := make([]byte, 40<<10)
	start := time.Now()
	tick := time.NewTicker(time.Second / 60)
	defer tick.Stop()
	var lastSent time.Time
	n := 0
	for time.Since(start) < dur {
		<-tick.C
		n++
		// uygulamadaki akış kontrolü: en çok 4 kare onaysız; 1 sn onay gelmezse sıfırla
		if inflight.Load() >= int32(lossyWindow) {
			if time.Since(lastSent) < time.Second {
				continue
			}
			inflight.Store(0)
		}
		b := frame
		if n%60 == 0 {
			b = key
		}
		binary.BigEndian.PutUint32(b, uint32(n))
		if err := hostMedia.Send(b); err != nil {
			t.Fatal(err)
		}
		inflight.Add(1)
		lastSent = time.Now()
	}
	time.Sleep(300 * time.Millisecond)

	amu.Lock()
	defer amu.Unlock()
	res := lossyResult{}
	secs := int(dur / time.Second)
	res.perSecond = make([]int, secs)
	prev := start
	for _, a := range arrivals {
		if s := int(a.Sub(start) / time.Second); s >= 0 && s < secs {
			res.perSecond[s]++
		}
		if g := a.Sub(prev); g > res.maxGap {
			res.maxGap = g
		}
		prev = a
	}
	for _, c := range res.perSecond[1:] {
		if c < 10 {
			res.slowSecs++
		}
	}
	res.fps = float64(len(arrivals)) / dur.Seconds()
	return res
}

func TestLossy(t *testing.T) {
	for _, loss := range []float64{0.01, 0.03} {
		for _, tuned := range []bool{false, true} {
			r := runLossy(t, tuned, loss, 30*time.Second)
			t.Logf("kayıp %%%.0f ayarlı=%v: ort %.1f kare/sn, en uzun donma %v, 10 fps altı %d sn\n  %v",
				loss*100, tuned, r.fps, r.maxGap.Round(time.Millisecond), r.slowSecs, r.perSecond)
		}
	}
}

// TestLossyRTO: yeniden gönderim süresi üst sınırı denemesi (%3 kayıp).
func TestLossyRTO(t *testing.T) {
	old := sctpRTOMax
	defer func() { sctpRTOMax = old }()
	for _, rto := range []time.Duration{500 * time.Millisecond, 250 * time.Millisecond, 150 * time.Millisecond} {
		sctpRTOMax = rto
		r := runLossy(t, true, 0.03, 20*time.Second)
		t.Logf("RTO üst %v: ort %.1f kare/sn, en uzun donma %v, 10 fps altı %d sn",
			rto, r.fps, r.maxGap.Round(time.Millisecond), r.slowSecs)
	}
}

// TestLossyWindow: uygulamanın "yolda en çok N kare" sınırının etkisi.
func TestLossyWindow(t *testing.T) {
	defer func() { lossyWindow = 4 }()
	for _, loss := range []float64{0, 0.03} {
		for _, w := range []int{4, 8, 12} {
			lossyWindow = w
			r := runLossy(t, true, loss, 15*time.Second)
			t.Logf("kayıp %%%.0f pencere %d: ort %.1f kare/sn, en uzun donma %v, 10 fps altı %d sn",
				loss*100, w, r.fps, r.maxGap.Round(time.Millisecond), r.slowSecs)
		}
	}
}
