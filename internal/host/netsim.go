//go:build netsim

package host

// Test derlemesi (-tags netsim): giden RTP paketlerine kötü ağ taklidi uygular.
// RD_NETSIM="loss=0.03,jitter=40,stall=150,every=3000" (oran, ms).

import (
	"log"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtp"
)

type netsimFactory struct{ loss, jitter, stall, every float64 }

type netsimInterceptor struct {
	interceptor.NoOp
	f netsimFactory
}

func (f netsimFactory) NewInterceptor(string) (interceptor.Interceptor, error) {
	return &netsimInterceptor{f: f}, nil
}

func (n *netsimInterceptor) BindLocalStream(_ *interceptor.StreamInfo, w interceptor.RTPWriter) interceptor.RTPWriter {
	var mu sync.Mutex
	var last time.Time
	stallUntil := time.Time{}
	nextStall := time.Now().Add(time.Duration(n.f.every) * time.Millisecond)
	return interceptor.RTPWriterFunc(func(h *rtp.Header, p []byte, a interceptor.Attributes) (int, error) {
		if rand.Float64() < n.f.loss {
			return len(p), nil
		}
		now := time.Now()
		mu.Lock()
		if n.f.every > 0 && now.After(nextStall) {
			stallUntil = now.Add(time.Duration(n.f.stall) * time.Millisecond)
			nextStall = now.Add(time.Duration(n.f.every*(0.5+rand.Float64())) * time.Millisecond)
		}
		at := now.Add(time.Duration(rand.Float64()*n.f.jitter) * time.Millisecond)
		if at.Before(stallUntil) {
			at = stallUntil
		}
		if at.Before(last) {
			at = last
		}
		last = at
		mu.Unlock()
		hc := h.Clone()
		pc := append([]byte(nil), p...)
		time.AfterFunc(time.Until(at), func() { w.Write(&hc, pc, a) })
		return len(p), nil
	})
}

func init() {
	v := os.Getenv("RD_NETSIM")
	if v == "" {
		return
	}
	f := netsimFactory{}
	for _, kv := range strings.Split(v, ",") {
		k, val, _ := strings.Cut(kv, "=")
		x, _ := strconv.ParseFloat(val, 64)
		switch k {
		case "loss":
			f.loss = x
		case "jitter":
			f.jitter = x
		case "stall":
			f.stall = x
		case "every":
			f.every = x
		}
	}
	log.Printf("netsim: %+v", f)
	testInterceptors = append(testInterceptors, f)
}
