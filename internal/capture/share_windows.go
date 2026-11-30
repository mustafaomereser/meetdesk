//go:build windows

package capture

import "sync/atomic"

// Yalnızca bir pencereyi paylaşma: bağlananlar o pencereyi (ve açtığı menü / iletişim
// kutularını) görür, ekranın geri kalanı karartılır. Tıklama yalnızca o pencerenin üstünde,
// klavye yalnızca o pencere öndeyken işler. Pencere küçültülür ya da kapanırsa ekranın tamamı
// karartılır.

const ShareSupported = true

var shareHwnd atomic.Uintptr

// SetShareWindow, paylaşılan pencereyi ayarlar (0: kapalı, bütün ekran).
func SetShareWindow(hwnd uintptr) { shareHwnd.Store(hwnd) }

// ShareWindow, paylaşılan pencere (0: yok).
func ShareWindow() uintptr { return shareHwnd.Load() }

// ShareAlive, paylaşılan pencere hâlâ var mı.
func ShareAlive() bool {
	h := shareHwnd.Load()
	if h == 0 {
		return false
	}
	v, _, _ := procIsWindow.Call(h)
	return v != 0
}

// inShare, pencere paylaşılan pencereye mi ait (kendisi, alt penceresi ya da açtığı menü /
// iletişim kutusu).
func inShare(hwnd, target uintptr) bool {
	if hwnd == 0 {
		return false
	}
	if hwnd == target {
		return true
	}
	root, _, _ := procGetAncestor.Call(hwnd, 2 /* GA_ROOT */)
	if root == target {
		return true
	}
	if root == 0 {
		root = hwnd
	}
	o, _, _ := procGetAncestor.Call(root, gaRootOwner)
	return o == target
}

// ShareDisplayIndex, paylaşılan pencerenin bulunduğu monitörün listedeki sırası (-1: yok).
func ShareDisplayIndex(ds []Display) int {
	h := shareHwnd.Load()
	if h == 0 {
		return -1
	}
	r := frameRect(h)
	cx, cy := (r.x0+r.x1)/2, (r.y0+r.y1)/2
	for i, d := range ds {
		if cx >= d.X && cx < d.X+d.W && cy >= d.Y && cy < d.Y+d.H {
			return i
		}
	}
	// Ortası hiçbir monitörde değil (ekran dışına taşmış): en çok kesişen.
	best, area := -1, 0
	for i, d := range ds {
		a := r.and(rect{d.X, d.Y, d.X + d.W, d.Y + d.H})
		if !a.empty() && (a.x1-a.x0)*(a.y1-a.y0) > area {
			best, area = i, (a.x1-a.x0)*(a.y1-a.y0)
		}
	}
	return best
}

// shareBlockedAt / shareBlockedForeground: paylaşım açıkken pencere dışı engellenir.
func shareBlockedAt(x, y int) (on, blocked bool) {
	t := shareHwnd.Load()
	if t == 0 {
		return false, false
	}
	h, _, _ := procWindowFromPointCap.Call(uintptr(uint32(int32(x))) | uintptr(uint32(int32(y)))<<32)
	return true, !inShare(h, t)
}

func shareBlockedForeground() (on, blocked bool) {
	t := shareHwnd.Load()
	if t == 0 {
		return false, false
	}
	h, _, _ := procGetForegroundWindowCap.Call()
	return true, !inShare(h, t)
}

// shareMask, paylaşım açıkken karartılacak alanlar (masaüstü koordinatları): monitörün
// paylaşılan pencereye ait görünen kısımları dışındaki her yer. hideMu tutulurken çağrılır.
func shareMask(disp rect, target uintptr) []rect {
	if v, _, _ := procIsWindow.Call(target); v == 0 {
		return []rect{disp}
	}
	if ic, _, _ := procIsIconic.Call(target); ic != 0 {
		return []rect{disp}
	}
	var occ, vis []rect
	walkFn = func(hwnd uintptr) bool {
		if v, _, _ := procIsWindowVisible.Call(hwnd); v == 0 || cloaked(hwnd) {
			return true
		}
		if ic, _, _ := procIsIconic.Call(hwnd); ic != 0 {
			return true
		}
		ex := exStyle(hwnd)
		if inShare(hwnd, target) {
			r := frameRect(hwnd).and(disp)
			if r.empty() {
				return true
			}
			pieces := []rect{r}
			for _, o := range occ {
				var next []rect
				for _, p := range pieces {
					next = p.minus(o, next)
				}
				pieces = next
				if len(pieces) == 0 || len(pieces) > 64 {
					break
				}
			}
			if len(pieces) <= 64 {
				vis = append(vis, pieces...)
			}
			// Paylaşılan pencere alttaki pencereleri de örter.
			occ = append(occ, r)
			return true
		}
		// Saydam bindirmeler (çizim katmanı, ad etiketi) örtmez; diğer pencereler paylaşılan
		// pencerenin üstündeyse o kısım karartılır.
		if ex&(wsExLayered|wsExTransparent) == 0 {
			if r := frameRect(hwnd).and(disp); !r.empty() {
				occ = append(occ, r)
			}
		}
		return true
	}
	procEnumWindows.Call(walkCB, 0)
	walkFn = nil
	mask := []rect{disp}
	for _, v := range vis {
		var next []rect
		for _, m := range mask {
			next = m.minus(v, next)
		}
		mask = next
		if len(mask) > 256 {
			return []rect{disp} // çok parçalı: hepsini karartmak sızdırmaktan iyidir
		}
	}
	return mask
}

// ShareWindowTitle, paylaşılan pencerenin başlığı.
func ShareWindowTitle() string {
	h := shareHwnd.Load()
	if h == 0 {
		return ""
	}
	return CleanTitle(windowTitle(h))
}
