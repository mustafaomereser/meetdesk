// Package i18n: uygulamanın kendi gösterdiği metinlerin (tepsi/menü çubuğu menüsü, bildirimler,
// uyarı pencereleri) dili. Sözlük arayüzle ortaktır: web/i18n-en.js (Türkçe -> İngilizce).
// Arayüze giden hata mesajları Türkçe kalır; onları tarayıcı tarafı çevirir (web/i18n.js).
package i18n

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"strings"
	"sync"

	"remotedesk/web"
)

var (
	mu   sync.RWMutex
	lang = ""
	once sync.Once
	en   map[string]string
)

func load() {
	once.Do(func() {
		b, err := web.FS.ReadFile("i18n-en.js")
		if err != nil {
			return
		}
		i, j := bytes.Index(b, []byte("= {")), bytes.LastIndexByte(b, '}')
		if i < 0 || j < i {
			return
		}
		i += 2
		if err := json.Unmarshal(b[i:j+1], &en); err != nil {
			log.Printf("i18n: sözlük okunamadı: %v", err)
		}
	})
}

// Set: ayardaki dil ("" otomatik, "tr", "en").
func Set(setting string) {
	l := setting
	if l != "tr" && l != "en" {
		l = System()
	}
	mu.Lock()
	lang = l
	mu.Unlock()
}

// Lang: geçerli dil ("tr" ya da "en").
func Lang() string {
	mu.RLock()
	l := lang
	mu.RUnlock()
	if l == "" {
		Set("")
		return Lang()
	}
	return l
}

// T: Türkçe metnin geçerli dildeki karşılığı (sözlükte yoksa kendisi).
func T(s string) string {
	if Lang() != "en" {
		return s
	}
	load()
	if v, ok := en[s]; ok {
		return v
	}
	return s
}

// fromLocale: "tr_TR.UTF-8", "tr-TR", "tr" -> "tr"; diğerleri "en".
func fromLocale(s string) string {
	s = strings.ToLower(strings.TrimSpace(strings.Trim(s, `"`)))
	if s == "tr" || strings.HasPrefix(s, "tr_") || strings.HasPrefix(s, "tr-") || strings.HasPrefix(s, "tr.") {
		return "tr"
	}
	return "en"
}

func envLocale() string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}
