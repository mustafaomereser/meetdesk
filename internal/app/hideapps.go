package app

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"remotedesk/internal/capture"
)

// Gizlenen programlar/pencereler: bağlananlara giden görüntüde karartılır (bu bilgisayarda
// görünmeye devam eder). Liste kalıcıdır; program kapalıyken de listede durur.

// HiddenApp, bir gizleme kuralıdır:
//   - Exe + Title: o programın başlığında Title geçen pencereleri (ör. Chrome'daki "WhatsApp Web")
//   - yalnızca Exe: programın bütün pencereleri
//   - yalnızca Title: hangi programda olursa olsun başlığında Title geçen pencereler
type HiddenApp struct {
	Exe   string `json:"exe"`
	Title string `json:"title,omitempty"`
	Name  string `json:"name"` // gösterilecek ad
	// Show: bağlananlar görür ama tıklayamaz/yazamaz (false: karartılır; karartılan da
	// tıklanamaz).
	Show bool `json:"show,omitempty"`
}

func (h HiddenApp) key() string { return h.Exe + "|" + strings.ToLower(h.Title) }

// applyHiddenLocked, listeyi yakalamaya ve arayüze yansıtır. a.mu tutulurken çağrılır.
func (a *App) applyHiddenLocked() {
	var hide, block []capture.HideRule
	for _, h := range a.set.HiddenApps {
		r := capture.HideRule{Exe: h.Exe, Title: h.Title}
		block = append(block, r)
		if !h.Show {
			hide = append(hide, r)
		}
	}
	capture.SetHidden(hide)
	capture.SetBlocked(block)
	capture.SetHideOwn(!a.set.ShowSelf) // Meetdesk'in kendi pencereleri (şifre, ayarlar): varsayılan karartılır
	a.st.HiddenApps = append([]HiddenApp{}, a.set.HiddenApps...)
	a.st.HideSupported = capture.HideSupported
}

// GET /api/hide/apps: ekranda penceresi olan programlar.
func (a *App) handleHideApps(w http.ResponseWriter, r *http.Request) {
	apps := capture.Apps()
	if apps == nil {
		apps = []capture.RunningApp{}
	}
	slices.SortFunc(apps, func(x, y capture.RunningApp) int {
		return strings.Compare(strings.ToLower(x.Title), strings.ToLower(y.Title))
	})
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(apps)
}

// POST /api/hide {exe, title, name, on}
func (a *App) handleHide(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Exe   string `json:"exe"`
		Title string `json:"title"`
		Name  string `json:"name"`
		On    bool   `json:"on"`
		Show  bool   `json:"show"` // görünsün, yalnızca tıklanamasın
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	exe := strings.ToLower(strings.TrimSpace(body.Exe))
	title := capture.CleanTitle(body.Title)
	if exe == "" && len([]rune(title)) < 2 {
		http.Error(w, "En az 2 harf yaz.", 400)
		return
	}
	if len(exe) > 260 || strings.ContainsAny(exe, `/\`) || len([]rune(title)) > 200 {
		http.Error(w, "geçersiz program", 400)
		return
	}
	name := strings.TrimSpace(body.Name)
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80]) + "…"
	}
	if name == "" {
		name = title
	}
	if name == "" {
		name = exe
	}
	rule := HiddenApp{Exe: exe, Title: title, Name: name, Show: body.Show}
	a.mu.Lock()
	i := slices.IndexFunc(a.set.HiddenApps, func(h HiddenApp) bool { return h.key() == rule.key() })
	switch {
	case body.On && i >= 0:
		if strings.TrimSpace(body.Name) == "" {
			rule.Name = a.set.HiddenApps[i].Name // yalnızca görünürlük değişti: ad kalsın
		}
		a.set.HiddenApps[i] = rule // sırası değişmesin
	case body.On:
		if len(a.set.HiddenApps) >= 50 {
			a.mu.Unlock()
			http.Error(w, "En çok 50 program gizlenebilir.", 400)
			return
		}
		a.set.HiddenApps = append(a.set.HiddenApps, rule)
	case i >= 0:
		a.set.HiddenApps = slices.Delete(a.set.HiddenApps, i, i+1)
	}
	a.saveSettingsLocked()
	a.applyHiddenLocked()
	a.broadcastLocked()
	a.mu.Unlock()
	writeOK(w)
}
