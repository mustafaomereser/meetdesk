package secure

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fake, gerçek ekrana ve girdiye dokunmayan yardımcı ekranıdır.
type fake struct {
	on     bool
	pix    []byte
	inputs [][]byte
}

func (f *fake) enter() bool { return f.on }
func (f *fake) grab(_, _, w, h int) ([]byte, error) {
	if len(f.pix) != w*h*4 {
		return nil, fmt.Errorf("monitör yok")
	}
	return f.pix, nil
}
func (f *fake) input(b []byte) bool { f.inputs = append(f.inputs, bytes.Clone(b)); return true }

// TestMain: TestAttach, bu programı görünmeyen bir masaüstünde yeniden başlatır.
func TestMain(m *testing.M) {
	if name := os.Getenv("MEETDESK_TEST_DESK"); name != "" {
		n, _ := windows.UTF16PtrFromString(name)
		h, _, err := user32.NewProc("OpenDesktopW").Call(uintptr(unsafe.Pointer(n)), 0, 0, 0x10000000)
		if h != 0 {
			onFreshThread(func() {
				r, _, e := procSetThreadDesktop.Call(h)
				if err = nil; r == 0 {
					err = e
				} else if e := attach(h); e != nil {
					err = e
				}
			})
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Yardımcı, başlatıldığı masaüstüne geçebilmeli (ana iş parçacığında "kaynak kullanımda" hatası).
func TestAttach(t *testing.T) {
	name := fmt.Sprintf("meetdesk-test-%d", os.Getpid())
	n, _ := windows.UTF16PtrFromString(name)
	h, _, err := user32.NewProc("CreateDesktopW").Call(uintptr(unsafe.Pointer(n)), 0, 0, 0, 0x10000000, 0)
	if h == 0 {
		t.Skip("masaüstü açılamadı:", err)
	}
	defer procCloseDesktop.Call(h)
	t.Setenv("MEETDESK_TEST_DESK", name)
	exe, _ := os.Executable()
	cmd, _ := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe}))
	desk, _ := windows.UTF16PtrFromString(`winsta0\` + name)
	si := windows.StartupInfo{Desktop: desk}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, cmd, nil, nil, false, windows.CREATE_NO_WINDOW, nil, nil, &si, &pi); err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)
	code := uint32(99)
	windows.WaitForSingleObject(pi.Process, 10000)
	windows.GetExitCodeProcess(pi.Process, &code)
	if code != 0 {
		t.Fatalf("masaüstüne geçilemedi (çıkış kodu %d)", code)
	}
}

func mySID(t *testing.T) string {
	t.Helper()
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	return u.User.Sid.String()
}

// TestPipe, istemci ile yardımcının konuşmasını gerçek boruda, sahte ekranla dener.
func TestPipe(t *testing.T) {
	name := fmt.Sprintf(`\\.\pipe\meetdesk-test-%d`, os.Getpid())
	h, err := listen(name, mySID(t), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := listen(name, mySID(t), true); err == nil {
		t.Fatal("aynı ad ikinci kez ilk örnek olarak açıldı")
	}
	if _, err := dial(name, uint32(os.Getpid())+1, 0); err == nil {
		t.Fatal("başka sürecin borusuna bağlanıldı")
	}
	windows.DisconnectNamedPipe(h)

	const w, hh = 640, 480
	f := &fake{pix: bytes.Repeat([]byte{1, 2, 3, 4}, w*hh)}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := accept(h); err != nil {
			t.Error(err)
			return
		}
		serveHelper(&pipeEnd{h, 0}, f)
	}()
	ch, err := dial(name, uint32(os.Getpid()), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	p := &pipeEnd{ch, 3 * time.Second}
	dst := make([]byte, w*hh*4)
	grab := func(gw, gh int) byte {
		if err := writeReq(p, opGrab, grabPayload(0, 0, gw, gh)); err != nil {
			t.Fatal(err)
		}
		st, err := readReply(p, dst, gw, gh)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := grab(w, hh); st != stOff {
		t.Fatalf("normal masaüstünde kare verildi: %d", st)
	}
	in := make([]byte, 2*inputSize)
	in[0] = 7
	writeReq(p, opInput, in)
	if st, _ := readReply(p, nil, 0, 0); st != stOff || len(f.inputs) != 0 {
		t.Fatalf("normal masaüstünde girdi uygulandı: %d", st)
	}
	f.on = true
	if st := grab(w, hh); st != stNew || !bytes.Equal(dst, f.pix) {
		t.Fatalf("kare gelmedi: %d", st)
	}
	if st := grab(w, hh); st != stSame {
		t.Fatalf("değişmeyen kare yeniden gönderildi: %d", st)
	}
	f.pix[100] = 99
	if st := grab(w, hh); st != stNew || dst[100] != 99 {
		t.Fatalf("değişen kare gelmedi: %d", st)
	}
	if st := grab(w, hh-1); st != stErr {
		t.Fatalf("olmayan monitör: %d", st)
	}
	writeReq(p, opInput, in)
	if st, _ := readReply(p, nil, 0, 0); st != stSame || len(f.inputs) != 1 || !bytes.Equal(f.inputs[0], in) {
		t.Fatalf("girdi ulaşmadı: %d", st)
	}
	// Geçersiz istek bağlantıyı bitirir.
	p.Write([]byte{opInput, 0xff, 0xff, 0xff, 0x7f})
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("bozuk istek bağlantıyı bitirmedi")
	}
	windows.CloseHandle(ch)
	windows.CloseHandle(h)
}

// Yanıt vermeyen karşı uç sonsuza kadar bekletmez.
func TestTimeout(t *testing.T) {
	name := fmt.Sprintf(`\\.\pipe\meetdesk-test2-%d`, os.Getpid())
	h, err := listen(name, mySID(t), true)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	ch, err := dial(name, uint32(os.Getpid()), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(ch)
	t0 := time.Now()
	if _, err := (&pipeEnd{ch, 200 * time.Millisecond}).Read(make([]byte, 1)); err == nil || time.Since(t0) > 2*time.Second {
		t.Fatalf("%v, %v", err, time.Since(t0))
	}
}

func TestReadReq(t *testing.T) {
	for _, c := range []struct {
		op byte
		n  uint32
	}{{opGrab, 15}, {opGrab, 1 << 31}, {opInput, 0}, {opInput, 39}, {opInput, (maxInputs + 1) * inputSize}, {3, 16}} {
		b := binary.LittleEndian.AppendUint32([]byte{c.op}, c.n)
		if _, _, err := readReq(io.MultiReader(bytes.NewReader(b), bytes.NewReader(make([]byte, 64)))); err == nil {
			t.Fatalf("kabul edildi: %+v", c)
		}
	}
}

func TestUserSID(t *testing.T) {
	if !userSID(mySID(t)) {
		t.Fatal("kendi hesabım tanınmadı")
	}
	for _, s := range []string{"", "S-1-1-0", "S-1-5-11", "S-1-5-32-545", "x)(A;;GA;;;WD"} { // Herkes, Authenticated Users, Users, enjeksiyon
		if userSID(s) {
			t.Fatalf("grup ya da bozuk kimlik kabul edildi: %q", s)
		}
	}
}
