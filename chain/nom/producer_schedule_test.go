package nom

import (
	"encoding/binary"
	"testing"

	"github.com/zenon-network/go-zenon/common/types"
)

func syntheticSchedule(tick uint64, count int) *ProducerSchedule {
	s := &ProducerSchedule{Tick: tick}
	for i := 0; i < count; i++ {
		var a types.Address
		a[19] = byte(i + 1)
		s.Producers = append(s.Producers, a)
	}
	return s
}

func TestProducerScheduleHash(t *testing.T) {
	s := syntheticSchedule(7, 30)

	preimage := make([]byte, 0, 608)
	preimage = binary.BigEndian.AppendUint64(preimage, 7)
	for _, p := range s.Producers {
		preimage = append(preimage, p[:]...)
	}
	if len(preimage) != 608 {
		t.Fatalf("preimage length = %d, want 608", len(preimage))
	}
	if got, want := s.Hash(), types.NewHash(preimage); got != want {
		t.Fatalf("Hash = %v, want %v", got, want)
	}
	const pinned = "e1ff340235295a72c01eec71b97c9b3799a167e313f47ee781f52db8f972c366"
	if got := s.Hash().String(); got != pinned {
		t.Fatalf("Hash = %s, want %s", got, pinned)
	}
}

func TestProducerScheduleHashSensitivity(t *testing.T) {
	base := syntheticSchedule(7, 30).Hash()

	otherTick := syntheticSchedule(8, 30)
	if otherTick.Hash() == base {
		t.Fatalf("hash ignores the tick")
	}
	swapped := syntheticSchedule(7, 30)
	swapped.Producers[0], swapped.Producers[1] = swapped.Producers[1], swapped.Producers[0]
	if swapped.Hash() == base {
		t.Fatalf("hash ignores slot order")
	}
	changed := syntheticSchedule(7, 30)
	changed.Producers[29][0] = 0x01
	if changed.Hash() == base {
		t.Fatalf("hash ignores an address change")
	}
}

func TestProducerScheduleHashRepeatedAddresses(t *testing.T) {
	three := syntheticSchedule(7, 3)
	repeated := &ProducerSchedule{Tick: 7}
	for i := 0; i < 30; i++ {
		repeated.Producers = append(repeated.Producers, three.Producers[i%3])
	}
	expanded := &ProducerSchedule{Tick: 7, Producers: append([]types.Address(nil), repeated.Producers...)}
	if repeated.Hash() != expanded.Hash() {
		t.Fatalf("hash differs for identical slot lists")
	}
	if repeated.Hash() == three.Hash() {
		t.Fatalf("a repeated schedule hashes as its 3 distinct entries")
	}
}
