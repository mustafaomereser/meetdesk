//go:build windows

package audio

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Bilgisayarda çalan sesin kopyası: WASAPI "loopback" ile varsayılan çıkış aygıtına giden
// ses yakalanır (yerelde duyulmaya devam eder). cgo yok: COM arayüzleri sanal tablo
// üzerinden syscall ile çağrılır.

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree    = ole32.NewProc("CoTaskMemFree")
)

var (
	clsidMMDeviceEnumerator = windows.GUID{Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C, Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = windows.GUID{Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35, Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioClient         = windows.GUID{Data1: 0x1CB9AD4C, Data2: 0xDBFA, Data3: 0x4C32, Data4: [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	iidIAudioCaptureClient  = windows.GUID{Data1: 0xC8ADBD64, Data2: 0xE71E, Data3: 0x48A0, Data4: [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}
	subtypeIEEEFloat        = windows.GUID{Data1: 0x00000003, Data2: 0x0000, Data3: 0x0010, Data4: [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}}
)

const (
	clsctxAll               = 0x17
	eRender                 = 0
	eConsole                = 0
	audclntStreamLoopback   = 0x00020000
	audclntBufferSilent     = 0x2
	waveFormatIEEEFloat     = 3
	waveFormatTagExtensible = 0xFFFE
	rpcEChangedMode         = 0x80010106
	audclntEDeviceInvalided = 0x88890004
)

// Sanal tablo sıraları (IUnknown: 0 QueryInterface, 1 AddRef, 2 Release).
const (
	enumGetDefaultAudioEndpoint = 4
	devActivate                 = 3
	acInitialize                = 3
	acGetMixFormat              = 8
	acStart                     = 10
	acStop                      = 11
	acGetService                = 14
	ccGetBuffer                 = 3
	ccReleaseBuffer             = 4
	ccGetNextPacketSize         = 5
)

// vcall, COM nesnesinin sanal tablosundaki idx'inci yöntemi çağırır.
func vcall(obj unsafe.Pointer, idx int, args ...uintptr) uint32 {
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, idx*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return uint32(r)
}

func release(obj unsafe.Pointer) {
	if obj != nil {
		vcall(obj, 2)
	}
}

type waveFormatEx struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
	Size           uint16
}

// WAVEFORMATEXTENSIBLE'da SubFormat 24. baytta başlar. WAVEFORMATEX Windows'ta 18 bayttır
// (sıkışık); Go yapısı hizalama yüzünden 20 bayt olduğundan gömülü yapı kullanılmaz.
const subFormatOffset = 24

func hrErr(what string, hr uint32) error {
	if hr == audclntEDeviceInvalided {
		return fmt.Errorf("%s: ses aygıtı değişti", what)
	}
	return fmt.Errorf("%s: 0x%08X", what, hr)
}

// Supported, bu sistemde ses yakalanabilir mi.
const Supported = true

// Capture, varsayılan çıkış aygıtının sesini ctx bitene kadar yakalar. Biçim belli olunca
// onFormat bir kez çağrılır; ardından ham PCM (aralıklı, biçimdeki gibi) onData'ya gelir.
// Hiç ses çalmıyorken Windows paket üretmez: akışın saati kaymasın diye sessizlik eklenir.
func Capture(ctx context.Context, onFormat func(Format) error, onData func([]byte) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if hr, _, _ := procCoInitializeEx.Call(0, 0); hr != 0 && hr != 1 && uint32(hr) != rpcEChangedMode {
		return hrErr("CoInitializeEx", uint32(hr))
	} else if uint32(hr) != rpcEChangedMode {
		defer procCoUninitialize.Call()
	}

	var enum, dev, client, capture unsafe.Pointer
	defer func() { release(capture); release(client); release(dev); release(enum) }()
	if hr, _, _ := procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)), 0, clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)), uintptr(unsafe.Pointer(&enum))); hr != 0 {
		return hrErr("MMDeviceEnumerator", uint32(hr))
	}
	if hr := vcall(enum, enumGetDefaultAudioEndpoint, eRender, eConsole, uintptr(unsafe.Pointer(&dev))); hr != 0 {
		return hrErr("varsayılan ses aygıtı yok", hr)
	}
	if hr := vcall(dev, devActivate, uintptr(unsafe.Pointer(&iidIAudioClient)), clsctxAll, 0, uintptr(unsafe.Pointer(&client))); hr != 0 {
		return hrErr("IAudioClient", hr)
	}
	var pwfx *waveFormatEx
	if hr := vcall(client, acGetMixFormat, uintptr(unsafe.Pointer(&pwfx))); hr != 0 {
		return hrErr("GetMixFormat", hr)
	}
	defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(pwfx)))
	f := Format{Rate: int(pwfx.SamplesPerSec), Channels: int(pwfx.Channels), Bits: int(pwfx.BitsPerSample)}
	switch pwfx.FormatTag {
	case waveFormatIEEEFloat:
		f.Float = true
	case waveFormatTagExtensible:
		if pwfx.Size >= 22 {
			f.Float = *(*windows.GUID)(unsafe.Add(unsafe.Pointer(pwfx), subFormatOffset)) == subtypeIEEEFloat
		}
	}
	block := int(pwfx.BlockAlign)
	if f.Rate <= 0 || f.Channels <= 0 || block <= 0 {
		return errors.New("ses biçimi anlaşılamadı")
	}
	const bufferDur = 200 * time.Millisecond
	if hr := vcall(client, acInitialize, 0, audclntStreamLoopback, uintptr(bufferDur/100), 0, uintptr(unsafe.Pointer(pwfx)), 0); hr != 0 {
		return hrErr("IAudioClient.Initialize", hr)
	}
	if hr := vcall(client, acGetService, uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&capture))); hr != 0 {
		return hrErr("IAudioCaptureClient", hr)
	}
	if err := onFormat(f); err != nil {
		return err
	}
	if hr := vcall(client, acStart); hr != 0 {
		return hrErr("Start", hr)
	}
	defer vcall(client, acStop)

	start := time.Now()
	var delivered int64 // verilen kare (örnek grubu) sayısı
	var lastReal time.Time
	var silence []byte
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		got := false
		for {
			var n uint32
			if hr := vcall(capture, ccGetNextPacketSize, uintptr(unsafe.Pointer(&n))); hr != 0 {
				return hrErr("GetNextPacketSize", hr)
			}
			if n == 0 {
				break
			}
			var data *byte
			var frames, flags uint32
			if hr := vcall(capture, ccGetBuffer, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)), uintptr(unsafe.Pointer(&flags)), 0, 0); hr != 0 {
				return hrErr("GetBuffer", hr)
			}
			size := int(frames) * block
			buf := make([]byte, size)
			if flags&audclntBufferSilent == 0 && data != nil {
				copy(buf, unsafe.Slice(data, size))
			}
			vcall(capture, ccReleaseBuffer, uintptr(frames))
			delivered += int64(frames)
			got = true
			if err := onData(buf); err != nil {
				return err
			}
		}
		// Ses çalarken aygıtın saati esastır: duvar saati ona uyar. Yoksa iki saat arasındaki
		// küçük fark birikir ve sesin ortasına sessizlik eklenir (cızırtı, kopukluk).
		expected := int64(time.Since(start).Seconds() * float64(f.Rate))
		if got {
			lastReal = time.Now()
			if expected > delivered {
				start = lastReal.Add(-time.Duration(delivered) * time.Second / time.Duration(f.Rate))
			}
			continue
		}
		// Ses çalmıyor (Windows paket üretmiyor): saat ilerlesin diye sessizlik (en çok 100 ms'lik
		// parça). Yük altında aygıtın kısa gecikmesi sessizlik sanılmasın diye 100 ms beklenir.
		if time.Since(lastReal) > 100*time.Millisecond && expected-delivered > int64(f.Rate)*30/1000 {
			gap := min(expected-delivered, int64(f.Rate)/10)
			if need := int(gap) * block; len(silence) < need {
				silence = make([]byte, need)
			}
			delivered += gap
			if err := onData(silence[:int(gap)*block]); err != nil {
				return err
			}
		} else if expected-delivered < -int64(f.Rate) {
			// Aygıt saati duvar saatinden öndeyse (uzun süre) karşılaştırmayı tazele.
			start, delivered = time.Now(), 0
		}
	}
}
