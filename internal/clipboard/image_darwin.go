//go:build darwin

package clipboard

import (
	"errors"
	"image"
	"runtime"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

func sel(s string) objc.SEL { return objc.RegisterName(s) }

func nsString(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), s)
}

// withPool, geçici nesnelerin birikmemesi için çağrıyı kendi havuzunda çalıştırır.
func withPool(f func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(sel("alloc")).Send(sel("init"))
	defer pool.Send(sel("drain"))
	f()
}

func readImage() (out []byte, err error) {
	setup()
	if pb == 0 {
		return nil, nil
	}
	withPool(func() {
		if pb.Send(sel("dataForType:"), nsString("public.utf8-plain-text")) != 0 ||
			pb.Send(sel("dataForType:"), nsString("public.file-url")) != 0 {
			return
		}
		data := pb.Send(sel("dataForType:"), nsString("public.png"))
		if data == 0 {
			// Ekran görüntüleri ve çoğu program TIFF koyar: PNG'ye çevrilir.
			tiff := pb.Send(sel("dataForType:"), nsString("public.tiff"))
			if tiff == 0 {
				return
			}
			rep := objc.ID(objc.GetClass("NSBitmapImageRep")).Send(sel("imageRepWithData:"), tiff)
			if rep == 0 {
				return
			}
			const pngType = 4 // NSBitmapImageFileTypePNG
			props := objc.ID(objc.GetClass("NSDictionary")).Send(sel("dictionary"))
			if data = rep.Send(sel("representationUsingType:properties:"), uint(pngType), props); data == 0 {
				return
			}
		}
		n := objc.Send[uint](data, sel("length"))
		p := objc.Send[unsafe.Pointer](data, sel("bytes"))
		if p != nil && n > 0 && n <= MaxImage {
			out = append([]byte(nil), unsafe.Slice((*byte)(p), n)...)
		}
	})
	return out, nil
}

func writeImage(data []byte, _ image.Image) error {
	setup()
	if pb == 0 {
		return errors.New("pano açılamadı")
	}
	ok := false
	withPool(func() {
		d := objc.ID(objc.GetClass("NSData")).Send(sel("dataWithBytes:length:"), unsafe.Pointer(&data[0]), uint(len(data)))
		pb.Send(sel("clearContents"))
		ok = objc.Send[bool](pb, sel("setData:forType:"), d, nsString("public.png"))
	})
	runtime.KeepAlive(data)
	if !ok {
		return errors.New("resim panoya konamadı")
	}
	return nil
}
