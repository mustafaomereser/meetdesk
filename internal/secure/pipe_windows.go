package secure

import (
	"errors"
	"fmt"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	servicePipe = `\\.\pipe\meetdesk-secure`
	serviceName = "MeetdeskSecure"
	// Yalnızca okuma, yazma ve öznitelikler: "boru örneği açma" hakkı verilmez (başka bir program
	// servisin yerine geçip istekleri karşılayamasın).
	clientAccess = windows.FILE_GENERIC_READ | windows.FILE_WRITE_DATA | windows.FILE_WRITE_ATTRIBUTES
)

var (
	kernel32                        = windows.NewLazySystemDLL("kernel32.dll")
	procGetNamedPipeServerProcessId = kernel32.NewProc("GetNamedPipeServerProcessId")
	procGetNamedPipeClientProcessId = kernel32.NewProc("GetNamedPipeClientProcessId")
	procGetNamedPipeClientSessionId = kernel32.NewProc("GetNamedPipeClientSessionId")
)

const badNumber = ^uint32(0)

func pipeNumber(p *windows.LazyProc, h windows.Handle) uint32 {
	var v uint32
	if r, _, _ := p.Call(uintptr(h), uintptr(unsafe.Pointer(&v))); r == 0 {
		return badNumber
	}
	return v
}

// pipeEnd, eşzamanlı bir boru ucudur; her işlemin süre sınırı vardır.
type pipeEnd struct {
	h       windows.Handle
	timeout time.Duration // 0: sınırsız
}

func (p *pipeEnd) guard() func() {
	if p.timeout == 0 {
		return func() {}
	}
	t := time.AfterFunc(p.timeout, func() { windows.CancelIoEx(p.h, nil) })
	return func() { t.Stop() }
}

func (p *pipeEnd) Read(b []byte) (int, error) {
	defer p.guard()()
	var n uint32
	err := windows.ReadFile(p.h, b, &n, nil)
	if err == nil && n == 0 && len(b) > 0 {
		err = errors.New("boru kapandı")
	}
	return int(n), err
}

func (p *pipeEnd) Write(b []byte) (int, error) {
	done := 0
	for done < len(b) {
		stop := p.guard()
		var n uint32
		err := windows.WriteFile(p.h, b[done:min(len(b), done+1<<20)], &n, nil)
		stop()
		if err != nil {
			return done, err
		}
		done += int(n)
	}
	return done, nil
}

// listen, yalnızca SYSTEM'in ve verilen kullanıcının açabildiği, ağa kapalı bir boru açar.
func listen(name, sid string, first bool) (windows.Handle, error) {
	if _, err := windows.StringToSid(sid); err != nil {
		return 0, err
	}
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;0x%x;;;%s)", uint32(clientAccess), sid))
	if err != nil {
		return 0, err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	open := uint32(windows.PIPE_ACCESS_DUPLEX)
	if first {
		open |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}
	return windows.CreateNamedPipe(n, open,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		windows.PIPE_UNLIMITED_INSTANCES, 1<<20, 1<<16, 0, &sa)
}

func accept(h windows.Handle) error {
	if err := windows.ConnectNamedPipe(h, nil); err != nil && err != windows.ERROR_PIPE_CONNECTED {
		return err
	}
	return nil
}

// dial, boruya bağlanır ve karşı ucun beklenen süreç olduğunu doğrular.
func dial(name string, pid uint32, wait time.Duration) (windows.Handle, error) {
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	end := time.Now().Add(wait)
	for {
		h, err := windows.CreateFile(n, clientAccess, 0, nil, windows.OPEN_EXISTING,
			windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if err == nil {
			if got := pipeNumber(procGetNamedPipeServerProcessId, h); pid == 0 || got != pid {
				windows.CloseHandle(h)
				return 0, errors.New("borunun öbür ucu beklenen süreç değil")
			}
			return h, nil
		}
		if time.Now().After(end) {
			return 0, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}
