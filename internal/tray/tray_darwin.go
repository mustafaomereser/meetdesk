// Package tray: macOS'ta menü çubuğu simgesi (internal/desktop/status_darwin.go).
package tray

import (
	"os/exec"
	"strings"

	"remotedesk/internal/desktop"
)

type Item struct {
	Label    string
	Checked  bool
	Disabled bool
	Bold     bool
	OnClick  func()
}

type Options struct {
	Icon    []byte
	Tooltip string
	OnClick func() // macOS'ta simgeye tıklamak menüyü açar (sistemin alışılmış davranışı)
	Menu    func() []Item
}

func Start(o Options) bool {
	return desktop.StatusItem(o.Icon, o.Tooltip, func() []desktop.MenuItem {
		if o.Menu == nil {
			return nil
		}
		src := o.Menu()
		out := make([]desktop.MenuItem, len(src))
		for i, it := range src {
			out[i] = desktop.MenuItem{Label: it.Label, Checked: it.Checked, Disabled: it.Disabled, Bold: it.Bold, OnClick: it.OnClick}
		}
		return out
	})
}

func SetTooltip(s string) { desktop.SetStatusTooltip(s) }

// Notify: sistem bildirimi (Bildirim Merkezi). osascript, imzalı uygulamada izin istemeden çalışır.
func Notify(title, text string) {
	esc := func(s string) string { return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) }
	go exec.Command("osascript", "-e", `display notification "`+esc(text)+`" with title "`+esc(title)+`"`).Run()
}

func Stop()            { desktop.RemoveStatusItem() }
func SetBadge(on bool) { desktop.SetStatusBadge(on) }
