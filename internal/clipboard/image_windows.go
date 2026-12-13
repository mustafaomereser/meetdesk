//go:build windows

package clipboard

import (
	"errors"
	"image"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const cfDIB = 8

var procGlobalSize = kernel32.NewProc("GlobalSize")

// pngFormat, tarayıcıların ve resim programlarının kullandığı kayıtlı "PNG" biçimidir.
var pngFormat = sync.OnceValue(func() uintptr {
	name, _ := windows.UTF16PtrFromString("PNG")
	f, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(name)))
	return f
})

func has(format uintptr) bool {
	if format == 0 {
		return false
	}
	r, _, _ := procIsClipboardFormatAvailble.Call(format)
	return r != 0
}

// getBytes, açık panodaki verinin kopyasını döner.
func getBytes(format uintptr, limit int) []byte {
	h, _, _ := procGetClipboardData.Call(format)
	if h == 0 {
		return nil
	}
	size, _, _ := procGlobalSize.Call(h)
	if size == 0 || size > uintptr(limit) {
		return nil
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		return nil
	}
	defer procGlobalUnlock.Call(h)
	return append([]byte(nil), unsafe.Slice((*byte)(toPtr(p)), int(size))...)
}

func readImage() ([]byte, error) {
	if has(cfUnicodeText) || has(cfHDrop) || (!has(pngFormat()) && !has(cfDIB)) {
		return nil, nil
	}
	raw, dib, err := grabImage()
	if err != nil || raw != nil {
		return raw, err
	}
	img, err := decodeDIB(dib)
	if err != nil {
		return nil, nil // tanınmayan biçim: resim yok say
	}
	return encodePNG(img)
}

// grabImage: pano yalnızca kopyalama süresince açık tutulur (dönüştürme sonra yapılır).
func grabImage() (raw, dib []byte, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !open() {
		return nil, nil, errBusy
	}
	defer procCloseClipboard.Call()
	if f := pngFormat(); has(f) {
		if raw = getBytes(f, MaxImage); len(raw) > 8 && string(raw[1:4]) == "PNG" {
			return raw, nil, nil
		}
	}
	return nil, getBytes(cfDIB, maxPixels*4+4096), nil
}

func globalCopy(b []byte) uintptr {
	h, _, _ := procGlobalAlloc.Call(gmemMoveable, uintptr(len(b)))
	if h == 0 {
		return 0
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		procGlobalFree.Call(h)
		return 0
	}
	copy(unsafe.Slice((*byte)(toPtr(p)), len(b)), b)
	procGlobalUnlock.Call(h)
	return h
}

func writeImage(data []byte, img image.Image) error {
	hp, hd := globalCopy(data), globalCopy(encodeDIB(img))
	free := func(h uintptr) {
		if h != 0 {
			procGlobalFree.Call(h)
		}
	}
	if hd == 0 {
		free(hp)
		return errors.New("GlobalAlloc başarısız")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !open() {
		free(hp)
		free(hd)
		return errBusy
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	if f := pngFormat(); hp != 0 && f != 0 {
		if r, _, _ := procSetClipboardData.Call(f, hp); r == 0 {
			free(hp)
		}
	}
	if r, _, _ := procSetClipboardData.Call(cfDIB, hd); r == 0 {
		free(hd)
		return errors.New("SetClipboardData başarısız")
	}
	return nil
}
