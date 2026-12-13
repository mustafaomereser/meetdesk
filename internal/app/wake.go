package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"remotedesk/internal/host"
	"remotedesk/internal/hub"
	"remotedesk/internal/sysutil"
)

// Uzaktan uyandırma (Wake-on-LAN). Uyuyan bilgisayar internetten uyandırılamaz; sinyali aynı
// ağdan birinin göndermesi gerekir. Sabit şifreyle bağlanan kişiye bu bilgisayarın ağ kartı
// adresi ve rastgele bir uyandırma anahtarı verilir. Uyandırmak istediğinde buluşma sunucusu
// anahtarı doğrular ve sinyali aynı ağda açık duran başka bir Meetdesk'e göndertir.
// Sabit şifre değişince ya da kaldırılınca anahtar da değişir: eski anahtarlar geçersiz olur.

// wakeOn: uyandırma kullanılabilir mi (a.mu tutulurken).
func (a *App) wakeOnLocked() bool { return len(a.set.Passwords) > 0 && !a.set.NoWake }

// newWakeKeyLocked, sabit şifre değişince çağrılır.
func (a *App) newWakeKeyLocked() {
	b := make([]byte, 16)
	rand.Read(b)
	a.set.WakeKey = hex.EncodeToString(b)
}

// wakeInfo, sabit şifreyle bağlanan izleyiciye verilecek bilgidir (kapalıysa nil).
func (a *App) wakeInfo() *host.WakeInfo {
	key := a.wakeKey()
	if key == "" {
		return nil
	}
	macs := sysutil.WakeMACs()
	if len(macs) == 0 {
		return nil
	}
	return &host.WakeInfo{MACs: macs, Key: key}
}

func (a *App) wakeKey() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.wakeOnLocked() {
		return ""
	}
	if a.set.WakeKey == "" {
		a.newWakeKeyLocked()
		a.saveSettingsLocked()
	}
	return a.set.WakeKey
}

// hubHello: anahtar ya da ayar değişince sunucuya yeni durumu bildirir.
func (a *App) hubHello() {
	a.mu.Lock()
	c := a.hubc
	a.mu.Unlock()
	if c != nil {
		c.SendHello()
	}
}

// magicPacket: 6 bayt 0xFF + adres 16 kez.
func magicPacket(mac net.HardwareAddr) []byte {
	b := make([]byte, 0, 102)
	for range 6 {
		b = append(b, 0xff)
	}
	for range 16 {
		b = append(b, mac...)
	}
	return b
}

var wakeLimit struct {
	sync.Mutex
	at []time.Time
}

// sendMagic, uyandırma sinyalini bu bilgisayarın bağlı olduğu yerel ağlara yayınlar.
func sendMagic(macs []string) bool {
	wakeLimit.Lock()
	cut := time.Now().Add(-time.Minute)
	for len(wakeLimit.at) > 0 && wakeLimit.at[0].Before(cut) {
		wakeLimit.at = wakeLimit.at[1:]
	}
	if len(wakeLimit.at) >= 20 {
		wakeLimit.Unlock()
		return false
	}
	wakeLimit.at = append(wakeLimit.at, time.Now())
	wakeLimit.Unlock()

	dst := []string{"255.255.255.255"}
	ifs, _ := net.Interfaces()
	for _, it := range ifs {
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagBroadcast == 0 {
			continue
		}
		addrs, _ := it.Addrs()
		for _, ad := range addrs {
			if n, ok := ad.(*net.IPNet); ok {
				if ip := n.IP.To4(); ip != nil && ip.IsPrivate() && len(n.Mask) == 4 {
					bc := make(net.IP, 4)
					for i := range bc {
						bc[i] = ip[i] | ^n.Mask[i]
					}
					dst = append(dst, bc.String())
				}
			}
		}
	}
	c, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return false
	}
	defer c.Close()
	sent := false
	for _, s := range macs {
		mac, err := net.ParseMAC(s)
		if err != nil || len(mac) != 6 {
			continue
		}
		p := magicPacket(mac)
		for range 3 {
			for _, ip := range dst {
				for _, port := range []int{9, 7} {
					if _, err := c.WriteToUDP(p, &net.UDPAddr{IP: net.ParseIP(ip), Port: port}); err == nil {
						sent = true
					}
				}
			}
			time.Sleep(80 * time.Millisecond)
		}
	}
	return sent
}

// onWake: buluşma sunucusu, bu ağdaki başka bir cihaz için sinyal göndermemizi istedi.
func (a *App) onWake(macs []string) {
	if len(macs) > 4 {
		macs = macs[:4]
	}
	log.Printf("aynı ağdaki bir bilgisayar için uyandırma sinyali gönderiliyor")
	sendMagic(macs)
}

// POST /api/wake/save {id, macs, key}: izleme penceresi, bağlandığı cihazın bilgisini saklar.
func (a *App) handleWakeSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID   string   `json:"id"`
		MACs []string `json:"macs"`
		Key  string   `json:"key"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	var macs []string
	for _, s := range body.MACs {
		if m, err := net.ParseMAC(s); err == nil && len(m) == 6 && len(macs) < 4 {
			macs = append(macs, m.String())
		}
	}
	if len(body.Key) > 64 {
		http.Error(w, "geçersiz istek", 400)
		return
	}
	p := &a.peers
	p.mu.Lock()
	defer p.mu.Unlock()
	x := p.find(cleanPeerID(body.ID))
	if x == nil {
		http.Error(w, "Cihaz listede yok.", 404)
		return
	}
	x.MACs, x.WakeKey = macs, body.Key
	p.saveLocked()
	writeOK(w)
}

// POST /api/wake {id}: kayıtlı cihazı uyandır.
func (a *App) handleWake(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	id := cleanPeerID(body.ID)
	p := &a.peers
	p.mu.Lock()
	var macs []string
	var key string
	if x := p.find(id); x != nil {
		macs, key = x.MACs, x.WakeKey
	}
	p.mu.Unlock()
	if len(macs) == 0 {
		http.Error(w, "Bu cihazın uyandırma bilgisi yok. Açıkken bir kez sabit şifreyle bağlan.", 400)
		return
	}
	go sendMagic(macs) // aynı ağdaysak aracıya gerek yok
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	n, err := hub.Wake(ctx, a.opts.Server, id, key, macs)
	resp := map[string]any{"helpers": n}
	if err != nil {
		resp["msg"] = err.Error() // yerel sinyal yine de gitti
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// GET /api/wake/info: ayar satırındaki durum (ağ kartı uyandırmaya izin veriyor mu).
func (a *App) handleWakeInfo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"state": sysutil.WakeArmed()})
}

// resumeLoop, bilgisayarın uykudan uyandığını saatin sıçramasından anlar: sunucu bağlantısını
// beklemeden yeniler ve bağlanmak isteyen kişi yetişebilsin diye 5 dakika uyanık kalır
// (Windows, uzaktan uyandırılınca kimse dokunmazsa 2 dakikada yeniden uyur).
func (a *App) resumeLoop(ctx context.Context) {
	last := time.Now().Round(0)
	for sleepCtx(ctx, 5*time.Second) {
		now := time.Now().Round(0) // Round(0): duvar saati (tekdüze saat uykuda durabilir)
		if now.Sub(last) > 40*time.Second {
			log.Printf("uykudan uyanıldı (%v)", now.Sub(last).Round(time.Second))
			a.mu.Lock()
			c, on := a.hubc, a.wakeOnLocked()
			a.mu.Unlock()
			if c != nil {
				c.Redial()
			}
			if on {
				sysutil.KeepAwake(true)
				time.AfterFunc(5*time.Minute, func() { sysutil.KeepAwake(a.sessionCount() > 0) })
			}
		}
		last = now
	}
}
