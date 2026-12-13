//go:build windows

package capture

import (
	"fmt"
	"log"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DXGI Desktop Duplication: masaüstü görüntüsünü GPU'dan, yalnızca değiştiğinde verir.
// GDI BitBlt 1080p'de ~20 ms sürer (≈48 fps tavanı); bu yol 1-3 ms sürer.
// Kullanılamazsa (eski sürücü, güvenli masaüstü, döndürülmüş ekran) GDI'a düşülür.

var (
	dxgiDLL  = windows.NewLazySystemDLL("dxgi.dll")
	d3d11DLL = windows.NewLazySystemDLL("d3d11.dll")

	procCreateDXGIFactory1 = dxgiDLL.NewProc("CreateDXGIFactory1")
	procD3D11CreateDevice  = d3d11DLL.NewProc("D3D11CreateDevice")

	iidFactory1  = windows.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	iidOutput1   = windows.GUID{Data1: 0x00cddea8, Data2: 0x939b, Data3: 0x4b83, Data4: [8]byte{0xa3, 0x40, 0xa6, 0x85, 0x22, 0x66, 0x66, 0xcc}}
	iidTexture2D = windows.GUID{Data1: 0x6f15aaf2, Data2: 0xd208, Data3: 0x4e89, Data4: [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}}
)

const (
	dxgiErrWaitTimeout  = 0x887A0027
	dxgiErrStillDrawing = 0x887A000A
	dxgiFormatBGRA      = 87
)

// comCall, COM nesnesinin vtable'ındaki idx. metodu çağırır (ilk argüman nesnenin kendisi).
func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	p := *(***[128]uintptr)(unsafe.Pointer(&obj)) // nesne -> vtable işaretçisi -> metot tablosu
	fn := (**p)[idx]
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func comRelease(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2)
	}
}

func failed(hr uintptr) bool { return int32(hr) < 0 }

type dxgiOutputDesc struct {
	DeviceName [32]uint16
	Coords     rectW
	Attached   int32
	Rotation   uint32
	Monitor    uintptr
}

type dxgiFrameInfo struct {
	LastPresentTime     int64
	LastMouseUpdateTime int64
	AccumulatedFrames   uint32
	RectsCoalesced      int32
	ProtectedMasked     int32
	PointerX, PointerY  int32
	PointerVisible      int32
	TotalMetadataSize   uint32
	PointerShapeSize    uint32
}

type d3dTexture2DDesc struct {
	Width, Height, MipLevels, ArraySize uint32
	Format                              uint32
	SampleCount, SampleQuality          uint32
	Usage, BindFlags, CPUAccess, Misc   uint32
}

type d3dMapped struct {
	Data       unsafe.Pointer
	RowPitch   uint32
	DepthPitch uint32
}

type dxgiDup struct {
	display Display
	device  uintptr
	ctx     uintptr
	dup     uintptr
	staging [copySlots]uintptr
	masks   [copySlots]hideSet // kopyalanan kare alınırken karartılacak alanlar
	pipe    *copyPipe
	m       d3dMapped
	have    bool // DIB'de geçerli bir kare var
}

func (x *dxgiDup) close() {
	for _, s := range x.staging {
		comRelease(s)
	}
	comRelease(x.dup)
	comRelease(x.ctx)
	comRelease(x.device)
	*x = dxgiDup{}
}

// openDup, d monitörünün çıkışını bulup kopyalamayı başlatır.
func openDup(d Display) *dxgiDup {
	if procCreateDXGIFactory1.Find() != nil || procD3D11CreateDevice.Find() != nil {
		return nil
	}
	var factory uintptr
	if hr, _, _ := procCreateDXGIFactory1.Call(uintptr(unsafe.Pointer(&iidFactory1)), uintptr(unsafe.Pointer(&factory))); failed(hr) || factory == 0 {
		return nil
	}
	defer comRelease(factory)

	for ai := uintptr(0); ; ai++ {
		var adapter uintptr
		if failed(comCall(factory, 7, ai, uintptr(unsafe.Pointer(&adapter)))) || adapter == 0 { // EnumAdapters
			return nil
		}
		for oi := uintptr(0); ; oi++ {
			var output uintptr
			if failed(comCall(adapter, 7, oi, uintptr(unsafe.Pointer(&output)))) || output == 0 { // EnumOutputs
				break
			}
			var desc dxgiOutputDesc
			comCall(output, 7, uintptr(unsafe.Pointer(&desc))) // GetDesc
			match := int(desc.Coords.Left) == d.X && int(desc.Coords.Top) == d.Y &&
				int(desc.Coords.Right-desc.Coords.Left) == d.W && int(desc.Coords.Bottom-desc.Coords.Top) == d.H
			if !match || desc.Rotation > 1 { // döndürülmüş ekran: GDI
				comRelease(output)
				continue
			}
			x := startDup(adapter, output)
			comRelease(output)
			comRelease(adapter)
			if x != nil {
				x.display = d
			}
			return x
		}
		comRelease(adapter)
	}
}

func startDup(adapter, output uintptr) *dxgiDup {
	x := &dxgiDup{}
	// D3D_DRIVER_TYPE_UNKNOWN (0): adaptör açıkça verildi; SDK sürümü 7
	hr, _, _ := procD3D11CreateDevice.Call(adapter, 0, 0, 0, 0, 0, 7,
		uintptr(unsafe.Pointer(&x.device)), 0, uintptr(unsafe.Pointer(&x.ctx)))
	if failed(hr) || x.device == 0 || x.ctx == 0 {
		x.close()
		return nil
	}
	var out1 uintptr
	if failed(comCall(output, 0, uintptr(unsafe.Pointer(&iidOutput1)), uintptr(unsafe.Pointer(&out1)))) || out1 == 0 {
		x.close()
		return nil
	}
	defer comRelease(out1)
	if hr := comCall(out1, 22, x.device, uintptr(unsafe.Pointer(&x.dup))); failed(hr) || x.dup == 0 { // DuplicateOutput
		log.Printf("capture: DXGI DuplicateOutput başarısız (0x%08X), GDI kullanılıyor", uint32(hr))
		x.close()
		return nil
	}
	return x
}

// copySlots: aynı anda yolda olabilecek kopya sayısı.
const copySlots = 3

// begin, yeni ekran görüntüsünü alıp slot'a kopyalamayı başlatır; bitmesini beklemez.
func (x *dxgiDup) begin(slot int, wait time.Duration) dxgiResult {
	var info dxgiFrameInfo
	var res uintptr
	t0 := time.Now()
	hr := comCall(x.dup, 8, uintptr(wait.Milliseconds()), uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&res))) // AcquireNextFrame
	statWait.Add(int64(time.Since(t0)))
	if uint32(hr) == dxgiErrWaitTimeout {
		if wait > 0 {
			statSame.Add(1)
		}
		if x.have || len(x.pipe.pending) > 0 {
			return dxgiSame
		}
		return dxgiFail
	}
	if failed(hr) || res == 0 {
		return dxgiFail // erişim kaybı (çözünürlük, UAC, tam ekran geçişi): çağıran yeniden açar
	}
	defer comCall(x.dup, 14) // ReleaseFrame
	defer comRelease(res)

	var tex uintptr
	if failed(comCall(res, 0, uintptr(unsafe.Pointer(&iidTexture2D)), uintptr(unsafe.Pointer(&tex)))) || tex == 0 {
		return dxgiFail
	}
	defer comRelease(tex)

	if x.staging[slot] == 0 {
		desc := d3dTexture2DDesc{
			Width: uint32(x.display.W), Height: uint32(x.display.H), MipLevels: 1, ArraySize: 1,
			Format: dxgiFormatBGRA, SampleCount: 1,
			Usage: 3 /* STAGING */, CPUAccess: 0x20000, /* READ */
		}
		if failed(comCall(x.device, 5, uintptr(unsafe.Pointer(&desc)), 0, uintptr(unsafe.Pointer(&x.staging[slot])))) || x.staging[slot] == 0 { // CreateTexture2D
			return dxgiFail
		}
	}
	comCall(x.ctx, 47, x.staging[slot], tex) // CopyResource
	comCall(x.ctx, 111)                      // Flush: kopya hemen karta gitsin
	// Gizlenen pencerelerin bu karedeki yeri: kare birkaç on ms sonra teslim edilir, pencere o
	// arada taşınabilir ya da kapanabilir.
	x.masks[slot] = hiddenRects(x.display)
	statScreen.Add(int64(info.AccumulatedFrames))
	return dxgiNew
}

// mapped, slot'taki kopya bittiyse belleğe açar (x.m). Bitmediyse beklemeden false döner.
func (x *dxgiDup) mapped(slot int, block bool) (bool, error) {
	flags := uintptr(0x100000) // D3D11_MAP_FLAG_DO_NOT_WAIT
	if block {
		flags = 0
	}
	x.m = d3dMapped{}
	hr := comCall(x.ctx, 14, x.staging[slot], 0, 1 /* MAP_READ */, flags, uintptr(unsafe.Pointer(&x.m))) // Map
	if uint32(hr) == dxgiErrStillDrawing {
		return false, nil
	}
	if failed(hr) || x.m.Data == nil {
		return false, fmt.Errorf("Map: 0x%08X", uint32(hr))
	}
	return true, nil
}

// grab, yeni kareyi dst'ye (w×h BGRA, stride w*4) kopyalar; mask, kare alındığı andaki
// karartılacak alanlardır. Ekran değişmediyse dxgiSame döner.
func (x *dxgiDup) grab(dst []byte, w, h int, wait time.Duration) (mask hideSet, res dxgiResult) {
	if x.pipe == nil {
		x.pipe = &copyPipe{slots: copySlots, every: copyEvery, start: x.begin, ready: x.mapped}
	}
	c, res := x.pipe.next(wait)
	if res != dxgiNew {
		return mask, res
	}
	defer comCall(x.ctx, 15, x.staging[c.slot], 0) // Unmap
	row := w * 4
	pitch := int(x.m.RowPitch)
	if pitch < row {
		return mask, dxgiFail
	}
	src := unsafe.Slice((*byte)(x.m.Data), pitch*(h-1)+row)
	if pitch == row {
		copy(dst, src)
	} else {
		for y := 0; y < h; y++ {
			copy(dst[y*row:(y+1)*row], src[y*pitch:])
		}
	}
	x.have = true
	statNew.Add(1)
	statCopy.Add(int64(time.Since(c.at)))
	return x.masks[c.slot], dxgiNew
}
