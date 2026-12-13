package i18n

import "golang.org/x/sys/windows"

var procUILang = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage")

// System: Windows'un arayüz dili (Türkçe değilse İngilizce).
func System() string {
	if r, _, _ := procUILang.Call(); r&0x3FF == 0x1F { // LANG_TURKISH
		return "tr"
	}
	return "en"
}
