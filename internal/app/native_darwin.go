//go:build darwin

package app

import (
	"sync"

	"remotedesk/internal/i18n"

	"remotedesk/internal/desktop"
)

// openNativeWindow, arayüzü uygulamanın kendi penceresinde (WKWebView) açar.
func openNativeWindow(url, dataDir string, onClose func(), minimized bool) bool {
	return desktop.OpenAppWindow(url, AppName, onClose)
}

func focusNativeMain() bool { return desktop.FocusMainWindow() }

// Sağ alttaki oturum paneli (menü çubuğu simgesinden açılır).
var (
	panelMu  sync.Mutex
	panelWin uintptr
)

func openPanel(url, dataDir string) {
	panelMu.Lock()
	if panelWin != 0 {
		panelMu.Unlock()
		return
	}
	panelMu.Unlock()
	var me uintptr
	w, ok := desktop.OpenPanelWindow(url, AppName+" · "+i18n.T("Oturum"), 360, 560, func() {
		panelMu.Lock()
		if panelWin == me {
			panelWin = 0
		}
		panelMu.Unlock()
	})
	if !ok {
		return
	}
	panelMu.Lock()
	me, panelWin = w, w
	panelMu.Unlock()
}

func focusPanel() bool {
	panelMu.Lock()
	w := panelWin
	panelMu.Unlock()
	if w == 0 {
		return false
	}
	desktop.FocusWebWindow(w)
	return true
}

func closePanel() {
	panelMu.Lock()
	w := panelWin
	panelMu.Unlock()
	if w != 0 {
		desktop.CloseWebWindow(w)
	}
}

func panelOpen() bool {
	panelMu.Lock()
	defer panelMu.Unlock()
	return panelWin != 0
}

func viewerDataDir(dataDir string) string { return "" }

// bgNote: pencere kapanınca arka planda çalıştığını söyleyen bildirim.
const bgNote = "Bağlantı almaya devam ediyor. Açmak ya da çıkmak için menü çubuğundaki simgeyi kullan."

// setQuitHook: Cmd+Q uygulamayı tamamen kapatsın (pencereyi kapatmak yalnızca arka plana alır).
func setQuitHook(f func()) { desktop.QuitApp = f }
