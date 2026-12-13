//go:build windows

package capture

import (
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Program/pencere gizleme: kurala uyan pencereler bağlananlara giden görüntüde karartılır.
// Bu bilgisayarın ekranında hiçbir şey değişmez. Kural bir program (exe adı: bütün
// pencereleri), bir başlık parçası (başlığında o geçen pencereler, ör. "WhatsApp") ya da
// ikisi birlikte olabilir. Kurala uyan pencerenin sahip olduğu açılır pencereler (menüler,
// iletişim kutuları) de gizlenir. Gizlenen pencerenin üstünde başka bir pencere varsa o
// kısım normal görünür.

const HideSupported = true

var (
	dwmapi = windows.NewLazySystemDLL("dwmapi.dll")

	procEnumWindows              = user32.NewProc("EnumWindows")
	procEnumChildWindows         = user32.NewProc("EnumChildWindows")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsIconic                 = user32.NewProc("IsIconic")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowLongPtrW        = user32.NewProc("GetWindowLongPtrW")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procGetWindow                = user32.NewProc("GetWindow")
	procGetAncestor              = user32.NewProc("GetAncestor")
	procWindowFromPointCap       = user32.NewProc("WindowFromPoint")
	procGetForegroundWindowCap   = user32.NewProc("GetForegroundWindow")
	procDwmGetWindowAttribute    = dwmapi.NewProc("DwmGetWindowAttribute")
)

const (
	gwlExStyle        = -20
	wsExTopmost       = 0x8
	wsExTransparent   = 0x20
	wsExToolWindow    = 0x80
	wsExLayered       = 0x80000
	wsExNoActivate    = 0x8000000
	dwmaCloaked       = 14
	dwmaExtendedFrame = 9
	gwOwner           = 4
	gaRootOwner       = 3
)

var (
	hideMu    sync.Mutex
	hideRules []HideRule
	hideAny   atomic.Bool
	// blockRules: uzaktan tıklanamayan / yazılamayan programlar (karartılanlar ve yalnızca
	// "tıklanamasın" denenler).
	blockRules []HideRule
	blockAny   atomic.Bool
	hideOwn    atomic.Bool // bu uygulamanın kendi pencereleri (şifre, ayarlar) her zaman gizli
	ownPID     = windows.GetCurrentProcessId()
	exeCache   = map[uint32]string{}
	exeAt      time.Time
)

// SetHideOwn, bu uygulamanın kendi pencerelerinin (ana pencere, oturum paneli) bağlananlara
// karartılmış gitmesini açar. Saydam bindirme pencereleri (çizim, işaret, ad etiketi) hariç.
func SetHideOwn(on bool) { hideOwn.Store(on) }

// HideRule: Exe boş değilse yalnızca o program; Title boş değilse başlığında o geçen
// pencereler (büyük/küçük harf fark etmez).
type HideRule struct {
	Exe   string
	Title string
}

// SetHidden, gizleme kurallarını ayarlar.
func SetHidden(rules []HideRule) {
	hideMu.Lock()
	defer hideMu.Unlock()
	hideRules = hideRules[:0:0]
	for _, r := range rules {
		r.Exe = strings.ToLower(strings.TrimSpace(r.Exe))
		r.Title = strings.ToLower(strings.TrimSpace(r.Title))
		if r.Exe != "" || r.Title != "" {
			hideRules = append(hideRules, r)
		}
	}
	hideAny.Store(len(hideRules) > 0)
}

// SetBlocked, uzaktan tıklanamayan (ve öndeyken yazılamayan) programları ayarlar.
func SetBlocked(rules []HideRule) {
	hideMu.Lock()
	defer hideMu.Unlock()
	blockRules = blockRules[:0:0]
	for _, r := range rules {
		r.Exe = strings.ToLower(strings.TrimSpace(r.Exe))
		r.Title = strings.ToLower(strings.TrimSpace(r.Title))
		if r.Exe != "" || r.Title != "" {
			blockRules = append(blockRules, r)
		}
	}
	blockAny.Store(len(blockRules) > 0)
}

func blockedWindow(h uintptr) bool {
	if h == 0 || !blockAny.Load() {
		return false
	}
	if root, _, _ := procGetAncestor.Call(h, 2 /* GA_ROOT */); root != 0 {
		h = root
	}
	hideMu.Lock()
	defer hideMu.Unlock()
	return matchRules(h, blockRules)
}

// BlockedAt, masaüstündeki noktadaki pencere uzaktan tıklanamayan bir programın mı.
// useHidden: kişi gizlenen programları kullanabilir (yalnızca paylaşılan pencere sınırı geçerli).
func BlockedAt(x, y int, useHidden bool) bool {
	if on, b := shareBlockedAt(x, y); on && b {
		return true
	}
	if useHidden || !blockAny.Load() {
		return false
	}
	h, _, _ := procWindowFromPointCap.Call(uintptr(uint32(int32(x))) | uintptr(uint32(int32(y)))<<32)
	return blockedWindow(h)
}

// BlockedForeground, öndeki (klavyenin gittiği) pencere uzaktan yazılamayan bir programın mı.
func BlockedForeground(useHidden bool) bool {
	if on, b := shareBlockedForeground(); on && b {
		return true
	}
	if useHidden || !blockAny.Load() {
		return false
	}
	h, _, _ := procGetForegroundWindowCap.Call()
	return blockedWindow(h)
}

// ownWindow, pencere bu uygulamanın normal (bindirme olmayan) penceresi mi.
func ownWindow(hwnd uintptr) bool {
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid == ownPID && exStyle(hwnd)&(wsExLayered|wsExTransparent) == 0
}

func windowTitle(hwnd uintptr) string {
	var buf [256]uint16
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf[:n])
}

// matchLocked, pencere bir gizleme kuralına uyuyor mu. hideMu tutulurken çağrılır.
func matchLocked(hwnd uintptr) bool { return matchRules(hwnd, hideRules) }

func matchRules(hwnd uintptr, rules []HideRule) bool {
	e, pid := appExe(hwnd)
	if pid == ownPID {
		return false
	}
	title, loaded := "", false
	for _, r := range rules {
		if r.Exe != "" && r.Exe != e {
			continue
		}
		if r.Title == "" {
			return true
		}
		if !loaded {
			title, loaded = strings.ToLower(windowTitle(hwnd)), true
		}
		if strings.Contains(title, r.Title) {
			return true
		}
	}
	return false
}

// CleanTitle, başlıktaki okunmamış sayısını ("(3) WhatsApp") atar.
func CleanTitle(t string) string {
	t = strings.TrimSpace(t)
	if strings.HasPrefix(t, "(") {
		if i := strings.Index(t, ") "); i > 1 && i < 8 {
			t = strings.TrimSpace(t[i+2:])
		}
	}
	return t
}

// RunningApp, ekrandaki bir penceredir (gizleme listesinde seçmek için).
type RunningApp struct {
	Exe   string `json:"exe"`
	Title string `json:"title"`
	ID    uint64 `json:"id"` // pencere tanıtıcısı (yalnızca bu oturumda geçerli)
}

type rect struct{ x0, y0, x1, y1 int }

func (r rect) empty() bool { return r.x1 <= r.x0 || r.y1 <= r.y0 }

func (r rect) and(o rect) rect {
	return rect{max(r.x0, o.x0), max(r.y0, o.y0), min(r.x1, o.x1), min(r.y1, o.y1)}
}

// minus, r'den o'yu çıkarır (en çok 4 parça).
func (r rect) minus(o rect, out []rect) []rect {
	i := r.and(o)
	if i.empty() {
		return append(out, r)
	}
	if r.y0 < i.y0 {
		out = append(out, rect{r.x0, r.y0, r.x1, i.y0})
	}
	if i.y1 < r.y1 {
		out = append(out, rect{r.x0, i.y1, r.x1, r.y1})
	}
	if r.x0 < i.x0 {
		out = append(out, rect{r.x0, i.y0, i.x0, i.y1})
	}
	if i.x1 < r.x1 {
		out = append(out, rect{i.x1, i.y0, r.x1, i.y1})
	}
	return out
}

func sameRects(a, b []rect) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// exeOf, pencerenin programının küçük harf exe adını döner ("" bilinmiyorsa).
// hideMu tutulurken çağrılır.
func exeOf(hwnd uintptr) (string, uint32) {
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return "", 0
	}
	if time.Since(exeAt) > 30*time.Second { // PID'ler yeniden kullanılabilir
		clear(exeCache)
		exeAt = time.Now()
	}
	if e, ok := exeCache[pid]; ok {
		return e, pid
	}
	e := ""
	if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid); err == nil {
		buf := make([]uint16, 1024)
		n := uint32(len(buf))
		if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
			e = strings.ToLower(filepath.Base(windows.UTF16ToString(buf[:n])))
		}
		windows.CloseHandle(h)
	}
	exeCache[pid] = e
	return e, pid
}

// Mağaza (UWP) uygulamalarının penceresi ApplicationFrameHost'a aittir; asıl program
// içindeki alt pencerededir.
var (
	childPID  uint32
	childHost uint32
	childCB   = windows.NewCallback(func(hwnd, _ uintptr) uintptr {
		var pid uint32
		procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid != 0 && pid != childHost {
			childPID = pid
			return 0
		}
		return 1
	})
)

func appExe(hwnd uintptr) (string, uint32) {
	e, pid := exeOf(hwnd)
	if e != "applicationframehost.exe" {
		return e, pid
	}
	childPID, childHost = 0, pid
	procEnumChildWindows.Call(hwnd, childCB, 0)
	if childPID == 0 {
		return e, pid
	}
	var sub string
	if s, ok := exeCache[childPID]; ok {
		sub = s
	} else if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, childPID); err == nil {
		buf := make([]uint16, 1024)
		n := uint32(len(buf))
		if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
			sub = strings.ToLower(filepath.Base(windows.UTF16ToString(buf[:n])))
		}
		windows.CloseHandle(h)
		exeCache[childPID] = sub
	}
	if sub == "" {
		return e, pid
	}
	return sub, childPID
}

func cloaked(hwnd uintptr) bool {
	var v uint32
	r, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmaCloaked, uintptr(unsafe.Pointer(&v)), 4)
	return r == 0 && v != 0
}

func winRect(hwnd uintptr) rect {
	var r rectW
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return rect{int(r.Left), int(r.Top), int(r.Right), int(r.Bottom)}
}

// frameRect, pencerenin görünen sınırları (görünmez yeniden boyutlandırma kenarı hariç).
func frameRect(hwnd uintptr) rect {
	var r rectW
	if res, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmaExtendedFrame, uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r)); res == 0 {
		return rect{int(r.Left), int(r.Top), int(r.Right), int(r.Bottom)}
	}
	return winRect(hwnd)
}

func exStyle(hwnd uintptr) uintptr {
	idx := gwlExStyle
	v, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(idx))
	return v
}

// ---- pencereleri z sırasıyla (üstten alta) gez ----

var (
	walkFn func(hwnd uintptr) bool
	walkCB = windows.NewCallback(func(hwnd, _ uintptr) uintptr {
		if walkFn(hwnd) {
			return 1
		}
		return 0
	})
)

// Animasyonlar: Windows küçültme/geri açma, büyütme ve kapanma animasyonlarını pencerenin
// görüntüsünden ayrıca çizer; pencere o sırada "küçültülmüş" ya da yok görünür ve içerik
// karartmadan kaçardı. Gizlenen pencerelerin animasyonları kapatılır (DWM
// TRANSITIONS_FORCEDISABLED; pencere anında küçülür/açılır) ve görev çubuğu "göz at"
// önizlemesinden çıkarılır; görev çubuğu küçük resmi ve Alt+Tab'da canlı görüntü yerine
// simgesi gösterilir. Gizleme kalkınca hepsi eski hâline döner. Güvence olarak geçişlerde
// pencerenin son alanı kısa süre karartılır. Ekranın geri kalanına dokunulmaz.
// Animasyonlar kapalı olduğundan pencere anında gider; bu süreler yalnızca kare ile pencere
// durumunun okunması arasındaki çok kısa çakışmayı kapatır (uzun tutulunca pencere gittikten
// sonra karartma ekranda boşuna kalıyordu).
const (
	animIconic = 50 * time.Millisecond
	animMove   = 50 * time.Millisecond
	animGone   = 50 * time.Millisecond
)

type winState struct {
	hwnd     uintptr
	rect     rect
	iconic   bool
	own      bool      // bu uygulamanın penceresi
	trans    time.Time // küçültme / geri açma başladı
	anim     rect      // konum sıçramasında eski ∪ yeni
	animAt   time.Time
	lastSeen time.Time
}

var (
	winStates          = map[uintptr]*winState{}
	procClass          = user32.NewProc("GetClassNameW")
	procDwmSetWindowAt = dwmapi.NewProc("DwmSetWindowAttribute")
	procIsWindow       = user32.NewProc("IsWindow")
)

// setQuiet, pencerenin DWM animasyonlarını ve "göz at" önizlemesini kapatır/açar.
func setQuiet(hwnd uintptr, on bool) {
	v := int32(0)
	if on {
		v = 1
	}
	// FORCE_ICONIC_REPRESENTATION: görev çubuğu küçük resmi ve Alt+Tab'da canlı görüntü yerine simge.
	for _, attr := range []uintptr{3 /* TRANSITIONS_FORCEDISABLED */, 7 /* FORCE_ICONIC_REPRESENTATION */, 11 /* DISALLOW_PEEK */, 12 /* EXCLUDED_FROM_PEEK */} {
		procDwmSetWindowAt.Call(hwnd, attr, uintptr(unsafe.Pointer(&v)), 4)
	}
}

func union(a, b rect) rect {
	return rect{min(a.x0, b.x0), min(a.y0, b.y0), max(a.x1, b.x1), max(a.y1, b.y1)}
}

// hideSet, karartılacak alanlardır. Gizlenen programları görmeye yetkili izleyiciye (bkz.
// Capturer.ShowHidden) yalnızca own uygulanır: Meetdesk'in kendi pencereleri ve paylaşılan
// pencerenin dışı ona da kapalıdır.
type hideSet struct{ all, own []rect }

func (h hideSet) pick(showHidden bool) []rect {
	if showHidden {
		return h.own
	}
	return h.all
}

// Hiding, gizlenen program kuralı var mı.
func Hiding() bool { return hideAny.Load() }

// hiddenRects, d monitöründe karartılacak alanları (kareye göre koordinatlarla) döner.
func hiddenRects(d Display) hideSet {
	share := shareHwnd.Load()
	if share == 0 && !hideAny.Load() && !hideOwn.Load() {
		return hideSet{}
	}
	hideMu.Lock()
	defer hideMu.Unlock()
	disp := rect{d.X, d.Y, d.X + d.W, d.Y + d.H}
	now := time.Now()
	var occ, out []rect       // herkes için: örten pencereler, karartılacak alanlar
	var occOwn, outOwn []rect // gizlenenleri görebilen için
	if share != 0 {
		// Yalnızca bir pencere paylaşılıyor: geri kalan her yer karartılır (gizlenen
		// programlar pencerenin üstündeyse onlar da aşağıda ayrıca karartılır).
		out = shareMask(disp, share)
		outOwn = append(outOwn, out...)
	}
	walkFn = func(hwnd uintptr) bool {
		if v, _, _ := procIsWindowVisible.Call(hwnd); v == 0 {
			return true
		}
		if cloaked(hwnd) {
			return true
		}
		ic, _, _ := procIsIconic.Call(hwnd)
		iconic := ic != 0
		own := hideOwn.Load() && ownWindow(hwnd)
		hit := own || matchLocked(hwnd)
		if !hit {
			if o, _, _ := procGetAncestor.Call(hwnd, gaRootOwner); o != 0 && o != hwnd {
				hit = matchLocked(o)
			}
		}
		// Örten pencere: yalnızca opak, normal pencereler alttakini örter. Saydam/katmanlı pencereler
		// (bindirmeler, çizim katmanları) örtmüyor sayılır: gizlenen pencere görünmeye başlamasın.
		cover := func(list []rect) []rect {
			if iconic || exStyle(hwnd)&(wsExLayered|wsExTransparent) != 0 {
				return list
			}
			if r := frameRect(hwnd).and(disp); !r.empty() {
				list = append(list, r)
			}
			return list
		}
		if hit {
			add := func(rs ...rect) {
				out = append(out, rs...)
				if own {
					outOwn = append(outOwn, rs...)
				}
			}
			if !own {
				defer func() { occOwn = cover(occOwn) }() // yetkili izleyici bu pencereyi görür
			}
			st := winStates[hwnd]
			r := winRect(hwnd)
			if st == nil {
				st = &winState{hwnd: hwnd, rect: r, iconic: iconic, own: own}
				winStates[hwnd] = st
				setQuiet(hwnd, true)
			}
			st.lastSeen = now
			if iconic != st.iconic {
				st.trans = now // küçültme ya da geri açma animasyonu başladı
			}
			if !iconic && !st.iconic && r != st.rect {
				st.anim, st.animAt = union(st.rect, r), now
			}
			if !iconic {
				st.rect = r
			}
			st.iconic = iconic
			if now.Sub(st.trans) < animIconic {
				if a := st.rect.and(disp); !a.empty() {
					add(a) // animasyon kapalı olsa da güvence
				}
			}
			if now.Sub(st.animAt) < animMove {
				if a := st.anim.and(disp); !a.empty() {
					add(a)
				}
			}
			if iconic {
				return true
			}
			// Gölge/kenar dahil bütün pencere alanı; üstteki pencerelerin kapattığı kısım çıkarılır.
			r = r.and(disp)
			if r.empty() {
				return true
			}
			out = append(out, uncovered(r, occ)...)
			if own {
				outOwn = append(outOwn, uncovered(r, occOwn)...)
			}
			return true
		}
		occ, occOwn = cover(occ), cover(occOwn)
		return true
	}
	procEnumWindows.Call(walkCB, 0)
	walkFn = nil
	// Kapanan / gizlenen pencereler: kapanma animasyonu bitene kadar son alanı.
	for h, st := range winStates {
		if st.lastSeen.Equal(now) {
			continue
		}
		if now.Sub(st.lastSeen) < animGone {
			if !st.iconic {
				if a := st.rect.and(disp); !a.empty() {
					out = append(out, a)
					if st.own {
						outOwn = append(outOwn, a)
					}
				}
			}
			continue
		}
		if v, _, _ := procIsWindow.Call(h); v != 0 {
			setQuiet(h, false) // gizleme kalktı (pencere hâlâ var): animasyonları geri aç
		}
		delete(winStates, h)
	}
	for _, rs := range [][]rect{out, outOwn} {
		for i := range rs {
			rs[i].x0 -= d.X
			rs[i].x1 -= d.X
			rs[i].y0 -= d.Y
			rs[i].y1 -= d.Y
		}
	}
	return hideSet{all: out, own: outOwn}
}

// uncovered, r'nin üstteki pencerelerin (occ) kapatmadığı kısımlarıdır.
func uncovered(r rect, occ []rect) []rect {
	pieces := []rect{r}
	for _, o := range occ {
		var next []rect
		for _, p := range pieces {
			next = p.minus(o, next)
		}
		pieces = next
		if len(pieces) == 0 {
			return nil
		}
		if len(pieces) > 64 {
			return []rect{r} // çok parçalı: fazlasını karartmak, sızdırmaktan iyidir
		}
	}
	return pieces
}

// applyMask, alanları çizgili koyu bir desenle boyar.
func applyMask(f *Frame, rs []rect) {
	for _, r := range rs {
		r = r.and(rect{0, 0, f.W, f.H})
		for y := r.y0; y < r.y1; y++ {
			row := f.Pix[y*f.Stride:]
			for x := r.x0; x < r.x1; x++ {
				c := byte(0x1f)
				if (x+y)/14%2 == 0 {
					c = 0x27
				}
				i := x * 4
				row[i], row[i+1], row[i+2], row[i+3] = c, c, c+2, 255
			}
		}
	}
}

// Apps, ekrandaki pencereleri (program + başlık) döner (bu program hariç).
func Apps() []RunningApp {
	hideMu.Lock()
	defer hideMu.Unlock()
	seen := map[string]bool{}
	var out []RunningApp
	walkFn = func(hwnd uintptr) bool {
		if v, _, _ := procIsWindowVisible.Call(hwnd); v == 0 || cloaked(hwnd) {
			return true
		}
		if o, _, _ := procGetWindow.Call(hwnd, gwOwner); o != 0 {
			return true
		}
		if exStyle(hwnd)&(wsExToolWindow|wsExNoActivate) != 0 {
			return true
		}
		title := CleanTitle(windowTitle(hwnd))
		if title == "" {
			return true
		}
		e, pid := appExe(hwnd)
		k := e + "|" + title
		if e == "" || pid == ownPID || seen[k] || e == "explorer.exe" && title == "Program Manager" {
			return true
		}
		seen[k] = true
		out = append(out, RunningApp{Exe: e, Title: title, ID: uint64(hwnd)})
		return true
	}
	procEnumWindows.Call(walkCB, 0)
	walkFn = nil
	return out
}
