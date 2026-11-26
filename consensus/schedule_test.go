package consensus

import (
	"testing"

	"github.com/zenon-network/go-zenon/common/types"
)

func testProducers(count int) []types.Address {
	producers := make([]types.Address, count)
	for i := range producers {
		producers[i][19] = byte(i + 1)
	}
	return producers
}

func TestScheduleOf(t *testing.T) {
	const nodeCount = 30
	producers := testProducers(nodeCount)
	schedule, err := scheduleOf(9, producers, nodeCount)
	if err != nil {
		t.Fatal(err)
	}
	if schedule.Tick != 9 || len(schedule.Producers) != nodeCount {
		t.Fatalf("schedule = tick %d with %d producers", schedule.Tick, len(schedule.Producers))
	}
	for i := range producers {
		if schedule.Producers[i] != producers[i] {
			t.Fatalf("slot %d = %v, want %v", i, schedule.Producers[i], producers[i])
		}
	}

	before := schedule.Hash()
	producers[0][0] = 0xff
	if schedule.Hash() != before {
		t.Fatalf("mutating the input changed the schedule")
	}
}

func TestScheduleOfRejectsWrongCount(t *testing.T) {
	for _, count := range []int{29, 31} {
		if _, err := scheduleOf(9, testProducers(count), 30); err == nil {
			t.Fatalf("scheduleOf accepted %d producers for 30 nodes", count)
		}
	}
}
