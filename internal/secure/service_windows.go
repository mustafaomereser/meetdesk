package secure

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"remotedesk/internal/sysutil"
)

// Main, exe servis / yardımcı / kurulum olarak başlatıldıysa işini yapıp true döner.
func Main(args []string) bool {
	if len(args) < 3 || args[1] != "-secure" {
		return false
	}
	fs := flag.NewFlagSet("secure", flag.ContinueOnError)
	sid := fs.String("sid", "", "")
	pipe := fs.String("pipe", "", "")
	client := fs.Uint("client", 0, "")
	if fs.Parse(args[3:]) != nil {
		os.Exit(2)
	}
	var err error
	switch args[2] {
	case "service":
		logTo("servis.log")
		err = svc.Run(serviceName, &service{sid: *sid})
	case "helper":
		logTo("yardimci.log")
		err = helper(*pipe, *sid, uint32(*client))
	case "install":
		err = install(*sid)
	case "remove":
		err = remove()
	default:
		err = errors.New("bilinmeyen komut")
	}
	if err != nil {
		log.Printf("HATA: %v", err)
		os.Exit(1)
	}
	return true
}

// logTo: günlük, servisin kendi klasöründe durur (yalnızca yönetici yazabilir, herkes okur).
func logTo(name string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if f, err := os.Create(filepath.Join(filepath.Dir(exe), name)); err == nil {
		log.SetOutput(f)
	}
}

// ---- servis ----

type service struct{ sid string }

func (s *service) Execute(_ []string, r <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	first, err := listen(servicePipe, s.sid, true)
	if err != nil {
		log.Printf("boru açılamadı: %v", err)
		return false, 1
	}
	// Servis durunca (çökse bile) yardımcı da sonlanır.
	job, err := windows.CreateJobObject(nil, nil)
	if err == nil {
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
			BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE},
		}
		windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	}
	go s.loop(first, job)
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for c := range r {
		switch c.Cmd {
		case svc.Interrogate:
			st <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			st <- svc.Status{State: svc.StopPending}
			return false, 0
		}
	}
	return false, 0
}

func (s *service) loop(h, job windows.Handle) {
	var cur windows.Handle // çalışan yardımcı (aynı anda en çok bir tane)
	for {
		if err := accept(h); err == nil {
			if cur != 0 {
				windows.TerminateProcess(cur, 0)
				windows.CloseHandle(cur)
			}
			if cur, err = s.serve(h, job); err != nil {
				log.Printf("istek: %v", err)
			}
		}
		windows.DisconnectNamedPipe(h)
		windows.CloseHandle(h)
		for {
			var err error
			if h, err = listen(servicePipe, s.sid, false); err == nil {
				break
			}
			log.Printf("boru açılamadı: %v", err)
			time.Sleep(time.Second)
		}
	}
}

// serve, bağlanan uygulamanın oturumunda yardımcıyı başlatır ve borusunun adını verir.
func (s *service) serve(h, job windows.Handle) (windows.Handle, error) {
	pid, sess := pipeNumber(procGetNamedPipeClientProcessId, h), pipeNumber(procGetNamedPipeClientSessionId, h)
	if pid == badNumber || sess == badNumber || sess == 0 {
		return 0, errors.New("istemci tanınmadı")
	}
	b := make([]byte, 24)
	rand.Read(b)
	name := "meetdesk-" + hex.EncodeToString(b)
	name += strings.Repeat("x", pipeNameLen-len(name))
	proc, hpid, err := spawn(sess, "-secure", "helper", "-pipe", name, "-sid", s.sid, "-client", fmt.Sprint(pid))
	if err != nil {
		return 0, err
	}
	if job != 0 {
		windows.AssignProcessToJobObject(job, proc)
	}
	p := &pipeEnd{h, 3 * time.Second}
	if _, err := p.Write(append(binary.LittleEndian.AppendUint32(nil, hpid), name...)); err != nil {
		return proc, err
	}
	p.Read(make([]byte, 1)) // istemci okuduğunu bildirir: boru erken kapanıp veri kaybolmasın
	return proc, nil
}

// spawn, bu exe'yi SYSTEM olarak verilen oturumun korumalı masaüstünde başlatır.
func spawn(sess uint32, args ...string) (windows.Handle, uint32, error) {
	var self, tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &self); err != nil {
		return 0, 0, err
	}
	defer self.Close()
	if err := windows.DuplicateTokenEx(self, windows.TOKEN_ALL_ACCESS, nil, windows.SecurityImpersonation, windows.TokenPrimary, &tok); err != nil {
		return 0, 0, err
	}
	defer tok.Close()
	if err := windows.SetTokenInformation(tok, windows.TokenSessionId, (*byte)(unsafe.Pointer(&sess)), 4); err != nil {
		return 0, 0, fmt.Errorf("oturum: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, 0, err
	}
	app, _ := windows.UTF16PtrFromString(exe)
	cmd, _ := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(exe))
	desk, _ := windows.UTF16PtrFromString(`winsta0\winlogon`)
	si := windows.StartupInfo{Desktop: desk}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(tok, app, cmd, nil, nil, false, windows.CREATE_NO_WINDOW, nil, dir, &si, &pi); err != nil {
		return 0, 0, fmt.Errorf("yardımcı başlatılamadı: %w", err)
	}
	windows.CloseHandle(pi.Thread)
	return pi.Process, pi.ProcessId, nil
}

// ---- kurulum (yönetici olarak) ----

func installDir() (string, error) {
	p, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	return filepath.Join(p, "Meetdesk"), err
}

const (
	serviceExe  = "meetdesk-servis.exe"
	versionFile = "surum.txt"
)

// installedVersion, kurulu servisin sürümüdür (dosya yoksa ilk sürüm: 1).
func installedVersion() int {
	dir, err := installDir()
	if err != nil {
		return 1
	}
	b, _ := os.ReadFile(filepath.Join(dir, versionFile))
	if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
		return n
	}
	return 1
}

// userSID: boru yalnızca tek bir gerçek kullanıcıya açılabilir ("Herkes" gibi gruplara değil).
func userSID(s string) bool {
	sid, err := windows.StringToSid(s)
	if err != nil {
		return false
	}
	_, _, kind, err := sid.LookupAccount("")
	return err == nil && kind == windows.SidTypeUser
}

func install(sid string) error {
	if !userSID(sid) {
		return errors.New("geçersiz kullanıcı")
	}
	dir, err := installDir()
	if err != nil {
		return err
	}
	if err := remove(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	dst := filepath.Join(dir, serviceExe)
	if err := copyFile(self, dst); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, versionFile), []byte(strconv.Itoa(serviceVersion)), 0o644); err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.CreateService(serviceName, dst, mgr.Config{
		StartType:   mgr.StartAutomatic,
		DisplayName: "Meetdesk kilit ekranı yardımcısı",
		Description: "Uzaktan bağlıyken kilit ekranının ve yönetici onayının (UAC) görülüp kullanılmasını sağlar. Meetdesk > Ayarlar > Güvenlik altından kaldırılır.",
	}, "-secure", "service", "-sid", sid)
	if err != nil {
		return err
	}
	defer s.Close()
	return s.Start()
}

func remove() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if s, err := m.OpenService(serviceName); err == nil {
		s.Control(svc.Stop)
		for range 50 {
			if st, err := s.Query(); err != nil || st.State == svc.Stopped {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		err = s.Delete()
		s.Close()
		if err != nil {
			return err
		}
		time.Sleep(500 * time.Millisecond) // kayıt ve dosya kilidi düşsün
	}
	dir, err := installDir()
	if err != nil {
		return err
	}
	for _, f := range []string{serviceExe, versionFile, "servis.log", "yardimci.log"} {
		for range 20 {
			if err := os.Remove(filepath.Join(dir, f)); err == nil || os.IsNotExist(err) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	os.Remove(dir) // boşsa
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Setup, servisi kurar ya da kaldırır (Windows yönetici onayı ister) ve sonucu bekler.
func Setup(on bool) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	args := []string{"-secure", "remove"}
	if on {
		args = []string{"-secure", "install", "-sid", user.User.Sid.String()}
	}
	if err := sysutil.RunElevated(args...); err != nil {
		return errors.New("Yönetici izni verilmedi.")
	}
	for range 50 {
		if st := GetStatus(); st.Installed == on && st.Running == on && !st.Outdated {
			ready.Lock()
			ready.at = time.Time{}
			ready.Unlock()
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	if on {
		return errors.New("Servis kurulamadı.")
	}
	return errors.New("Servis kaldırılamadı.")
}
