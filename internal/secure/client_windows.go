package secure

import (
	"encoding/binary"
	"errors"
	"io"
	"log"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"remotedesk/internal/sysutil"
)

// grabEvery: korumalı ekran en çok bu sıklıkta alınır (çoğunlukla durgundur, 15 kare/sn yeter).
const grabEvery = 66 * time.Millisecond

var cl struct {
	mu    sync.Mutex
	p     *pipeEnd
	retry time.Time // bundan önce yeniden bağlanma denenmez

	buf  []byte // son kare
	d    [4]int
	at   time.Time
	used time.Time
}

// cached, sık sorulan bir durumu kısa süre saklar.
type cached struct {
	sync.Mutex
	at time.Time
	on bool
}

func (c *cached) get(ttl time.Duration, f func() bool) bool {
	c.Lock()
	defer c.Unlock()
	if now := time.Now(); now.Sub(c.at) > ttl {
		c.at, c.on = now, f()
	}
	return c.on
}

var act, ready cached

// Active, korumalı masaüstü (kilit ekranı, UAC) açık ve servis çalışıyorsa true döner.
func Active() bool {
	return act.get(100*time.Millisecond, func() bool { return Ready() && sysutil.SecureDesktopActive() })
}

// Ready, servis kurulu ve çalışıyor mu.
func Ready() bool {
	return ready.get(5*time.Second, func() bool { return servicePID() != 0 })
}

// servicePID, çalışan servisin süreç numarasıdır. Windows'un servis yöneticisinden alınır:
// yalnızca yönetici servis kurabildiği için taklit edilemez.
func servicePID() uint32 {
	st, _ := queryService()
	if st == nil || st.CurrentState != windows.SERVICE_RUNNING {
		return 0
	}
	return st.ProcessId
}

func queryService() (st *windows.SERVICE_STATUS_PROCESS, installed bool) {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, false
	}
	defer windows.CloseServiceHandle(m)
	n, _ := windows.UTF16PtrFromString(serviceName)
	s, err := windows.OpenService(m, n, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return nil, err == windows.ERROR_ACCESS_DENIED
	}
	defer windows.CloseServiceHandle(s)
	st = &windows.SERVICE_STATUS_PROCESS{}
	var need uint32
	if windows.QueryServiceStatusEx(s, windows.SC_STATUS_PROCESS_INFO, (*byte)(unsafe.Pointer(st)), uint32(unsafe.Sizeof(*st)), &need) != nil {
		return nil, true
	}
	return st, true
}

// GetStatus, servisin kurulu ve çalışır olup olmadığıdır.
func GetStatus() Status {
	st, installed := queryService()
	return Status{Supported: true, Installed: installed, Running: st != nil && st.CurrentState == windows.SERVICE_RUNNING,
		Outdated: installed && installedVersion() < serviceVersion}
}

// connectLocked, servisten yardımcıyı başlatmasını ister ve ona bağlanır.
func connectLocked() error {
	if cl.p != nil {
		return nil
	}
	if time.Now().Before(cl.retry) {
		return errors.New("bekleniyor")
	}
	cl.retry = time.Now().Add(2 * time.Second)
	err := connectHelper()
	if err != nil {
		log.Printf("kilit ekranı yardımcısına bağlanılamadı: %v", err)
	}
	return err
}

func connectHelper() error {
	h, err := dial(servicePipe, servicePID(), time.Second)
	if err != nil {
		return err
	}
	sp := &pipeEnd{h, 5 * time.Second}
	// Yanıt: yardımcının süreç numarası (uint32) + borusunun adı (64 bayt).
	var b [68]byte
	if _, err = io.ReadFull(sp, b[:]); err == nil {
		sp.Write([]byte{1}) // alındı
	}
	windows.CloseHandle(h)
	if err != nil {
		return err
	}
	ph, err := dial(`\\.\pipe\`+string(b[4:]), binary.LittleEndian.Uint32(b[:]), 3*time.Second)
	if err != nil {
		return err
	}
	cl.p, cl.at, cl.used = &pipeEnd{ph, 3 * time.Second}, time.Time{}, time.Now()
	log.Printf("kilit ekranı yardımcısına bağlanıldı")
	go idle(cl.p)
	return nil
}

// idle, kullanılmayan yardımcıyı bırakır (bağlantı kapanınca kendisi sonlanır).
func idle(p *pipeEnd) {
	for {
		time.Sleep(5 * time.Second)
		cl.mu.Lock()
		done := cl.p != p
		if !done && time.Since(cl.used) > 20*time.Second {
			dropLocked()
			done = true
		}
		cl.mu.Unlock()
		if done {
			return
		}
	}
}

func dropLocked() {
	if cl.p != nil {
		windows.CloseHandle(cl.p.h)
		cl.p = nil
	}
}

// Grab, korumalı masaüstündeki monitörü dst'ye (BGRA) alır. Alınamadıysa false döner.
func Grab(x, y, w, h int, dst []byte) bool {
	if !Active() || w <= 0 || h <= 0 || w > maxSide || h > maxSide || len(dst) < w*h*4 {
		return false
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()
	d := [4]int{x, y, w, h}
	if cl.p != nil && cl.d == d && len(cl.buf) == w*h*4 && time.Since(cl.at) < grabEvery {
		copy(dst, cl.buf)
		return true
	}
	if connectLocked() != nil {
		return false
	}
	if cl.d != d || len(cl.buf) != w*h*4 {
		cl.d, cl.buf, cl.at = d, make([]byte, w*h*4), time.Time{}
	}
	err := writeReq(cl.p, opGrab, grabPayload(x, y, w, h))
	st := byte(stErr)
	if err == nil {
		st, err = readReply(cl.p, cl.buf, w, h)
	}
	if err != nil {
		log.Printf("kilit ekranı yardımcısı: %v", err)
		dropLocked()
		return false
	}
	if st != stNew && (st != stSame || cl.at.IsZero()) {
		cl.at = time.Time{}
		return false
	}
	cl.at, cl.used = time.Now(), time.Now()
	copy(dst, cl.buf)
	return true
}

// Send, INPUT yapılarını korumalı masaüstüne uygular.
func Send(raw []byte) bool {
	if len(raw) == 0 || len(raw)%inputSize != 0 || len(raw) > maxInputs*inputSize {
		return false
	}
	cl.mu.Lock()
	defer cl.mu.Unlock()
	if connectLocked() != nil {
		return false
	}
	cl.used = time.Now()
	err := writeReq(cl.p, opInput, raw)
	st := byte(stErr)
	if err == nil {
		st, err = readReply(cl.p, nil, 0, 0)
	}
	if err != nil {
		log.Printf("kilit ekranı yardımcısı: %v", err)
		dropLocked()
		return false
	}
	return st == stSame
}
