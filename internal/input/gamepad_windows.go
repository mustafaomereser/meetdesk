//go:build windows

package input

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Sanal Xbox 360 kolu: ViGEmBus sürücüsü (github.com/nefarius/ViGEmBus, BSD-3) bilgisayara
// gerçek bir kol takılmış gibi görünen sanal kollar ekler; oyunlar bunu XInput ile okur.
// Sürücüyle ViGEmClient.dll (MIT) konuşur. DLL exe'ye gömülüdür ve yalnızca oyun kolu ilk
// kullanıldığında kullanıcının önbellek klasörüne çıkarılıp yüklenir (cgo yok).
// DLL'i yeniden derlemek için: scripts/build-vigem.sh

//go:embed vigem/ViGEmClient.dll
var vigemDLL []byte

// PadSupported, sanal oyun kolu bu sistemde var mı.
const PadSupported = true

var (
	ErrNoPadDriver = errors.New("Oyun kolu için bu bilgisayara ViGEmBus sürücüsü kurulmalı")
	ErrTooManyPads = fmt.Errorf("En fazla %d oyun kolu bağlanabilir", MaxPads)
)

const (
	vigemOK          = 0x20000000
	vigemBusNotFound = 0xE0000001
	vigemNoFreeSlot  = 0xE0000002
)

var vg struct {
	mu      sync.Mutex
	dll     *windows.DLL
	procs   map[string]*windows.Proc
	client  uintptr
	err     error // son bağlanma hatası
	lastTry time.Time
	pads    int
}

// PadDriverInstalled, ViGEmBus sürücüsünün kurulu olup olmadığını DLL yüklemeden söyler.
func PadDriverInstalled() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\ViGEmBus`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	k.Close()
	return true
}

// PadDLLInfo, gömülü DLL'in çıkarılacağı yolu ve SHA-256 özetini verir (arayüzde
// kullanıcıya gösterilir: exe'nin içinde ne olduğu ve nereye yazılacağı açık olsun).
func PadDLLInfo() (path, sha string) {
	sum := sha256.Sum256(vigemDLL)
	sha = hex.EncodeToString(sum[:])
	dir := PadDir
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return "", sha
		}
		dir = filepath.Join(base, "RemoteDesk")
	}
	// Dosya adında özet var: eski bir sürüm açıkken yenisi onun üstüne yazılmaya çalışılmaz.
	return filepath.Join(dir, "ViGEmClient-"+sha[:8]+".dll"), sha
}

// PadDir, DLL'in çıkarılacağı klasör (uygulamanın veri klasörü). Boşsa %LOCALAPPDATA%\RemoteDesk.
var PadDir string

// extractDLL, gömülü DLL'i veri klasörüne yazar (içerik aynıysa yeniden yazmaz).
func extractDLL() (string, error) {
	path, sha := PadDLLInfo()
	if path == "" {
		return "", errors.New("önbellek klasörü bulunamadı")
	}
	if b, err := os.ReadFile(path); err == nil && bytes.Equal(b, vigemDLL) {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	log.Printf("oyun kolu: ViGEmClient.dll (MIT, açık kaynak) çıkarılıyor: %s (SHA-256 %s)", path, sha)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, vigemDLL, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return path, nil
}

func loadVigemLocked() error {
	if vg.dll != nil {
		return nil
	}
	path, err := extractDLL()
	if err != nil {
		return fmt.Errorf("ViGEmClient.dll çıkarılamadı: %w", err)
	}
	dll, err := windows.LoadDLL(path)
	if err != nil {
		return fmt.Errorf("ViGEmClient.dll yüklenemedi: %w", err)
	}
	procs := map[string]*windows.Proc{}
	for _, n := range []string{"vigem_alloc", "vigem_connect", "vigem_disconnect", "vigem_free",
		"vigem_target_x360_alloc", "vigem_target_add", "vigem_target_x360_update",
		"vigem_target_x360_register_notification", "vigem_target_x360_unregister_notification",
		"vigem_target_remove", "vigem_target_free"} {
		p, err := dll.FindProc(n)
		if err != nil {
			dll.Release()
			return fmt.Errorf("ViGEmClient.dll: %w", err)
		}
		procs[n] = p
	}
	vg.dll, vg.procs = dll, procs
	return nil
}

func call(name string, args ...uintptr) uintptr {
	r, _, _ := vg.procs[name].Call(args...)
	return r
}

// connectLocked, sürücüye bir kez bağlanır. Başarısızsa 5 sn içinde yeniden denenmez
// (her "pad" mesajında DLL/sürücü yoklanmasın); sürücü sonradan kurulursa bağlanır.
func connectLocked() error {
	if vg.client != 0 {
		return nil
	}
	if vg.err != nil && time.Since(vg.lastTry) < 5*time.Second {
		return vg.err
	}
	vg.lastTry = time.Now()
	vg.err = func() error {
		if err := loadVigemLocked(); err != nil {
			return err
		}
		c := call("vigem_alloc")
		if c == 0 {
			return errors.New("ViGEm istemcisi ayrılamadı")
		}
		switch r := uint32(call("vigem_connect", c)); r {
		case vigemOK:
			vg.client = c
			return nil
		case vigemBusNotFound:
			call("vigem_free", c)
			return ErrNoPadDriver
		default:
			call("vigem_free", c)
			return fmt.Errorf("ViGEmBus sürücüsüne bağlanılamadı (0x%08X)", r)
		}
	}()
	return vg.err
}

// Pad, bir sanal Xbox 360 kolu.
type Pad struct {
	t  uintptr
	fn atomic.Pointer[func(big, small uint8)] // oyunun titreşimi
}

// rumblePads: sürücünün hedef işaretçisi -> *Pad. Titreşim bildirimi sürücünün kendi iş
// parçacığından gelir; vg.mu alınmaz (kol çıkarılırken o kilit tutulur, kilitlenme olurdu).
var rumblePads sync.Map

// rumbleCB: EVT_VIGEM_X360_NOTIFICATION(client, target, büyük motor, küçük motor, led, kullanıcı).
// UCHAR değerlerin üst bitleri tanımsızdır, maskelenir.
var rumbleCB = sync.OnceValue(func() uintptr {
	return windows.NewCallback(func(client, target, big, small, led, user uintptr) uintptr {
		if p, ok := rumblePads.Load(target); ok {
			if fn := p.(*Pad).fn.Load(); fn != nil {
				(*fn)(uint8(big), uint8(small))
			}
		}
		return 0
	})
})

// OnRumble, oyunun titreşimi değişince çağrılacak işlevi ayarlar (nil: bildirim yok).
// fn sürücünün iş parçacığında çalışır; beklememelidir.
func (p *Pad) OnRumble(fn func(big, small uint8)) {
	if fn == nil {
		p.fn.Store(nil)
		return
	}
	p.fn.Store(&fn)
}

// NewPad, yeni bir sanal kol takar (en fazla MaxPads).
func NewPad() (*Pad, error) {
	vg.mu.Lock()
	defer vg.mu.Unlock()
	if vg.pads >= MaxPads {
		return nil, ErrTooManyPads
	}
	if err := connectLocked(); err != nil {
		return nil, err
	}
	t := call("vigem_target_x360_alloc")
	if t == 0 {
		return nil, errors.New("sanal kol ayrılamadı")
	}
	if r := uint32(call("vigem_target_add", vg.client, t)); r != vigemOK {
		call("vigem_target_free", t)
		if r == vigemNoFreeSlot {
			return nil, ErrTooManyPads
		}
		return nil, fmt.Errorf("sanal kol takılamadı (0x%08X)", r)
	}
	vg.pads++
	p := &Pad{t: t}
	rumblePads.Store(t, p)
	if r := uint32(call("vigem_target_x360_register_notification", vg.client, t, rumbleCB(), 0)); r != vigemOK {
		log.Printf("oyun kolu: titreşim bildirimi açılamadı (0x%08X)", r) // kol yine çalışır
	}
	return p, nil
}

// Update, kolun durumunu gönderir.
func (p *Pad) Update(s PadState) error {
	vg.mu.Lock()
	defer vg.mu.Unlock()
	if p.t == 0 {
		return errors.New("kol kapalı")
	}
	// XUSB_REPORT 12 bayt: Windows x64'te değerle geçen bu boyuttaki yapı, kopyasının adresiyle geçer.
	rep := s
	if r := uint32(call("vigem_target_x360_update", vg.client, p.t, uintptr(unsafe.Pointer(&rep)))); r != vigemOK {
		return fmt.Errorf("kol güncellenemedi (0x%08X)", r)
	}
	return nil
}

// Close, basılı tuş kalmasın diye önce sıfır durumu gönderir, sonra kolu çıkarır.
func (p *Pad) Close() {
	vg.mu.Lock()
	defer vg.mu.Unlock()
	if p.t == 0 {
		return
	}
	var zero PadState
	call("vigem_target_x360_update", vg.client, p.t, uintptr(unsafe.Pointer(&zero)))
	rumblePads.Delete(p.t)
	call("vigem_target_remove", vg.client, p.t)
	// Kitaplığın bildirim iş parçacığı kendi başına (ayrık) biter ve o ana kadar hedefi okur:
	// bildirim kaydı ve hedefin belleği ancak o bittikten sonra bırakılır.
	t := p.t
	time.AfterFunc(3*time.Second, func() {
		vg.mu.Lock()
		defer vg.mu.Unlock()
		call("vigem_target_x360_unregister_notification", t)
		call("vigem_target_free", t)
	})
	p.t = 0
	vg.pads--
}
