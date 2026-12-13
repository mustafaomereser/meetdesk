//go:build darwin

package sysutil

import "net"

// WakeMACs, uyandırma sinyalinin gönderileceği ağ kartı adresleridir (yerel ağa bağlı olanlar).
func WakeMACs() []string {
	var out []string
	ifs, _ := net.Interfaces()
	for _, it := range ifs {
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagLoopback != 0 || len(it.HardwareAddr) != 6 {
			continue
		}
		addrs, _ := it.Addrs()
		for _, ad := range addrs {
			if n, ok := ad.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() && len(out) < 4 {
				out = append(out, it.HardwareAddr.String())
				break
			}
		}
	}
	return out
}

// WakeArmed: macOS'ta bu ayar ("Ağ erişimi için uyandır") buradan okunmaz.
func WakeArmed() string { return "" }
