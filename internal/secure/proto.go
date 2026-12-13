// Package secure, kilit ekranını ve yönetici onayını (UAC) uzaktan görüp kullanabilmek için isteğe
// bağlı Windows servisidir. Windows bu ekranları ayrı, korumalı bir masaüstünde açar; normal bir
// uygulama orayı göremez ve oraya tuş gönderemez.
//
// Parçalar:
//   - servis (LocalSystem): yalnızca kuran kullanıcının açabildiği bir boru dinler, isteyen
//     uygulamanın oturumunda yardımcıyı başlatır. Başka işi yoktur.
//   - yardımcı (LocalSystem, kullanıcının oturumunda): görüntüyü alır, tuş ve fareyi uygular.
//     Yalnızca korumalı masaüstü açıkken çalışır: normal masaüstünde her isteği geri çevirir.
//   - istemci: Meetdesk'in kendisi.
//
// Güvenlik: servisin dosyası Program Files altında durur (yalnızca yönetici değiştirebilir).
// Borular ağa kapalıdır ve yalnızca kuran kullanıcıya açıktır. Kuran kullanıcının hesabıyla çalışan
// başka bir program da boruyu açabilir; bu yüzden servis varsayılan olarak kurulu değildir.
package secure

import (
	"encoding/binary"
	"errors"
	"io"
)

const (
	opGrab  = 1 // yük: x, y, w, h (int32)
	opInput = 2 // yük: n * inputSize

	stNew  = 0 // yeni kare: w, h (uint32) + BGRA
	stSame = 1 // ekran değişmedi / girdi uygulandı
	stOff  = 2 // korumalı masaüstü açık değil
	stErr  = 3

	inputSize = 40 // Windows INPUT (64 bit)
	maxInputs = 64
	maxSide   = 16384
)

// serviceVersion, servis ya da yardımcı değişince artırılır; kurulu olan eskiyse Ayarlar'da
// "Güncelle" çıkar (servis, kurulurken kopyalanan exe'den çalışır).
const serviceVersion = 2

var errProto = errors.New("geçersiz yanıt")

// Status, servisin durumudur.
type Status struct {
	Supported bool `json:"supported"`
	Installed bool `json:"installed"`
	Running   bool `json:"running"`
	Outdated  bool `json:"outdated"` // servis eski: uygulama güncellenince kendisi güncellenmez
}

func writeReq(w io.Writer, op byte, payload []byte) error {
	b := make([]byte, 5, 5+len(payload))
	b[0] = op
	binary.LittleEndian.PutUint32(b[1:], uint32(len(payload)))
	_, err := w.Write(append(b, payload...))
	return err
}

// readReq, bir isteği okur; boyutu beklenenden farklı olan istek bağlantıyı bitirir.
func readReq(r io.Reader) (op byte, payload []byte, err error) {
	var h [5]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	op = h[0]
	n := binary.LittleEndian.Uint32(h[1:])
	ok := op == opGrab && n == 16 || op == opInput && n > 0 && n%inputSize == 0 && n <= maxInputs*inputSize
	if !ok {
		return 0, nil, errProto
	}
	payload = make([]byte, n)
	_, err = io.ReadFull(r, payload)
	return
}

func grabPayload(x, y, w, h int) []byte {
	b := make([]byte, 16)
	for i, v := range []int{x, y, w, h} {
		binary.LittleEndian.PutUint32(b[i*4:], uint32(int32(v)))
	}
	return b
}

func parseGrab(b []byte) (v [4]int) {
	for i := range v {
		v[i] = int(int32(binary.LittleEndian.Uint32(b[i*4:])))
	}
	return
}

func writeFrame(w io.Writer, width, height int, pix []byte) error {
	h := make([]byte, 9)
	h[0] = stNew
	binary.LittleEndian.PutUint32(h[1:], uint32(width))
	binary.LittleEndian.PutUint32(h[5:], uint32(height))
	if _, err := w.Write(h); err != nil {
		return err
	}
	_, err := w.Write(pix[:width*height*4])
	return err
}

// readReply, yanıtı okur; yeni kare dst'ye yazılır (boyutu istenenle aynı olmalı).
func readReply(r io.Reader, dst []byte, w, h int) (byte, error) {
	var st [1]byte
	if _, err := io.ReadFull(r, st[:]); err != nil {
		return stErr, err
	}
	if st[0] != stNew {
		return st[0], nil
	}
	var d [8]byte
	if _, err := io.ReadFull(r, d[:]); err != nil {
		return stErr, err
	}
	if int(binary.LittleEndian.Uint32(d[:])) != w || int(binary.LittleEndian.Uint32(d[4:])) != h || w <= 0 || h <= 0 || w > maxSide || h > maxSide || len(dst) < w*h*4 {
		return stErr, errProto
	}
	_, err := io.ReadFull(r, dst[:w*h*4])
	return stNew, err
}
