//go:build darwin

package sysutil

import (
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// Uygulamanın kendi penceresini korumak (OwnWindowAt / OwnForeground) ve uzaktaki telefonda
// klavyeyi açmak için odakta yazı alanı olup olmadığı (TextFocus).
//
// Pencereler CGWindowListCopyWindowInfo ile önden arkaya okunur: konum ve sahip süreç için
// Ekran Kaydı izni gerekmez (yalnızca pencere adları için gerekir). Odak Erişilebilirlik
// (AX) API'siyle okunur; uzaktan kontrol için zaten istenen izin yeterlidir.

type cgPointS struct{ X, Y float64 }
type cgSizeS struct{ W, H float64 }
type cgRectS struct {
	Origin cgPointS
	Size   cgSizeS
}

var (
	owOnce sync.Once
	owOK   bool
	axOK   bool

	cgWindowListCopyWindowInfo func(opt, rel uint32) uintptr
	cgRectMakeWithDict         func(dict uintptr, r *cgRectS) bool
	cfArrayGetCount            func(a uintptr) int
	cfArrayGetValueAtIndex     func(a uintptr, i int) uintptr
	cfDictionaryGetValue       func(d, k uintptr) uintptr
	cfNumberGetValue           func(n uintptr, typ int, out unsafe.Pointer) bool
	cfStringCreateWithCString  func(alloc uintptr, s *byte, enc uint32) uintptr
	cfStringGetCString         func(s uintptr, buf *byte, n int, enc uint32) bool
	cfRel                      func(ref uintptr)
	axCreateSystemWide         func() uintptr
	axCopyAttr                 func(el, attr uintptr, out *uintptr) int32

	kOwnerPID, kBounds, kLayer, kAlpha uintptr
	axFocused, axRole                  uintptr
)

const (
	cfUTF8        = 0x08000100
	cfNumSInt64   = 4
	cfNumFloat64  = 6
	listOnScreen  = 1
	listNoDesktop = 16
	overlayLevel  = 1000 // kendi tıklama geçiren katmanlarımız (etiket, çizim) bu seviyede ya da üstünde
)

// deref, dışa açık bir C değişkeninin (ör. kCGWindowOwnerPID) değerini okur.
func deref(p uintptr) uintptr { return **(**uintptr)(unsafe.Pointer(&p)) }

func loadOwn() bool {
	owOnce.Do(func() {
		open := func(path string) uintptr {
			h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_GLOBAL)
			if err != nil {
				log.Printf("sysutil: %s yüklenemedi: %v", path, err)
				return 0
			}
			return h
		}
		cg := open("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics")
		cf := open("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
		as := open("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices")
		if cg == 0 || cf == 0 {
			return
		}
		ok := true
		reg := func(lib uintptr, fn any, name string) {
			p, err := purego.Dlsym(lib, name)
			if err != nil {
				log.Printf("sysutil: %s yok", name)
				ok = false
				return
			}
			purego.RegisterFunc(fn, p)
		}
		sym := func(lib uintptr, name string) uintptr {
			p, err := purego.Dlsym(lib, name)
			if err != nil {
				ok = false
				return 0
			}
			return deref(p)
		}
		reg(cg, &cgWindowListCopyWindowInfo, "CGWindowListCopyWindowInfo")
		reg(cg, &cgRectMakeWithDict, "CGRectMakeWithDictionaryRepresentation")
		reg(cf, &cfArrayGetCount, "CFArrayGetCount")
		reg(cf, &cfArrayGetValueAtIndex, "CFArrayGetValueAtIndex")
		reg(cf, &cfDictionaryGetValue, "CFDictionaryGetValue")
		reg(cf, &cfNumberGetValue, "CFNumberGetValue")
		reg(cf, &cfStringCreateWithCString, "CFStringCreateWithCString")
		reg(cf, &cfStringGetCString, "CFStringGetCString")
		reg(cf, &cfRel, "CFRelease")
		kOwnerPID = sym(cg, "kCGWindowOwnerPID")
		kBounds = sym(cg, "kCGWindowBounds")
		kLayer = sym(cg, "kCGWindowLayer")
		kAlpha = sym(cg, "kCGWindowAlpha")
		owOK = ok
		if !ok || as == 0 {
			return
		}
		pa, err1 := purego.Dlsym(as, "AXUIElementCreateSystemWide")
		pc, err2 := purego.Dlsym(as, "AXUIElementCopyAttributeValue")
		if err1 == nil && err2 == nil {
			purego.RegisterFunc(&axCreateSystemWide, pa)
			purego.RegisterFunc(&axCopyAttr, pc)
			axFocused, axRole = cfStr("AXFocusedUIElement"), cfStr("AXRole")
			axOK = axFocused != 0 && axRole != 0
		}
	})
	return owOK
}

// cfStr, kalıcı bir CFString üretir (bırakılmaz; yalnızca sabit adlar için).
func cfStr(s string) uintptr {
	b := append([]byte(s), 0)
	return cfStringCreateWithCString(0, &b[0], cfUTF8)
}

func goStr(s uintptr) string {
	if s == 0 {
		return ""
	}
	buf := make([]byte, 256)
	if !cfStringGetCString(s, &buf[0], len(buf), cfUTF8) {
		return ""
	}
	for i, c := range buf {
		if c == 0 {
			return string(buf[:i])
		}
	}
	return string(buf)
}

func dictInt(d, k uintptr) int64 {
	var v int64
	if n := cfDictionaryGetValue(d, k); n != 0 {
		cfNumberGetValue(n, cfNumSInt64, unsafe.Pointer(&v))
	}
	return v
}

func dictFloat(d, k uintptr, def float64) float64 {
	v := def
	if n := cfDictionaryGetValue(d, k); n != 0 {
		cfNumberGetValue(n, cfNumFloat64, unsafe.Pointer(&v))
	}
	return v
}

// winInfo: ekrandaki bir pencere (önden arkaya sırada).
type winInfo struct {
	pid   int64
	layer int64
	r     cgRectS
}

func windows() []winInfo {
	if !loadOwn() {
		return nil
	}
	arr := cgWindowListCopyWindowInfo(listOnScreen|listNoDesktop, 0)
	if arr == 0 {
		return nil
	}
	defer cfRel(arr)
	n := cfArrayGetCount(arr)
	out := make([]winInfo, 0, n)
	for i := 0; i < n; i++ {
		d := cfArrayGetValueAtIndex(arr, i)
		if d == 0 || dictFloat(d, kAlpha, 1) <= 0 {
			continue
		}
		var w winInfo
		b := cfDictionaryGetValue(d, kBounds)
		if b == 0 || !cgRectMakeWithDict(b, &w.r) {
			continue
		}
		w.pid, w.layer = dictInt(d, kOwnerPID), dictInt(d, kLayer)
		out = append(out, w)
	}
	return out
}

// ownerAt, (x, y) noktasında en öndeki pencerenin sahibini verir (ekran koordinatı, ana
// ekranın sol üstü 0,0; nokta birimi).
func ownerAt(x, y float64) (pid int64, ok bool) {
	for _, w := range windows() {
		// Ekran koruyucu seviyesi ve üstü: tıklama geçiren katmanlar (bizim çizim/etiket
		// pencerelerimiz, sistemin tam ekran şeffaf katmanları); tıklamayı alan pencere değil.
		if w.layer >= overlayLevel {
			continue
		}
		// Normalin üstündeki büyük pencereler de saydam katmandır: Dock'un penceresi (seviye 20)
		// bütün ekranı kaplar ama yalnızca Dock'un kendisi tıklama alır.
		if w.layer > 0 && w.r.Size.W >= 640 && w.r.Size.H >= 480 {
			continue
		}
		if x >= w.r.Origin.X && y >= w.r.Origin.Y && x < w.r.Origin.X+w.r.Size.W && y < w.r.Origin.Y+w.r.Size.H {
			return w.pid, true
		}
	}
	return 0, false
}

// OwnWindowAt: (x, y) noktasında Meetdesk'in kendi penceresi mi var?
func OwnWindowAt(x, y int) bool {
	pid, ok := ownerAt(float64(x), float64(y))
	return ok && pid == int64(os.Getpid())
}

// OwnForeground: öndeki (klavye odağındaki) uygulama Meetdesk mi?
func OwnForeground() bool {
	return frontPID() == int64(os.Getpid())
}

func frontPID() int64 {
	// AppKit yüklüyse (uygulama) NSWorkspace kesin cevabı verir.
	if ws := objc.GetClass("NSWorkspace"); ws != 0 {
		shared := objc.ID(ws).Send(objc.RegisterName("sharedWorkspace"))
		if app := shared.Send(objc.RegisterName("frontmostApplication")); app != 0 {
			return int64(objc.Send[int32](app, objc.RegisterName("processIdentifier")))
		}
	}
	// Yoksa: en öndeki normal (katman 0) pencerenin sahibi.
	for _, w := range windows() {
		if w.layer == 0 {
			return w.pid
		}
	}
	return 0
}

var textRoles = map[string]bool{"AXTextField": true, "AXTextArea": true, "AXComboBox": true, "AXSearchField": true}

// TextFocus: klavye odağında yazı alanı var mı (uzaktaki telefon klavyesini kendiliğinden açsın).
func TextFocus() bool {
	if !loadOwn() || !axOK {
		return false
	}
	sys := axCreateSystemWide()
	if sys == 0 {
		return false
	}
	defer cfRel(sys)
	var el uintptr
	if axCopyAttr(sys, axFocused, &el) != 0 || el == 0 {
		return false
	}
	defer cfRel(el)
	var role uintptr
	if axCopyAttr(el, axRole, &role) != 0 || role == 0 {
		return false
	}
	defer cfRel(role)
	return textRoles[goStr(role)]
}

// DebugWindows: teşhis için ekrandaki pencereler (önden arkaya), testlerde kullanılır.
func DebugWindows() string {
	var b strings.Builder
	for i, w := range windows() {
		if i >= 12 {
			break
		}
		fmt.Fprintf(&b, "\n  pid=%d katman=%d x=%.0f y=%.0f w=%.0f h=%.0f", w.pid, w.layer, w.r.Origin.X, w.r.Origin.Y, w.r.Size.W, w.r.Size.H)
	}
	return b.String()
}
