package nom

import (
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
)

// ProducerSchedule is the producer of every slot of one election tick,
// in slot order: Producers[i] produces in slot i. With fewer active
// pillars than slots, addresses repeat.
type ProducerSchedule struct {
	Tick      uint64          `json:"tick"`
	Producers []types.Address `json:"producers"`
}

// Hash returns SHA3-256 over Tick as a big-endian uint64 followed by
// the 20 raw bytes of each producer in slot order. With 30 producers
// the preimage is 608 bytes. It does not check the producer count.
func (s *ProducerSchedule) Hash() types.Hash {
	parts := make([][]byte, 0, len(s.Producers)+1)
	parts = append(parts, common.Uint64ToBytes(s.Tick))
	for _, p := range s.Producers {
		parts = append(parts, p.Bytes())
	}
	return types.NewHash(common.JoinBytes(parts...))
}
