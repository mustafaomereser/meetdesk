//go:build windows

package sysutil

import (
	"log"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	k32                    = windows.NewLazySystemDLL("kernel32.dll")
	procPowerCreateRequest = k32.NewProc("PowerCreateRequest")
	procPowerSetRequest    = k32.NewProc("PowerSetRequest")
	procPowerClearRequest  = k32.NewProc("PowerClearRequest")
)

var awake struct {
	sync.Mutex
	h  uintptr
	on bool
}

// KeepAwake, biri bağlıyken bilgisayarın kendiliğinden uyumasını ve ekranının kapanmasını
// engeller. Nedeni "powercfg /requests" çıktısında görünür; süreç bitince istek düşer.
func KeepAwake(on bool) {
	awake.Lock()
	defer awake.Unlock()
	if on == awake.on {
		return
	}
	if awake.h == 0 {
		reason, _ := windows.UTF16PtrFromString("Meetdesk: uzaktan bağlı kullanıcı var")
		// REASON_CONTEXT: sürüm, bayrak (basit metin), metin işaretçisi.
		ctx := struct {
			version, flags uint32
			reason         *uint16
			_              [2]uintptr
		}{0, 1, reason, [2]uintptr{}}
		h, _, err := procPowerCreateRequest.Call(uintptr(unsafe.Pointer(&ctx)))
		if h == 0 || h == ^uintptr(0) {
			log.Printf("uyku engeli açılamadı: %v", err)
			return
		}
		awake.h = h
	}
	const displayRequired, systemRequired = 0, 1
	p := procPowerClearRequest
	if on {
		p = procPowerSetRequest
	}
	for _, kind := range []uintptr{displayRequired, systemRequired} {
		if r, _, err := p.Call(awake.h, kind); r == 0 {
			log.Printf("uyku engeli ayarlanamadı: %v", err)
		}
	}
	awake.on = on
	log.Printf("uyku engeli: %v", on)
}
