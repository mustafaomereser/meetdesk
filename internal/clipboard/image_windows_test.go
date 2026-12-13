package clipboard

import (
	"bytes"
	"image/png"
	"os"
	"os/exec"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestImageRoundTrip, gerçek panoyu kullanır ama kullanıcının panosuna dokunmaz: ayrı bir
// süreçte, kendi panosu olan boş bir pencere istasyonunda çalışır.
func TestImageRoundTrip(t *testing.T) {
	if os.Getenv("CLIP_CHILD") == "" {
		c := exec.Command(os.Args[0], "-test.run=^TestImageRoundTrip$", "-test.v")
		c.Env = append(os.Environ(), "CLIP_CHILD=1")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	h, _, err := user32.NewProc("CreateWindowStationW").Call(0, 0, 0x37f, 0)
	if h == 0 {
		t.Fatalf("pencere istasyonu: %v", err)
	}
	if r, _, err := user32.NewProc("SetProcessWindowStation").Call(h); r == 0 {
		t.Fatalf("istasyona geçilemedi: %v", err)
	}
	cur, _, _ := user32.NewProc("GetProcessWindowStation").Call()
	var name [128]uint16
	const uoiName = 2
	user32.NewProc("GetUserObjectInformationW").Call(cur, uoiName, uintptr(unsafe.Pointer(&name[0])), 256, 0)
	if n := windows.UTF16ToString(name[:]); n == "" || n == "WinSta0" {
		t.Fatalf("kullanıcının panosundan ayrılamadı: %q", n)
	}
	m := sample(123, 45)
	var buf bytes.Buffer
	png.Encode(&buf, m)
	if err := WriteImage(buf.Bytes()); err != nil {
		t.Fatal(err)
	}
	b, hash := Image()
	if !bytes.Equal(b, buf.Bytes()) || hash != ImageHash(buf.Bytes()) {
		t.Fatal("PNG aynı dönmedi (yankı önleme buna dayanır)")
	}
	if !has(cfDIB) || !has(2) {
		t.Fatal("klasik programlar için DIB/bitmap yok")
	}
	// Yalnızca bitmap koyan program (ör. ekran alıntısı).
	dib := globalCopy(encodeDIB(m))
	if !open() {
		t.Fatal(errBusy)
	}
	procEmptyClipboard.Call()
	procSetClipboardData.Call(cfDIB, dib)
	procCloseClipboard.Call()
	b, _ = Image()
	got, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	same(t, m, got)
	// Metin varsa resim sayılmaz.
	if err := Write("merhaba"); err != nil {
		t.Fatal(err)
	}
	if b, _ := Image(); b != nil {
		t.Fatal("metin varken resim döndü")
	}
}
