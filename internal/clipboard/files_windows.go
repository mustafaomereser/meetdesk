//go:build windows

package clipboard

import (
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Dosya kopyala/yapıştır: Gezgin'de kopyalanan dosyalar panoda CF_HDROP biçiminde durur.

var (
	shell32                       = windows.NewLazySystemDLL("shell32.dll")
	procDragQueryFileW            = shell32.NewProc("DragQueryFileW")
	procRegisterClipboardFormatW  = user32.NewProc("RegisterClipboardFormatW")
	procIsClipboardFormatAvailble = user32.NewProc("IsClipboardFormatAvailable")
)

const (
	cfHDrop      = 15
	gmemZeroInit = 0x0040
)

// HasFiles, panoda kopyalanmış dosya var mı (panoyu açmadan).
func HasFiles() bool {
	r, _, _ := procIsClipboardFormatAvailble.Call(cfHDrop)
	return r != 0
}

// ReadFiles, panodaki kopyalanmış dosyaların (ve klasörlerin) yollarını döner; yoksa nil.
func ReadFiles() ([]string, error) {
	if !HasFiles() {
		return nil, nil
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !open() {
		return nil, errBusy
	}
	defer procCloseClipboard.Call()
	h, _, _ := procGetClipboardData.Call(cfHDrop)
	if h == 0 {
		return nil, nil
	}
	n, _, _ := procDragQueryFileW.Call(h, 0xFFFFFFFF, 0, 0)
	var out []string
	for i := uintptr(0); i < n && i < 1000; i++ {
		l, _, _ := procDragQueryFileW.Call(h, i, 0, 0)
		if l == 0 {
			continue
		}
		buf := make([]uint16, l+1)
		procDragQueryFileW.Call(h, i, uintptr(unsafe.Pointer(&buf[0])), l+1)
		out = append(out, windows.UTF16ToString(buf))
	}
	return out, nil
}

// WriteFiles, dosyaları panoya "kopyalanmış dosyalar" olarak koyar: Gezgin'de ya da masaüstünde
// Ctrl+V ile o klasöre kopyalanırlar.
func WriteFiles(paths []string) error {
	if len(paths) == 0 {
		return errors.New("dosya yok")
	}
	// DROPFILES (20 bayt) + UTF-16 yollar (her biri sıfırla biter) + sondaki ek sıfır.
	var list []uint16
	for _, p := range paths {
		u, err := windows.UTF16FromString(p)
		if err != nil {
			return err
		}
		list = append(list, u...)
	}
	list = append(list, 0)
	const hdr = 20
	size := hdr + len(list)*2

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	h, _, _ := procGlobalAlloc.Call(gmemMoveable|gmemZeroInit, uintptr(size))
	if h == 0 {
		return errors.New("GlobalAlloc başarısız")
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		procGlobalFree.Call(h)
		return errors.New("GlobalLock başarısız")
	}
	b := unsafe.Slice((*byte)(toPtr(p)), size)
	*(*uint32)(unsafe.Pointer(&b[0])) = hdr // pFiles: listenin başladığı yer
	*(*uint32)(unsafe.Pointer(&b[16])) = 1  // fWide: UTF-16
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&b[hdr])), len(list)), list)
	procGlobalUnlock.Call(h)

	// "Preferred DropEffect" = kopyala (taşı değil): yapıştırınca kaynak dosyalar yerinde kalır.
	eff, _, _ := procGlobalAlloc.Call(gmemMoveable|gmemZeroInit, 4)
	if eff != 0 {
		if ep, _, _ := procGlobalLock.Call(eff); ep != 0 {
			*(*uint32)(toPtr(ep)) = 1 // DROPEFFECT_COPY
			procGlobalUnlock.Call(eff)
		}
	}

	if !open() {
		procGlobalFree.Call(h)
		if eff != 0 {
			procGlobalFree.Call(eff)
		}
		return errBusy
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	if r, _, _ := procSetClipboardData.Call(cfHDrop, h); r == 0 {
		procGlobalFree.Call(h)
		if eff != 0 {
			procGlobalFree.Call(eff)
		}
		return errors.New("SetClipboardData başarısız")
	}
	if eff != 0 {
		name, _ := windows.UTF16PtrFromString("Preferred DropEffect")
		if f, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(name))); f == 0 {
			procGlobalFree.Call(eff)
		} else if r, _, _ := procSetClipboardData.Call(f, eff); r == 0 {
			procGlobalFree.Call(eff)
		}
	}
	return nil
}
