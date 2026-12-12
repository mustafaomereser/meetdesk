package capture

import (
	"sync/atomic"
	"time"
)

// Yakalama ölçümleri (yalnızca DXGI yolu): kare hızı düşerse nedeni günlükten okunabilsin.
// Windows'un yeni görüntü vermesini beklemek ile ekran kartından kopyalamayı beklemek ayrı
// sayılır; ilki oyunun/Windows'un, ikincisi kartın doluluğunun göstergesidir.
var statNew, statSame, statScreen, statWait, statCopy atomic.Int64

// Stats, önceki çağrıdan bu yana toplanan yakalama ölçümleri.
type Stats struct {
	New, Same int           // alınan yeni kare / ekran değişmediği için yinelenen kare
	Screen    int           // Windows'un bu sürede ürettiği görüntü sayısı (aradakiler dahil)
	Wait      time.Duration // yeni görüntü beklenen toplam süre
	Copy      time.Duration // karttan kopyalama için beklenen toplam süre
}

// TakeStats ölçümleri döner ve sıfırlar.
func TakeStats() Stats {
	return Stats{
		New: int(statNew.Swap(0)), Same: int(statSame.Swap(0)), Screen: int(statScreen.Swap(0)),
		Wait: time.Duration(statWait.Swap(0)), Copy: time.Duration(statCopy.Swap(0)),
	}
}
