package secure

import (
	"bytes"
	"errors"
	"io"
	"log"
	"os"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"remotedesk/internal/capture"
	"remotedesk/internal/sysutil"
)

const pipeNameLen = 64

func helper(pipe, sid string, client uint32) error {
	if len(pipe) != pipeNameLen || !strings.HasPrefix(pipe, "meetdesk-") || strings.ContainsAny(pipe, `\/`) {
		return errors.New("geçersiz boru adı")
	}
	sysutil.SetDPIAware()
	h, err := listen(`\\.\pipe\`+pipe, sid, true)
	if err != nil {
		return err
	}
	// Uygulama bağlanmazsa boşta kalma.
	t := time.AfterFunc(15*time.Second, func() { os.Exit(0) })
	if err := accept(h); err != nil {
		return err
	}
	t.Stop()
	if got := pipeNumber(procGetNamedPipeClientProcessId, h); got != client {
		return errors.New("beklenmeyen istemci")
	}
	onFreshThread(func() { serveHelper(&pipeEnd{h, 0}, &winScreen{}) })
	return nil
}

// onFreshThread, f'yi daha önce hiç kullanılmamış bir iş parçacığında çalıştırır ve bekler.
// Masaüstü iş parçacığına bağlıdır; programın ana iş parçacığında SetThreadDesktop "kaynak
// kullanımda" diyerek başarısız olur.
func onFreshThread(f func()) {
	runtime.LockOSThread() // bu iş parçacığı meşgul kalsın: f başka birinde çalışmak zorunda
	defer runtime.UnlockOSThread()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread() // bırakılmaz: iş bitince iş parçacığı da kapanır
		f()
	}()
	<-done
}

func desktopName(h uintptr) string {
	var buf [64]uint16
	const uoiName = 2
	procGetUserObjInfo.Call(h, uoiName, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), 0)
	return windows.UTF16ToString(buf[:])
}

// attach, iş parçacığını verilen masaüstüne geçirir.
func attach(h uintptr) error {
	r, _, err := procSetThreadDesktop.Call(h)
	if r != 0 {
		return nil
	}
	// Zaten oradaysa (yardımcı o masaüstünde başlatılır) geçişe gerek yok.
	cur, _, _ := procGetThreadDesktop.Call(uintptr(windows.GetCurrentThreadId()))
	if cur != 0 && strings.EqualFold(desktopName(cur), desktopName(h)) {
		return nil
	}
	return err
}

// screen, yardımcının ekran ve girdi işlemleridir (testte sahtesi kullanılır).
type screen interface {
	// enter, korumalı masaüstüne geçer; o açık değilse false döner.
	enter() bool
	grab(x, y, w, h int) ([]byte, error)
	input(raw []byte) bool
}

// serveHelper, boru kapanana kadar istekleri sırayla karşılar.
func serveHelper(rw io.ReadWriter, s screen) {
	var prev []byte
	var prevD [4]int
	for {
		op, b, err := readReq(rw)
		if err != nil {
			return
		}
		st := byte(stErr)
		switch {
		case !s.enter():
			st, prev = stOff, nil
		case op == opInput:
			if s.input(b) {
				st = stSame
			}
		case op == opGrab:
			d := parseGrab(b)
			pix, err := s.grab(d[0], d[1], d[2], d[3])
			if err != nil {
				log.Printf("ekran alınamadı: %v", err)
				break
			}
			if d == prevD && bytes.Equal(pix, prev) {
				st = stSame
				break
			}
			prev, prevD = append(prev[:0], pix...), d
			if writeFrame(rw, d[2], d[3], pix) != nil {
				return
			}
			continue
		}
		if _, err := rw.Write([]byte{st}); err != nil {
			return
		}
	}
}

var (
	user32               = windows.NewLazySystemDLL("user32.dll")
	procOpenInputDesktop = user32.NewProc("OpenInputDesktop")
	procSetThreadDesktop = user32.NewProc("SetThreadDesktop")
	procGetThreadDesktop = user32.NewProc("GetThreadDesktop")
	procCloseDesktop     = user32.NewProc("CloseDesktop")
	procGetUserObjInfo   = user32.NewProc("GetUserObjectInformationW")
	procSendInput        = user32.NewProc("SendInput")
)

type winScreen struct {
	desk   uintptr
	failed bool // geçiş hatası bir kez yazılır
	cp     *capture.Capturer
}

func (s *winScreen) enter() bool {
	const genericAll = 0x10000000
	h, _, _ := procOpenInputDesktop.Call(0, 0, genericAll)
	if h == 0 {
		return false
	}
	// Yalnızca Windows'un korumalı masaüstü: kullanıcının masaüstünde hiçbir şey yapılmaz.
	if !strings.EqualFold(desktopName(h), "Winlogon") {
		procCloseDesktop.Call(h)
		return false
	}
	if s.desk != 0 {
		procCloseDesktop.Call(h) // zaten o masaüstündeyiz
		return true
	}
	if err := attach(h); err != nil {
		if !s.failed {
			s.failed = true
			log.Printf("masaüstüne geçilemedi: %v", err)
		}
		procCloseDesktop.Call(h)
		return false
	}
	s.desk = h
	log.Printf("korumalı masaüstüne geçildi")
	return true
}

// grab: yalnızca gerçekten var olan bir monitör istenebilir.
func (s *winScreen) grab(x, y, w, h int) ([]byte, error) {
	ds, err := capture.Displays()
	if err != nil {
		return nil, err
	}
	for _, d := range ds {
		if d.X != x || d.Y != y || d.W != w || d.H != h {
			continue
		}
		if s.cp == nil {
			if s.cp, err = capture.New(); err != nil {
				return nil, err
			}
		}
		f, err := s.cp.CaptureGDI(d)
		if err != nil {
			s.cp.Close()
			s.cp = nil
			return nil, err
		}
		return f.Pix, nil
	}
	return nil, errors.New("monitör yok")
}

func (s *winScreen) input(raw []byte) bool {
	n := uintptr(len(raw) / inputSize)
	r, _, _ := procSendInput.Call(n, uintptr(unsafe.Pointer(&raw[0])), inputSize)
	return r == n
}
