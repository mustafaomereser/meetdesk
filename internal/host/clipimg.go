package host

import (
	"context"
	"encoding/base64"
	"log"
	"sync"

	"remotedesk/internal/clipboard"
)

// Panodaki resim. Metinden farkı: büyük olduğu için kendiliğinden gönderilmez, yalnızca haber
// verilir ("cim"); izleyici isterse ("cimget") parça parça gider ("cimd"). İzleyiciden gelen
// resim de aynı parçalarla alınır, panoya konunca "cimok" ile bildirilir.

const cimChunk = 24 << 10

type clipImg struct {
	mu   sync.Mutex
	last string // en son gönderilen/alınan resmin özeti (yankıyı önler)
	busy bool   // gönderim sürüyor
	in   []byte // alınan parçalar
	want int
}

// offerImage, panoya yeni konan resmi izleyiciye haber verir.
func (s *session) offerImage(ctx context.Context) {
	b, hash := clipboard.Image()
	if b == nil {
		return
	}
	s.cim.mu.Lock()
	skip := hash == s.cim.last
	s.cim.last = hash
	s.cim.mu.Unlock()
	if !skip {
		s.c.WriteJSON(ctx, map[string]any{"t": "cim", "h": hash, "n": len(b)})
	}
}

// sendImage, panodaki resmi ister istemez akışın önünü kapatmadan parça parça gönderir.
func (s *session) sendImage(ctx context.Context) {
	if !s.allowed().Clipboard {
		s.c.WriteJSON(ctx, map[string]any{"t": "cimd", "err": "Karşı taraf pano paylaşımını kapatmış."})
		return
	}
	s.cim.mu.Lock()
	if s.cim.busy {
		s.cim.mu.Unlock()
		return
	}
	s.cim.busy = true
	s.cim.mu.Unlock()
	defer func() {
		s.cim.mu.Lock()
		s.cim.busy = false
		s.cim.mu.Unlock()
	}()
	b, hash := clipboard.Image()
	if b == nil {
		// Resim yok: metin varsa o gider (tarayıcıdaki "panoyu al" düğmesi ikisini de ister).
		if text, err := clipboard.Read(); err == nil && text != "" && len(text) <= maxClipBytes {
			s.c.WriteJSON(ctx, map[string]any{"t": "clip", "text": text})
			return
		}
		s.c.WriteJSON(ctx, map[string]any{"t": "cimd", "err": "Karşı bilgisayarın panosunda metin ya da resim yok."})
		return
	}
	for off := 0; off < len(b); off += cimChunk {
		end := min(off+cimChunk, len(b))
		if s.c.WriteJSON(ctx, map[string]any{"t": "cimd", "h": hash, "i": off, "n": len(b), "data": base64.StdEncoding.EncodeToString(b[off:end])}) != nil {
			return
		}
		if !sleepCtx(ctx, 4e6) { // ~6 MB/sn üst sınır: görüntü ve tuşlar araya girebilsin
			return
		}
	}
}

// recvImage, izleyiciden gelen resim parçasını ekler; tamamlanınca panoya koyar.
func (s *session) recvImage(ctx context.Context, m *message) {
	fail := func(msg string) {
		s.cim.in, s.cim.want = nil, 0
		s.c.WriteJSON(ctx, map[string]any{"t": "cimok", "err": msg})
	}
	if !s.allowed().Clipboard {
		fail("Karşı taraf pano paylaşımını kapatmış.")
		return
	}
	part, err := base64.StdEncoding.DecodeString(m.Data)
	if err != nil || len(part) == 0 || m.Size <= 0 || m.Size > clipboard.MaxImage {
		fail("Resim gönderilemedi (çok büyük olabilir).")
		return
	}
	if m.N == 0 {
		s.cim.in, s.cim.want = nil, int(m.Size)
	}
	if int(m.N) != len(s.cim.in) || int(m.Size) != s.cim.want || len(s.cim.in)+len(part) > s.cim.want {
		fail("Resim eksik geldi.")
		return
	}
	s.cim.in = append(s.cim.in, part...)
	if len(s.cim.in) < s.cim.want {
		return
	}
	b := s.cim.in
	s.cim.in, s.cim.want = nil, 0
	s.cim.mu.Lock()
	s.cim.last = clipboard.ImageHash(b)
	s.cim.mu.Unlock()
	if err := clipboard.WriteImage(b); err != nil {
		log.Printf("resim panoya konamadı: %v", err)
		fail("Resim karşı bilgisayarın panosuna konamadı.")
		return
	}
	log.Printf("%s: resim panoya kondu (%d KB)", s.name, len(b)>>10)
	s.c.WriteJSON(ctx, map[string]any{"t": "cimok"})
}
