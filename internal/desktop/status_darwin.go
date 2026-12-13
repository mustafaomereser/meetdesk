//go:build darwin

package desktop

import (
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// Menü çubuğu simgesi (Windows'taki bildirim alanı simgesinin karşılığı): tıklayınca menü açılır,
// menü her açılışta Go tarafındaki fonksiyondan yeniden üretilir.

type MenuItem struct {
	Label    string // boş: ayraç
	Checked  bool
	Disabled bool
	Bold     bool
	OnClick  func()
}

var (
	stOnce     sync.Once
	stOK       bool
	stItem     uintptr
	stDelegate uintptr
	stMenuFn   func() []MenuItem
	stItems    []MenuItem // açık menüdeki öğeler (yalnızca ana iş parçacığında)
	stIcon     uintptr
	stBadge    bool
	stTip      string

	msgID2   func(id, sel, a, b uintptr) uintptr
	msgSetSz func(id, sel uintptr, s cgSize) uintptr
)

func loadStatus() bool {
	stOnce.Do(func() {
		if msgSendAddr == 0 {
			return
		}
		purego.RegisterFunc(&msgID2, msgSendAddr)
		purego.RegisterFunc(&msgSetSz, msgSendAddr)
		if msgID3 == nil { // web penceresi henüz açılmadıysa
			purego.RegisterFunc(&msgID3, msgSendAddr)
		}
		cls, err := objc.RegisterClass("RDStatusDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
			{Cmd: objc.RegisterName("menuNeedsUpdate:"), Fn: stMenuNeedsUpdate},
			{Cmd: objc.RegisterName("rdStatusClick:"), Fn: stClick},
		})
		if err != nil {
			return
		}
		stDelegate = msgID(msgID(uintptr(cls), sel("alloc")), sel("init"))
		stOK = stDelegate != 0
	})
	return stOK
}

// StatusItem, menü çubuğuna simgeyi koyar. AppKit yoksa false döner.
func StatusItem(icon []byte, tooltip string, menu func() []MenuItem) bool {
	select {
	case <-mainReadyCh:
	case <-time.After(5 * time.Second):
		return false
	}
	res := make(chan bool, 1)
	onMain(func() {
		if stItem != 0 || !loadStatus() {
			res <- stItem != 0
			return
		}
		stMenuFn, stTip = menu, tooltip
		bar := msgID(class("NSStatusBar"), sel("systemStatusBar"))
		it := msgFloat(bar, sel("statusItemWithLength:"), -1) // NSVariableStatusItemLength
		if it == 0 {
			res <- false
			return
		}
		msgID(it, sel("retain"))
		if len(icon) > 0 {
			data := msgID2(class("NSData"), sel("dataWithBytes:length:"), uintptr(unsafe.Pointer(&icon[0])), uintptr(len(icon)))
			runtime.KeepAlive(icon)
			if img := msgID1(msgID(class("NSImage"), sel("alloc")), sel("initWithData:"), data); img != 0 {
				msgSetSz(img, sel("setSize:"), cgSize{18, 18})
				stIcon = img
			}
		}
		m := msgID1(msgID(class("NSMenu"), sel("alloc")), sel("initWithTitle:"), nsString("Meetdesk"))
		msgBool(m, sel("setAutoenablesItems:"), false)
		msgID1(m, sel("setDelegate:"), stDelegate)
		msgID1(it, sel("setMenu:"), m)
		stItem = it
		stRefreshButton()
		res <- true
	})
	select {
	case ok := <-res:
		return ok
	case <-time.After(5 * time.Second):
		return false
	}
}

// stRefreshButton: simge, ipucu ve dikkat noktası (ana iş parçacığında).
func stRefreshButton() {
	if stItem == 0 {
		return
	}
	b := msgID(stItem, sel("button"))
	if b == 0 {
		return
	}
	if stIcon != 0 {
		msgID1(b, sel("setImage:"), stIcon)
		msgInt(b, sel("setImagePosition:"), 2) // NSImageLeft: dikkat noktası simgenin sağında
	}
	title := ""
	if stBadge {
		title = "●"
	}
	if stBadge {
		red := msgID(class("NSColor"), sel("systemRedColor"))
		attrs := msgID2(class("NSDictionary"), sel("dictionaryWithObject:forKey:"), red, nsString("NSColor"))
		s := msgID2(msgID(class("NSAttributedString"), sel("alloc")), sel("initWithString:attributes:"), nsString(title), attrs)
		msgID1(b, sel("setAttributedTitle:"), s)
	} else {
		msgID1(b, sel("setTitle:"), nsString(title))
	}
	msgID1(b, sel("setToolTip:"), nsString(stTip))
}

func stMenuNeedsUpdate(self objc.ID, _ objc.SEL, menu objc.ID) {
	m := uintptr(menu)
	msgID(m, sel("removeAllItems"))
	stItems = nil
	if stMenuFn != nil {
		stItems = stMenuFn()
	}
	for i, it := range stItems {
		if it.Label == "" {
			msgID1(m, sel("addItem:"), msgID(class("NSMenuItem"), sel("separatorItem")))
			continue
		}
		mi := msgID3(msgID(class("NSMenuItem"), sel("alloc")), sel("initWithTitle:action:keyEquivalent:"),
			nsString(it.Label), sel("rdStatusClick:"), nsString(""))
		msgID1(mi, sel("setTarget:"), stDelegate)
		msgInt(mi, sel("setTag:"), i)
		if it.Checked {
			msgInt(mi, sel("setState:"), 1)
		}
		msgBool(mi, sel("setEnabled:"), !it.Disabled && it.OnClick != nil)
		if it.Bold {
			font := msgFloat(class("NSFont"), sel("boldSystemFontOfSize:"), 13)
			attrs := msgID2(class("NSDictionary"), sel("dictionaryWithObject:forKey:"), font, nsString("NSFont"))
			s := msgID2(msgID(class("NSAttributedString"), sel("alloc")), sel("initWithString:attributes:"), nsString(it.Label), attrs)
			msgID1(mi, sel("setAttributedTitle:"), s)
		}
		msgID1(m, sel("addItem:"), mi)
		msgID(mi, sel("release"))
	}
}

func stClick(self objc.ID, _ objc.SEL, sender objc.ID) {
	i := int(msgID(uintptr(sender), sel("tag")))
	if i >= 0 && i < len(stItems) && stItems[i].OnClick != nil {
		go stItems[i].OnClick()
	}
}

func SetStatusTooltip(s string) {
	onMain(func() {
		stTip = s
		stRefreshButton()
	})
}

func SetStatusBadge(on bool) {
	onMain(func() {
		if stBadge == on {
			return
		}
		stBadge = on
		stRefreshButton()
	})
}

func RemoveStatusItem() {
	onMain(func() {
		if stItem == 0 {
			return
		}
		msgID1(msgID(class("NSStatusBar"), sel("systemStatusBar")), sel("removeStatusItem:"), stItem)
		msgID(stItem, sel("release"))
		stItem = 0
	})
}

// StatusOn: menü çubuğu simgesi var mı (ana pencere kapanınca Dock simgesi gizlenir).
func StatusOn() bool { return stItem != 0 }
