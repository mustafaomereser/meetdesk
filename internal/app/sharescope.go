package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"remotedesk/internal/capture"
)

// Paylaşılan alan: bağlananlar yalnızca izin verilen monitörleri görür; istenirse yalnızca tek
// bir pencere paylaşılır (geri kalanı karartılır, tıklama/klavye yalnızca o pencereye).

// DisplayInfo, ayarlarda gösterilen bir monitördür.
type DisplayInfo struct {
	Key     string `json:"key"`
	N       int    `json:"n"` // 1'den başlayan sıra
	W       int    `json:"w"`
	H       int    `json:"h"`
	Primary bool   `json:"primary"`
	On      bool   `json:"on"` // bağlananlara açık
}

// ShareWin, yalnızca paylaşılan pencere.
type ShareWin struct {
	ID    uint64 `json:"id"`
	Title string `json:"title"`
	Exe   string `json:"exe"`
	Alive bool   `json:"alive"` // pencere hâlâ açık (kapandıysa ekranın tamamı karartılır)
}

func displayKey(d capture.Display) string { return fmt.Sprintf("%d,%d,%d,%d", d.X, d.Y, d.W, d.H) }

// filterDisplays, host'un monitör süzgeci (her oturum ~2 sn'de bir çağırır).
func (a *App) filterDisplays(ds []capture.Display) []capture.Display {
	if capture.ShareWindow() != 0 {
		if i := capture.ShareDisplayIndex(ds); i >= 0 {
			return ds[i : i+1]
		}
		return nil // pencere küçültülmüş/kapalı: ana monitör kalır, tamamı karartılır
	}
	a.mu.Lock()
	off := a.set.HiddenDisplays
	a.mu.Unlock()
	if len(off) == 0 {
		return ds
	}
	var out []capture.Display
	for _, d := range ds {
		if !slices.Contains(off, displayKey(d)) {
			out = append(out, d)
		}
	}
	return out
}

// GET /api/displays
func (a *App) handleDisplays(w http.ResponseWriter, r *http.Request) {
	ds, err := capture.Displays()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	a.mu.Lock()
	off := a.set.HiddenDisplays
	a.mu.Unlock()
	out := make([]DisplayInfo, len(ds))
	for i, d := range ds {
		k := displayKey(d)
		out[i] = DisplayInfo{Key: k, N: i + 1, W: d.W, H: d.H, Primary: d.Primary, On: !slices.Contains(off, k)}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// POST /api/displays {key, on}
func (a *App) handleDisplaySet(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key string `json:"key"`
		On  bool   `json:"on"`
	}
	if err := readJSON(r, &body); err != nil || len(body.Key) > 64 {
		http.Error(w, "geçersiz", 400)
		return
	}
	ds, _ := capture.Displays()
	a.mu.Lock()
	defer a.mu.Unlock()
	off := slices.DeleteFunc(slices.Clone(a.set.HiddenDisplays), func(k string) bool { return k == body.Key })
	if !body.On {
		off = append(off, body.Key)
		open := 0
		for _, d := range ds {
			if !slices.Contains(off, displayKey(d)) {
				open++
			}
		}
		if open == 0 {
			http.Error(w, "En az bir monitör paylaşılmalı.", 400)
			return
		}
	}
	// Artık bağlı olmayan monitörlerin kayıtları da kalır (monitör geri takılınca kapalı kalsın).
	a.set.HiddenDisplays = off
	a.saveSettingsLocked()
	writeOK(w)
}

// POST /api/sharewin {id, title, exe} (id 0: bütün ekran)
func (a *App) handleShareWin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID    uint64 `json:"id"`
		Title string `json:"title"`
		Exe   string `json:"exe"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if body.ID != 0 && !capture.ShareSupported {
		http.Error(w, "Pencere paylaşma bu sistemde yok.", 400)
		return
	}
	capture.SetShareWindow(uintptr(body.ID))
	if body.ID != 0 && !capture.ShareAlive() {
		capture.SetShareWindow(0)
		http.Error(w, "Pencere bulunamadı (kapanmış olabilir). Listeyi yenile.", 400)
		return
	}
	a.mu.Lock()
	if body.ID == 0 {
		a.st.ShareWin = nil
	} else {
		a.st.ShareWin = &ShareWin{ID: body.ID, Title: capture.ShareWindowTitle(), Exe: body.Exe, Alive: true}
	}
	a.broadcastLocked()
	a.mu.Unlock()
	writeOK(w)
}

// shareWinWatch, paylaşılan pencere kapanınca arayüze bildirir (paylaşım kalır: ekran karartık).
func (a *App) shareWinCheck() {
	a.mu.Lock()
	defer a.mu.Unlock()
	sw := a.st.ShareWin
	if sw == nil {
		return
	}
	alive := capture.ShareAlive()
	title := sw.Title
	if alive {
		if t := capture.ShareWindowTitle(); t != "" {
			title = t
		}
	}
	if alive != sw.Alive || title != sw.Title {
		a.st.ShareWin = &ShareWin{ID: sw.ID, Title: title, Exe: sw.Exe, Alive: alive}
		a.broadcastLocked()
	}
}

func (a *App) shareWinLoop(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.shareWinCheck()
	}
}
