package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Sesli görüşme sinyalleşmesi: bağlanan kişiden gelen WebRTC mesajları ana pencereye
// (SSE), ana pencereden gelenler oturum bağlantısı üzerinden bağlanan kişiye gider.
// Durum akışından (/api/events) ayrı tutulur: o akış eski durumu atabilir, bu akış atmaz.

// pushRTC: mesaj, gönderen kişinin oturum numarasıyla sarılır: {"sid":N,"m":{...}}.
// Ana pencere toplantıda her kişiyle ayrı bir ses bağlantısı kurar.
func (a *App) pushRTC(sid int, msg json.RawMessage) {
	b, _ := json.Marshal(struct {
		SID int             `json:"sid"`
		M   json.RawMessage `json:"m"`
	}{sid, msg})
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.rtcSubs) == 0 {
		// Ana pencere kapalı: sinyal bekletilir, gelen aramada pencere simge durumunda açılır
		// (görüşme orada yürür); istek sağ alttaki panelde Kabul et / Reddet ile görünür.
		a.rtcQueue = append(a.rtcQueue, rtcQueued{b: b, at: time.Now()})
		if len(a.rtcQueue) > 64 {
			a.rtcQueue = a.rtcQueue[len(a.rtcQueue)-64:]
		}
		var t struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(msg, &t) == nil && t.Type == "offer" && !a.opts.Headless {
			go a.openMainMinimized()
		}
		return
	}
	for ch := range a.rtcSubs {
		select {
		case ch <- b:
		default: // pencere yetişemiyor: bu mesaj kaybolur (görüşme zaman aşımına düşer)
		}
	}
}

type rtcQueued struct {
	b  []byte
	at time.Time
}

// openMainMinimized: ana pencere kapalıyken gelen arama için pencereyi simge durumunda açar.
func (a *App) openMainMinimized() {
	if a.mainOpen.Load() || a.uiAddr == "" {
		return
	}
	a.openMin.Store(true)
	a.openUI()
}

// POST /api/call/state {sid}: ana pencere gelen aramayı bildirir (-1: yok). Sağ alttaki panel
// isteği Kabul et / Reddet ile gösterir.
func (a *App) handleCallState(w http.ResponseWriter, r *http.Request) {
	var body struct {
		SID int `json:"sid"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	var ci *CallIn
	a.mu.Lock()
	if body.SID >= 0 {
		name := "Bağlanan kişi"
		for _, s := range a.st.Sessions {
			if s.ID == body.SID && s.Name != "" {
				name = s.Name
			}
		}
		ci = &CallIn{SID: body.SID, Name: name}
	}
	changed := (ci == nil) != (a.st.CallIn == nil) || ci != nil && a.st.CallIn != nil && ci.SID != a.st.CallIn.SID
	a.st.CallIn = ci
	a.broadcastLocked()
	a.mu.Unlock()
	if ci != nil && changed && a.trayOn {
		go a.showPanel()
	}
	writeOK(w)
}

// POST /api/call/answer {accept}: paneldeki Kabul et / Reddet ana penceredeki görüşmeye iletilir.
func (a *App) handleCallAnswer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Accept bool `json:"accept"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	ctl := "reject"
	if body.Accept {
		ctl = "accept"
	}
	b, _ := json.Marshal(map[string]any{"sid": -1, "ctl": ctl})
	a.mu.Lock()
	n := len(a.rtcSubs)
	for ch := range a.rtcSubs {
		select {
		case ch <- b:
		default:
		}
	}
	a.mu.Unlock()
	if n == 0 {
		http.Error(w, "Ana pencere kapalı.", 409)
		return
	}
	writeOK(w)
}

func (a *App) handleRTCEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "stream yok", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	ch := make(chan []byte, 64)
	a.mu.Lock()
	a.rtcSubs[ch] = struct{}{}
	for _, q := range a.rtcQueue { // pencere kapalıyken gelenler (en çok 30 sn önce)
		if time.Since(q.at) < 30*time.Second {
			select {
			case ch <- q.b:
			default:
			}
		}
	}
	a.rtcQueue = nil
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.rtcSubs, ch)
		a.mu.Unlock()
	}()
	fmt.Fprint(w, ": ok\n\n")
	fl.Flush()
	keep := time.NewTicker(20 * time.Second)
	defer keep.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-a.quit:
			return
		case b := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		case <-keep.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
	}
}

func (a *App) handleRTCSend(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	var body struct {
		SID int             `json:"sid"`
		M   json.RawMessage `json:"m"`
	}
	if err != nil || json.Unmarshal(b, &body) != nil || len(body.M) == 0 {
		http.Error(w, "geçersiz istek", 400)
		return
	}
	if err := a.host.SendRTC(body.SID, body.M); err != nil {
		http.Error(w, "Bağlı kimse yok.", 409)
		return
	}
	writeOK(w)
}
