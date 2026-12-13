//go:build darwin

package capture

// Program gizleme şimdilik yalnızca Windows'ta.
const HideSupported = false

type RunningApp struct {
	Exe   string `json:"exe"`
	Title string `json:"title"`
	ID    uint64 `json:"id"`
}

// Pencere paylaşma şimdilik yalnızca Windows'ta.
const ShareSupported = false

func SetShareWindow(uintptr)          {}
func ShareWindow() uintptr            { return 0 }
func ShareAlive() bool                { return false }
func ShareDisplayIndex([]Display) int { return -1 }
func ShareWindowTitle() string        { return "" }

type HideRule struct {
	Exe   string
	Title string
}

func SetHideOwn(bool)                 {}
func SetHidden([]HideRule)            {}
func SetBlocked([]HideRule)           {}
func BlockedAt(x, y int, _ bool) bool { return false }
func Hiding() bool                    { return false }
func BlockedForeground(bool) bool     { return false }
func CleanTitle(t string) string      { return t }
func Apps() []RunningApp              { return nil }
