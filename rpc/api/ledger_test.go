package api

import (
	"errors"
	"testing"
	"time"

	"github.com/zenon-network/go-zenon/chain"
	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/chain/store"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/consensus"
	"github.com/zenon-network/go-zenon/zenon"
)

// stubMomentumStoreAtHeight satisfies store.Momentum by embedding a nil interface and
// overriding only GetMomentumByHeight, mirroring verifier's stubMomentumStore pattern.
type stubMomentumStoreAtHeight struct {
	store.Momentum
	momentum *nom.Momentum
}

func (s *stubMomentumStoreAtHeight) GetMomentumByHeight(uint64) (*nom.Momentum, error) {
	return s.momentum, nil
}

// stubChainWithMomentumStore satisfies chain.Chain by embedding a nil interface and overriding
// only GetFrontierMomentumStore.
type stubChainWithMomentumStore struct {
	chain.Chain
	store store.Momentum
}

func (c *stubChainWithMomentumStore) GetFrontierMomentumStore() store.Momentum {
	return c.store
}

func TestStateRootMomentumAtHeightRejectsPreActivation(t *testing.T) {
	momentum := &nom.Momentum{Height: 10, Version: nom.DynamicPlasmaMomentumVersion}
	l := &LedgerApi{
		chain: &stubChainWithMomentumStore{
			store: &stubMomentumStoreAtHeight{momentum: momentum},
		},
	}

	if _, err := l.stateRootMomentumAtHeight(10); err != ErrStateRootNotActivated {
		t.Fatalf("stateRootMomentumAtHeight(pre-activation) = %v, want ErrStateRootNotActivated", err)
	}
}

func TestStateRootMomentumAtHeightAcceptsActive(t *testing.T) {
	momentum := &nom.Momentum{Height: 10, Version: nom.StateRootMomentumVersion, Hash: types.NewHash([]byte("h"))}
	l := &LedgerApi{
		chain: &stubChainWithMomentumStore{
			store: &stubMomentumStoreAtHeight{momentum: momentum},
		},
	}

	got, err := l.stateRootMomentumAtHeight(10)
	if err != nil {
		t.Fatalf("stateRootMomentumAtHeight(active) unexpected error %v", err)
	}
	if got != momentum {
		t.Fatalf("stateRootMomentumAtHeight(active) = %v, want %v", got, momentum)
	}
}

func TestStateRootMomentumAtHeightRejectsZeroHeight(t *testing.T) {
	l := &LedgerApi{chain: &stubChainWithMomentumStore{}}

	if _, err := l.stateRootMomentumAtHeight(0); err != ErrHeightParamIsZero {
		t.Fatalf("stateRootMomentumAtHeight(0) = %v, want ErrHeightParamIsZero", err)
	}
}

func TestGetStateRootRejectsPreActivation(t *testing.T) {
	momentum := &nom.Momentum{Height: 10, Version: nom.DynamicPlasmaMomentumVersion}
	l := &LedgerApi{
		chain: &stubChainWithMomentumStore{
			store: &stubMomentumStoreAtHeight{momentum: momentum},
		},
	}

	if _, err := l.GetStateRoot(10); err != ErrStateRootNotActivated {
		t.Fatalf("GetStateRoot(pre-activation) = %v, want ErrStateRootNotActivated", err)
	}
}

func TestGetProofRejectsPreActivation(t *testing.T) {
	momentum := &nom.Momentum{Height: 10, Version: nom.DynamicPlasmaMomentumVersion}
	l := &LedgerApi{
		chain: &stubChainWithMomentumStore{
			store: &stubMomentumStoreAtHeight{momentum: momentum},
		},
	}

	if _, err := l.GetProof(10, []byte("key")); err != ErrStateRootNotActivated {
		t.Fatalf("GetProof(pre-activation) = %v, want ErrStateRootNotActivated", err)
	}
}

// stubMomentumStoreByHash satisfies store.Momentum by embedding a nil
// interface and overriding only GetMomentumByHash.
type stubMomentumStoreByHash struct {
	store.Momentum
	momentum *nom.Momentum
}

func (s *stubMomentumStoreByHash) GetMomentumByHash(types.Hash) (*nom.Momentum, error) {
	return s.momentum, nil
}

// stubConsensusSchedule satisfies consensus.Consensus by embedding a
// nil interface and overriding only StoredNextSchedule; any other call
// panics on the nil interface.
type stubConsensusSchedule struct {
	consensus.Consensus
	schedule *nom.ProducerSchedule
	err      error
	calls    []time.Time
}

func (c *stubConsensusSchedule) StoredNextSchedule(timestamp time.Time) (*nom.ProducerSchedule, error) {
	c.calls = append(c.calls, timestamp)
	return c.schedule, c.err
}

// stubZenonConsensus satisfies zenon.Zenon by embedding a nil interface
// and overriding only Consensus.
type stubZenonConsensus struct {
	zenon.Zenon
	consensus consensus.Consensus
}

func (z *stubZenonConsensus) Consensus() consensus.Consensus { return z.consensus }

func scheduleStubs(m *nom.Momentum, cs *stubConsensusSchedule) *LedgerApi {
	return &LedgerApi{
		chain: &stubChainWithMomentumStore{store: &stubMomentumStoreByHash{momentum: m}},
		z:     &stubZenonConsensus{consensus: cs},
	}
}

func testSchedule() *nom.ProducerSchedule {
	s := &nom.ProducerSchedule{Tick: 7}
	for i := 0; i < 30; i++ {
		s.Producers = append(s.Producers, types.Address{0x01, byte(i)})
	}
	return s
}

func TestGetProducerSchedule(t *testing.T) {
	schedule := testSchedule()
	m := &nom.Momentum{Version: nom.StateRootMomentumVersion, TimestampUnix: 1637755200 + 305*10, NextScheduleHash: schedule.Hash()}

	t.Run("unknown hash", func(t *testing.T) {
		cs := &stubConsensusSchedule{schedule: schedule}
		got, err := scheduleStubs(nil, cs).GetProducerSchedule(types.Hash{})
		if got != nil || err != nil {
			t.Errorf("got (%v, %v), want (nil, nil)", got, err)
		}
		if len(cs.calls) != 0 {
			t.Error("consensus was called for an unknown momentum")
		}
	})

	t.Run("version 2", func(t *testing.T) {
		cs := &stubConsensusSchedule{schedule: schedule}
		old := &nom.Momentum{Version: nom.DynamicPlasmaMomentumVersion}
		if _, err := scheduleStubs(old, cs).GetProducerSchedule(types.Hash{}); err != ErrScheduleNotCommitted {
			t.Errorf("error = %v, want ErrScheduleNotCommitted", err)
		}
		if len(cs.calls) != 0 {
			t.Error("consensus was called for a version-2 momentum")
		}
	})

	t.Run("matching schedule", func(t *testing.T) {
		cs := &stubConsensusSchedule{schedule: schedule}
		got, err := scheduleStubs(m, cs).GetProducerSchedule(types.Hash{})
		if err != nil {
			t.Fatal(err)
		}
		if got.Tick != schedule.Tick || len(got.Producers) != len(schedule.Producers) || got.Hash != m.NextScheduleHash || got.Hash != schedule.Hash() {
			t.Errorf("got %+v, want the stub schedule with the momentum's hash", got)
		}
		for i := range got.Producers {
			if got.Producers[i] != schedule.Producers[i] {
				t.Fatalf("producer %d differs", i)
			}
		}
		if len(cs.calls) != 1 || !cs.calls[0].Equal(time.Unix(int64(m.TimestampUnix), 0)) {
			t.Errorf("StoredNextSchedule calls = %v, want one at the momentum's timestamp", cs.calls)
		}
	})

	t.Run("other hash", func(t *testing.T) {
		other := &nom.ProducerSchedule{Tick: schedule.Tick + 1, Producers: schedule.Producers}
		cs := &stubConsensusSchedule{schedule: other}
		if _, err := scheduleStubs(m, cs).GetProducerSchedule(types.Hash{}); err != ErrScheduleMismatch {
			t.Errorf("error = %v, want ErrScheduleMismatch", err)
		}
	})

	t.Run("not stored", func(t *testing.T) {
		cs := &stubConsensusSchedule{err: consensus.ErrScheduleNotStored}
		if _, err := scheduleStubs(m, cs).GetProducerSchedule(types.Hash{}); !errors.Is(err, consensus.ErrScheduleNotStored) {
			t.Errorf("error = %v, want ErrScheduleNotStored", err)
		}
	})
}
