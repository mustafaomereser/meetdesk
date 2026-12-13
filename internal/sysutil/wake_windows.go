//go:build windows

package sysutil

import (
	"net"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type adapter struct{ mac, desc string }

// wakeAdapters: ağ geçidi olan (gerçekten internete çıkan) kablolu ve kablosuz kartlar.
func wakeAdapters() (out []adapter) {
	size := uint32(16 << 10)
	for range 4 {
		buf := make([]byte, size)
		head := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		const includeGateways = 0x80
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, includeGateways, 0, head, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return nil
		}
		for a := head; a != nil; a = a.Next {
			if a.PhysicalAddressLength == 6 && a.FirstGatewayAddress != nil &&
				(a.IfType == windows.IF_TYPE_ETHERNET_CSMACD || a.IfType == windows.IF_TYPE_IEEE80211) && len(out) < 4 {
				out = append(out, adapter{net.HardwareAddr(a.PhysicalAddress[:6]).String(), windows.UTF16PtrToString(a.Description)})
			}
		}
		return out
	}
	return nil
}

// WakeMACs, uyandırma sinyalinin gönderileceği ağ kartı adresleridir.
func WakeMACs() []string {
	var out []string
	for _, a := range wakeAdapters() {
		out = append(out, a.mac)
	}
	return out
}

// WakeArmed: Windows ağ kartının bilgisayarı uyandırmasına izin veriyor mu ("on" | "off" | "").
func WakeArmed() string {
	cmd := exec.Command("powercfg", "/devicequery", "wake_armed")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	b, err := cmd.Output()
	list := wakeAdapters()
	if err != nil || len(list) == 0 {
		return ""
	}
	for _, a := range list {
		if strings.Contains(string(b), a.desc) {
			return "on"
		}
	}
	return "off"
}
