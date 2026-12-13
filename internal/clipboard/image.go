package clipboard

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/png"
	"sync"
)

// Panodaki resim iki taraf arasında PNG olarak taşınır. Metin de varsa (ör. tablo
// programlarından kopyalanan hücreler) resim sayılmaz: metin gönderilir.

const (
	// MaxImage, taşınan resmin en büyük boyutu (PNG, bayt).
	MaxImage = 16 << 20
	// maxPixels: küçük bir PNG'nin açılınca belleği doldurmasını engeller.
	maxPixels = 50_000_000
)

var errImage = errors.New("resim okunamadı")

var imgCache struct {
	sync.Mutex
	ok   bool
	seq  uint64
	data []byte
	hash string
}

// Image, panodaki resmi PNG olarak ve özetiyle döner (resim yoksa ya da çok büyükse nil).
// Pano değişmedikçe önbellekten verilir.
func Image() (data []byte, hash string) {
	imgCache.Lock()
	defer imgCache.Unlock()
	seq := Seq()
	if imgCache.ok && imgCache.seq == seq {
		return imgCache.data, imgCache.hash
	}
	b, err := readImage()
	if err != nil {
		return nil, "" // pano meşgul: bir dahaki sefere yeniden okunur
	}
	if len(b) > MaxImage {
		b = nil
	}
	h := ""
	if b != nil {
		h = ImageHash(b)
	}
	imgCache.ok, imgCache.seq, imgCache.data, imgCache.hash = true, seq, b, h
	return b, h
}

// ImageHash, resmin kimliğidir (aynı resmin iki taraf arasında gidip gelmesini önler).
func ImageHash(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:12])
}

// WriteImage, PNG resmi panoya koyar. Veri karşı taraftan gelir: önce doğrulanır.
func WriteImage(data []byte) error {
	if len(data) == 0 || len(data) > MaxImage {
		return errImage
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxPixels/cfg.Height {
		return errImage
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return errImage
	}
	return writeImage(data, img)
}

// encodeDIB, resmi 24 bit DIB'e çevirir (saydam yerler beyaz olur: DIB okuyan programlar
// saydamlığı tanımaz). PNG biçimini tanıyanlar asıl resmi alır.
func encodeDIB(img image.Image) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	stride := (w*3 + 3) &^ 3
	out := make([]byte, 40+stride*h)
	le := binary.LittleEndian
	le.PutUint32(out[0:], 40)
	le.PutUint32(out[4:], uint32(w))
	le.PutUint32(out[8:], uint32(h))
	le.PutUint16(out[12:], 1)
	le.PutUint16(out[14:], 24)
	le.PutUint32(out[20:], uint32(stride*h))
	for y := 0; y < h; y++ {
		row := out[40+(h-1-y)*stride:]
		for x := 0; x < w; x++ {
			r, g, bl, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			bg := 0xffff - a
			row[x*3], row[x*3+1], row[x*3+2] = byte((bl+bg)>>8), byte((g+bg)>>8), byte((r+bg)>>8)
		}
	}
	return out
}

// decodeDIB, panodaki CF_DIB verisini (BITMAPINFO + piksel) çözer: 24 ve 32 bit.
func decodeDIB(d []byte) (image.Image, error) {
	if len(d) < 40 {
		return nil, errImage
	}
	le := binary.LittleEndian
	hdr := int(le.Uint32(d))
	w, h := int(int32(le.Uint32(d[4:]))), int(int32(le.Uint32(d[8:])))
	bpp, comp := int(le.Uint16(d[14:])), le.Uint32(d[16:])
	used := int(le.Uint32(d[32:]))
	topDown := h < 0
	if topDown {
		h = -h
	}
	if hdr < 40 || hdr > len(d) || w <= 0 || h <= 0 || w > maxPixels/h || (bpp != 24 && bpp != 32) || used < 0 || used > 256 {
		return nil, errImage
	}
	off := hdr + used*4
	ri, gi, bi := 2, 1, 0 // piksel içindeki bayt sırası
	switch comp {
	case 0:
	case 3: // BI_BITFIELDS: yalnızca bayt hizalı maskeler
		if bpp != 32 || len(d) < 52 {
			return nil, errImage
		}
		if hdr == 40 {
			off += 12
		}
		idx := func(m uint32) int {
			for i := range 4 {
				if m == 0xff<<(8*i) {
					return i
				}
			}
			return -1
		}
		ri, gi, bi = idx(le.Uint32(d[40:])), idx(le.Uint32(d[44:])), idx(le.Uint32(d[48:]))
		if ri < 0 || gi < 0 || bi < 0 {
			return nil, errImage
		}
	default:
		return nil, errImage
	}
	n := bpp / 8
	stride := (w*n + 3) &^ 3
	if off > len(d) || len(d)-off < stride*h {
		return nil, errImage
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := h - 1 - y
		if topDown {
			sy = y
		}
		src, dst := d[off+sy*stride:], img.Pix[y*img.Stride:]
		for x := 0; x < w; x++ {
			p, q := src[x*n:], dst[x*4:]
			q[0], q[1], q[2], q[3] = p[ri], p[gi], p[bi], 255
		}
	}
	return img, nil
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
