package app

import (
	"net/http"
	"os"
	"os/exec"
	"time"

	"remotedesk/internal/input"
)

// PadInfo, Ayarlar'daki "Oyun modu" kartında gösterilir: sürücü kurulu mu ve gömülü
// ViGEmClient.dll'in nereye çıkarılacağı (kullanıcı exe'nin içinde ne olduğunu bilsin).
type PadInfo struct {
	Supported bool   `json:"supported"` // bu sistemde sanal kol var mı (Windows)
	Driver    bool   `json:"driver"`    // ViGEmBus kurulu
	DLLPath   string `json:"dllPath"`   // çıkarılacağı yer (yalnızca kol ilk kullanılınca)
	DLLSha    string `json:"dllSha"`    // SHA-256
}

func padInfo() PadInfo {
	path, sha := input.PadDLLInfo()
	return PadInfo{Supported: input.PadSupported, Driver: input.PadDriverInstalled(), DLLPath: path, DLLSha: sha}
}

// padWatch, sürücü sonradan kurulur/kaldırılırsa Ayarlar'daki uyarıyı günceller.
// (Yalnızca kayıt defteri okunur; DLL yüklenmez.)
func (a *App) padWatch() {
	if !input.PadSupported {
		a.update(func(s *State) { s.Pad = padInfo() })
		return
	}
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		info := padInfo()
		a.mu.Lock()
		changed := a.st.Pad != info
		a.mu.Unlock()
		if changed {
			a.update(func(s *State) { s.Pad = info })
		}
		select {
		case <-a.quit:
			return
		case <-t.C:
		}
	}
}

// ViGEmBus sürücüsünün resmi indirme sayfası (sabit adres: arayüzden URL alınmaz).
const padDriverURL = "https://github.com/nefarius/ViGEmBus/releases/latest"

func (a *App) handlePadDriver(w http.ResponseWriter, r *http.Request) {
	openDefaultBrowser(padDriverURL)
	writeOK(w)
}

// handlePadFolder, çıkarılmış DLL'i Gezgin'de gösterir (çıkarılmadıysa klasörü açmaz).
func (a *App) handlePadFolder(w http.ResponseWriter, r *http.Request) {
	path, _ := input.PadDLLInfo()
	if path == "" {
		http.Error(w, "desteklenmiyor", 404)
		return
	}
	if _, err := os.Stat(path); err != nil {
		http.Error(w, "DLL henüz çıkarılmadı: oyun kolu ilk kullanıldığında çıkarılır.", 404)
		return
	}
	exec.Command("explorer", "/select,", path).Start()
	writeOK(w)
}

// PadUser, sanal oyun kolu takılı bağlı kişi.
type PadUser struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func (a *App) onPad(sid int, name string, on bool) {
	a.update(func(s *State) {
		out := s.Pads[:0:0]
		for _, p := range s.Pads {
			if p.ID != sid {
				out = append(out, p)
			}
		}
		if on {
			out = append(out, PadUser{ID: sid, Name: name})
		}
		s.Pads = out
	})
}
