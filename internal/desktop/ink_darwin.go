//go:build darwin

package desktop

import (
	"fmt"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/ebitengine/purego"
)

// Ekrana çizim katmanı, işaret dairesi ve engellenen tıklama halkası: her monitörde tıklamaları
// geçiren, saydam, her şeyin üstünde bir pencere; çizgiler Core Animation katmanları (CAShapeLayer).
//
// Not: macOS, sharingType=none olsa da bu pencereleri ekran yakalamaya katar (mac-test ile
// ölçüldü). İzleyiciler çizgiyi kendi ekranlarında zaten çiziyor; görüntüdeki kopya aynı yere düşer.
// Bu yüzden gizlilik perdesi (yerelde siyah, izleyicide görüntü) macOS'ta yapılamaz.

const (
	inkLaserLife = 1500 * time.Millisecond
	rippleLife   = 650 * time.Millisecond
	rippleSize   = 44
	pingLife     = 3 * time.Second
	pingBlink    = 700 * time.Millisecond
	pingSize     = 64
)

var (
	caOnce sync.Once
	caOK   bool

	cgPathCreateMutable    func() uintptr
	cgPathMoveToPoint      func(path, m uintptr, x, y float64)
	cgPathAddLineToPoint   func(path, m uintptr, x, y float64)
	cgPathAddEllipseInRect func(path, m uintptr, r cgRect)
	cgColorCreateSRGB      func(r, g, b, a float64) uintptr
	msgF32                 func(id, sel uintptr, f float32) uintptr
	msgSetSize             func(id, sel uintptr, s cgSize) uintptr
)

func loadCA() bool {
	caOnce.Do(func() {
		if msgSendAddr == 0 {
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/QuartzCore.framework/QuartzCore", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			log.Printf("çizim: QuartzCore yüklenemedi: %v", err)
			return
		}
		cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err != nil {
			return
		}
		for _, s := range []struct {
			fn   any
			name string
		}{
			{&cgPathCreateMutable, "CGPathCreateMutable"},
			{&cgPathMoveToPoint, "CGPathMoveToPoint"},
			{&cgPathAddLineToPoint, "CGPathAddLineToPoint"},
			{&cgPathAddEllipseInRect, "CGPathAddEllipseInRect"},
			{&cgColorCreateSRGB, "CGColorCreateSRGB"},
		} {
			p, err := purego.Dlsym(cg, s.name)
			if err != nil {
				log.Printf("çizim: %s yok", s.name)
				return
			}
			purego.RegisterFunc(s.fn, p)
		}
		purego.RegisterFunc(&msgF32, msgSendAddr)
		purego.RegisterFunc(&msgSetSize, msgSendAddr)
		loadCG()
		caOK = cgDisplayBounds != nil && cgMainDisplayID != nil
	})
	return caOK
}

// parseRGB: "#rrggbb" -> 0..1 (geçersizse uygulamanın kırmızısı).
func parseRGB(c string) (r, g, b float64) {
	if len(c) == 7 && c[0] == '#' {
		if v, err := strconv.ParseUint(c[1:], 16, 32); err == nil {
			return float64(v>>16&0xFF) / 255, float64(v>>8&0xFF) / 255, float64(v&0xFF) / 255
		}
	}
	return 0xEF / 255.0, 0x4B / 255.0, 0x3F / 255.0
}

func mainHeight() float64 { return cgDisplayBounds(cgMainDisplayID()).Size.H }

// overlayWindow: (x, y) sol üstü verilen (bizim koordinat: ana ekranın sol üstü) saydam,
// tıklama geçiren pencere ve kök katmanı (sol üst köşe 0,0). Ana iş parçacığında çağrılır.
func overlayWindow(x, y, w, h float64) (win, root uintptr) {
	r := cgRect{Origin: cgPoint{x, mainHeight() - y - h}, Size: cgSize{w, h}}
	win = msgInitWin(msgID(class("NSWindow"), sel("alloc")), sel("initWithContentRect:styleMask:backing:defer:"), r, 0, 2, false)
	if win == 0 {
		return 0, 0
	}
	msgBool(win, sel("setOpaque:"), false)
	msgID1(win, sel("setBackgroundColor:"), msgID(class("NSColor"), sel("clearColor")))
	msgInt(win, sel("setLevel:"), 1000) // OwnWindowAt bu seviyedeki kendi pencerelerimizi atlar
	msgBool(win, sel("setIgnoresMouseEvents:"), true)
	msgBool(win, sel("setHasShadow:"), false)
	msgBool(win, sel("setReleasedWhenClosed:"), false)
	msgInt(win, sel("setSharingType:"), 0)
	msgInt(win, sel("setCollectionBehavior:"), 1|16|256)
	view := msgID(win, sel("contentView"))
	msgBool(view, sel("setWantsLayer:"), true)
	root = msgID(view, sel("layer"))
	msgBool(root, sel("setGeometryFlipped:"), true)
	return win, root
}

// noAnim: katman değişiklikleri anında olsun (Core Animation'ın kendiliğinden 0,25 sn geçişi yok).
func noAnim(f func()) {
	ct := class("CATransaction")
	msgID(ct, sel("begin"))
	msgBool(ct, sel("setDisableActions:"), true)
	f()
	msgID(ct, sel("commit"))
}

func shapeLayer(root uintptr, color string, width float64, glow bool) uintptr {
	l := msgID(msgID(class("CAShapeLayer"), sel("alloc")), sel("init"))
	r, g, b := parseRGB(color)
	col := cgColorCreateSRGB(r, g, b, 1)
	msgID1(l, sel("setStrokeColor:"), col)
	msgID1(l, sel("setFillColor:"), 0)
	msgFloat(l, sel("setLineWidth:"), width)
	msgID1(l, sel("setLineCap:"), nsString("round"))
	msgID1(l, sel("setLineJoin:"), nsString("round"))
	if glow { // neon: aynı renkte parıltı
		msgID1(l, sel("setShadowColor:"), col)
		msgFloat(l, sel("setShadowRadius:"), 6)
		msgF32(l, sel("setShadowOpacity:"), 0.95)
		msgSetSize(l, sel("setShadowOffset:"), cgSize{})
	}
	cfRelease(col)
	msgID1(root, sel("addSublayer:"), l)
	msgID(l, sel("release")) // kök katman tutar
	return l
}

func setPath(l uintptr, build func(p uintptr)) {
	p := cgPathCreateMutable()
	build(p)
	msgID1(l, sel("setPath:"), p)
	cfRelease(p)
}

// ---- çizim ----

type inkScreen struct{ win, root uintptr }

type inkLine struct {
	layer uintptr
	laser bool
	pts   []cgPoint // monitörün sol üstüne göre
	done  bool
	ended time.Time
	upd   time.Time
}

var (
	inkScreens = map[string]*inkScreen{} // yalnızca ana iş parçacığında
	inkLines   = map[string]*inkLine{}
	inkTick    bool
)

func inkAdd(id string, laser bool, color string, width int, dx, dy, dw, dh int, pts []int, end bool) {
	if !mainReady || !loadCA() || dw <= 0 || dh <= 0 {
		return
	}
	add := make([]cgPoint, 0, len(pts)/2)
	for i := 0; i+1 < len(pts); i += 2 {
		add = append(add, cgPoint{float64(pts[i]*dw) / 10000, float64(pts[i+1]*dh) / 10000})
	}
	now := time.Now()
	onMain(func() {
		l := inkLines[id]
		if l == nil {
			key := fmt.Sprint(dx, dy, dw, dh)
			sc := inkScreens[key]
			if sc == nil {
				win, root := overlayWindow(float64(dx), float64(dy), float64(dw), float64(dh))
				if win == 0 {
					return
				}
				sc = &inkScreen{win, root}
				inkScreens[key] = sc
			}
			// Kalınlık izleyicinin ekranına göre (CSS pikseli); monitör genişliğine oranlanır.
			w := max(1, float64(width*dw)/1600)
			if laser {
				w = max(w, 3)
			}
			noAnim(func() {
				l = &inkLine{layer: shapeLayer(sc.root, color, w, laser), laser: laser}
			})
			inkLines[id] = l
			msgID1(sc.win, sel("orderFrontRegardless"), 0)
		}
		l.pts = append(l.pts, add...)
		l.upd = now
		if end {
			l.done, l.ended = true, now
		}
		noAnim(func() {
			setPath(l.layer, func(p uintptr) {
				for i, q := range l.pts {
					if i == 0 {
						cgPathMoveToPoint(p, 0, q.X, q.Y)
						if len(l.pts) == 1 { // tek nokta: yuvarlak uçlu kısa çizgi nokta gibi görünür
							cgPathAddLineToPoint(p, 0, q.X+0.1, q.Y)
						}
						continue
					}
					cgPathAddLineToPoint(p, 0, q.X, q.Y)
				}
			})
		})
		if laser && !inkTick {
			inkTick = true
			go inkFade()
		}
	})
}

// inkFade: biten lazer çizgileri söner; bağlantısı kopan kişinin yarım kalan lazeri 5 sn sonra gider.
func inkFade() {
	for {
		time.Sleep(50 * time.Millisecond)
		alive := make(chan bool, 1)
		onMain(func() {
			now, any := time.Now(), false
			noAnim(func() {
				for id, l := range inkLines {
					if !l.laser {
						continue
					}
					if (l.done && now.Sub(l.ended) > inkLaserLife) || now.Sub(l.upd) > 5*time.Second {
						removeLineLocked(id)
						continue
					}
					any = true
					if l.done {
						msgF32(l.layer, sel("setOpacity:"), float32(1-float64(now.Sub(l.ended))/float64(inkLaserLife)))
					}
				}
			})
			if !any {
				inkTick = false
			}
			alive <- any
		})
		select {
		case a := <-alive:
			if !a {
				return
			}
		case <-time.After(2 * time.Second): // ana iş parçacığı meşgul; yeniden dene
		}
	}
}

func removeLineLocked(id string) {
	if l := inkLines[id]; l != nil {
		msgID(l.layer, sel("removeFromSuperlayer"))
		delete(inkLines, id)
	}
	if len(inkLines) == 0 {
		for _, sc := range inkScreens {
			msgID1(sc.win, sel("orderOut:"), 0)
		}
	}
}

func inkRemove(id string) {
	onMain(func() { noAnim(func() { removeLineLocked(id) }) })
}

func inkClear() {
	onMain(func() {
		noAnim(func() {
			for id := range inkLines {
				removeLineLocked(id)
			}
		})
	})
}

// ---- halkalar: engellenen tıklama ve işaret ----

// ring: (x, y) merkezli kısa ömürlü halka. step, geçen orana (0..1) göre yarıçap oranı ve
// saydamlık verir.
func ring(x, y int, size float64, color string, width float64, life time.Duration, step func(t float64, d time.Duration) (scale, alpha float64)) {
	if !mainReady || !loadCA() {
		return
	}
	type rg struct{ win, layer uintptr }
	made := make(chan rg, 1)
	onMain(func() {
		win, root := overlayWindow(float64(x)-size/2, float64(y)-size/2, size, size)
		if win == 0 {
			made <- rg{}
			return
		}
		var l uintptr
		noAnim(func() { l = shapeLayer(root, color, width, false) })
		msgID1(win, sel("orderFrontRegardless"), 0)
		made <- rg{win, l}
	})
	var r rg
	select {
	case r = <-made:
	case <-time.After(time.Second):
		return
	}
	if r.win == 0 {
		return
	}
	go func() {
		start := time.Now()
		for {
			d := time.Since(start)
			t := min(1, float64(d)/float64(life))
			scale, alpha := step(t, d)
			done := t >= 1
			onMain(func() {
				if done {
					msgID1(r.win, sel("orderOut:"), 0)
					msgID(r.win, sel("release"))
					return
				}
				rad := max(1, (size/2-width)*scale)
				noAnim(func() {
					setPath(r.layer, func(p uintptr) {
						cgPathAddEllipseInRect(p, 0, cgRect{Origin: cgPoint{size/2 - rad, size/2 - rad}, Size: cgSize{2 * rad, 2 * rad}})
					})
					msgF32(r.layer, sel("setOpacity:"), float32(alpha))
				})
			})
			if done {
				return
			}
			time.Sleep(16 * time.Millisecond)
		}
	}()
}

// clickRipple: tıklanamayan bir yere uzaktan tıklanınca orada büyüyüp sönen kırmızı halka.
func clickRipple(x, y int) {
	ring(x, y, rippleSize, "#EF4B3F", 3, rippleLife, func(t float64, _ time.Duration) (float64, float64) {
		return 0.3 + 0.7*t, 0.9 * (1 - t)
	})
}

// ping: izleyicinin gösterdiği yer; önce yanıp söner, sonra durur, sonunda söner.
func ping(x, y int, color string) {
	ring(x, y, pingSize, color, 3, pingLife, func(t float64, d time.Duration) (float64, float64) {
		a := 1.0
		if d < pingBlink && (d/(110*time.Millisecond))%2 == 1 {
			a = 0.15
		}
		if rest := pingLife - d; rest < 400*time.Millisecond {
			a *= float64(rest) / float64(400*time.Millisecond)
		}
		return 1, a
	})
}

// setPrivacy: macOS'ta yapılamaz (perde ekran yakalamaya da girer; bkz. dosya başı).
func setPrivacy(on bool, onExit func()) bool { return !on }
