package light

import (
	"errors"
	"testing"
)

// TestVerifyFinalRejectsNonIncreasingTimestamps checks that a linked
// header whose timestamp is not later than its parent's is rejected.
func TestVerifyFinalRejectsNonIncreasingTimestamps(t *testing.T) {
	const T = 1000
	s := selectedSchedule(t, T, 30, 1)
	schedules := map[uint64]*TrustedSchedule{T: trust(t, s)}
	next := hashOf("next", 1)

	for name, slot := range map[string]uint64{"equal": 5, "earlier": 4} {
		c := newChain(hashOf("parent", 0), 0)
		c.addScheduled(T, 5, s, next, nil)
		c.addScheduled(T, slot, s, next, nil)
		if _, err := VerifyFinal(testParams, schedules, c.out); !errors.Is(err, ErrNotLinked) {
			t.Errorf("%s timestamp: %v, want ErrNotLinked", name, err)
		}
	}
}

// TestVerifyFinalIgnoresHeadersAfterUnscheduledTick checks that headers
// past the first tick without a trusted schedule are neither checked
// nor counted, even when a later tick has a trusted schedule.
func TestVerifyFinalIgnoresHeadersAfterUnscheduledTick(t *testing.T) {
	const T = 1000
	s0 := selectedSchedule(t, T, 30, 1)
	s2 := selectedSchedule(t, T+2, 30, 3)
	schedules := map[uint64]*TrustedSchedule{T: trust(t, s0), T + 2: trust(t, s2)}
	next := hashOf("next", 1)

	c := newChain(hashOf("parent", 0), 0)
	c.addTick(T, 10, 19, s0, next)
	c.add(T+1, 0, vectorKey(0), next, nil)
	c.add(T+2, 0, vectorKey(1000), next, nil)
	if _, err := VerifyFinal(testParams, schedules, c.out); !errors.Is(err, ErrNotFinal) {
		t.Errorf("run past an unscheduled tick: %v, want ErrNotFinal", err)
	}
}

// TestCheckpointHeaderMatchesTrustedHash checks that both the header's
// Hash field and the hash of its contents must equal the trusted hash.
func TestCheckpointHeaderMatchesTrustedHash(t *testing.T) {
	const T = 1000
	s := selectedSchedule(t, T, 30, 1)
	c := newChain(hashOf("parent", 0), 0)
	h := c.addScheduled(T, 5, s, hashOf("next", 1), nil)

	if _, _, err := Checkpoint(testParams, h.Hash, h); err != nil {
		t.Fatalf("untouched header: %v", err)
	}

	changed := *h
	changed.ChangesHash = hashOf("other", 1)
	if _, _, err := Checkpoint(testParams, h.Hash, &changed); !errors.Is(err, ErrHeaderHash) {
		t.Errorf("changed contents under the trusted Hash field: %v, want ErrHeaderHash", err)
	}

	relabelled := *h
	relabelled.Hash = hashOf("other", 2)
	if _, _, err := Checkpoint(testParams, h.Hash, &relabelled); !errors.Is(err, ErrHeaderHash) {
		t.Errorf("another Hash field over the trusted contents: %v, want ErrHeaderHash", err)
	}
}
