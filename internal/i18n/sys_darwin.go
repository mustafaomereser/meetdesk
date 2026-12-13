package i18n

import (
	"os/exec"
	"strings"
)

// System: macOS'un tercih edilen ilk dili (Türkçe değilse İngilizce).
func System() string {
	if out, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output(); err == nil {
		for _, f := range strings.FieldsFunc(string(out), func(r rune) bool { return r == '(' || r == ')' || r == ',' || r == '\n' }) {
			if f = strings.TrimSpace(f); f != "" {
				return fromLocale(f)
			}
		}
	}
	return fromLocale(envLocale())
}
