package app

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"remotedesk/internal/host"
)

// Bağlantı geçmişi: bu bilgisayara kim, ne zaman, ne kadar süre bağlandı; hatalı şifre
// denemeleri ve reddedilen istekler. Yalnızca bu bilgisayarda durur (history.json).

const (
	histMax     = 200 // bağlantı kaydı
	histFailMax = 50  // başarısız deneme kaydı: deneme yağdırılsa da bağlantılar silinmesin
)

// HistEntry, geçmişteki bir satırdır.
type HistEntry struct {
	Name   string `json:"name"`
	Remote string `json:"remote"`
	Start  int64  `json:"start"`          // unix ms
	End    int64  `json:"end"`            // 0: sürüyor ya da süresi bilinmiyor (uygulama aniden kapandı)
	Kind   string `json:"kind"`           // tunnel | direct
	How    string `json:"how"`            // fixed | password | request | meeting | (başarısız:) wrong | denied
	Pass   string `json:"pass,omitempty"` // sabit şifreyle girdiyse şifrenin o anki adı
	N      int    `json:"n,omitempty"`    // art arda başarısız deneme sayısı
	Live   bool   `json:"live,omitempty"`

	sid int // ilk oturum numarası (kopup dönünce aynı satır sürer)
}

func (e *HistEntry) failed() bool { return e.How == "wrong" || e.How == "denied" }

type history struct {
	mu   sync.Mutex
	path string
	list []*HistEntry // eskiden yeniye
	live map[int]*HistEntry
}

func (h *history) load(dataDir string) {
	h.path = filepath.Join(dataDir, "history.json")
	h.live = map[int]*HistEntry{}
	if b, err := os.ReadFile(h.path); err == nil {
		json.Unmarshal(b, &h.list)
	}
	for _, e := range h.list {
		e.Live = false
	}
}

func (h *history) saveLocked() {
	var ok, bad int
	keep := make([]*HistEntry, 0, len(h.list))
	for i := len(h.list) - 1; i >= 0; i-- {
		e := h.list[i]
		if e.failed() {
			if bad++; bad > histFailMax {
				continue
			}
		} else if ok++; ok > histMax {
			continue
		}
		keep = append(keep, e)
	}
	for i, j := 0, len(keep)-1; i < j; i, j = i+1, j-1 {
		keep[i], keep[j] = keep[j], keep[i]
	}
	h.list = keep
	b, _ := json.MarshalIndent(h.list, "", " ")
	if err := os.WriteFile(h.path, b, 0o600); err != nil {
		log.Printf("bağlantı geçmişi kaydedilemedi: %v", err)
	}
}

// enter, oturum başlayınca çağrılır. Kopup dönen kişinin önceki satırı sürer.
func (h *history) enter(e host.Enter) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if e.First != 0 {
		for i := len(h.list) - 1; i >= 0; i-- {
			if x := h.list[i]; x.sid == e.First && !x.failed() {
				x.End, x.Live, x.Kind = 0, true, e.Kind
				h.live[e.SID] = x
				h.saveLocked()
				return
			}
		}
	}
	x := &HistEntry{Name: e.Name, Remote: e.Remote, Start: time.Now().UnixMilli(), Kind: e.Kind, How: e.How, Pass: e.Pass, Live: true, sid: e.SID}
	if e.First != 0 {
		x.sid = e.First
	}
	h.list = append(h.list, x)
	h.live[e.SID] = x
	h.saveLocked()
}

func (h *history) leave(sid int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if x := h.live[sid]; x != nil {
		delete(h.live, sid)
		x.End, x.Live = time.Now().UnixMilli(), false
		h.saveLocked()
	}
}

// fail, başarısız denemeyi yazar; aynı yerden 10 dakika içinde gelenler tek satırda sayılır.
func (h *history) fail(remote, name, how string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now().UnixMilli()
	for i := len(h.list) - 1; i >= 0 && i >= len(h.list)-20; i-- {
		if x := h.list[i]; x.How == how && x.Remote == remote && now-x.End < 10*60_000 {
			x.N++
			x.End = now
			h.saveLocked()
			return
		}
	}
	h.list = append(h.list, &HistEntry{Name: name, Remote: remote, Start: now, End: now, How: how, N: 1})
	h.saveLocked()
}

func (a *App) handleHistory(w http.ResponseWriter, r *http.Request) {
	h := &a.hist
	h.mu.Lock()
	out := make([]HistEntry, 0, len(h.list))
	for i := len(h.list) - 1; i >= 0; i-- { // yeniden eskiye
		out = append(out, *h.list[i])
	}
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func (a *App) handleHistoryClear(w http.ResponseWriter, r *http.Request) {
	h := &a.hist
	h.mu.Lock()
	keep := h.list[:0:0]
	for _, e := range h.list {
		if e.Live { // sürenler kalır: süreleri yazılabilsin
			keep = append(keep, e)
		}
	}
	h.list = keep
	h.saveLocked()
	h.mu.Unlock()
	writeOK(w)
}
