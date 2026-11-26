package light

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/consensus"
)

// worstFirstSlotsHeight is a proof height whose 3-pillar
// SelectProducers schedule gives slots 0 to 9 to one producer.
// worstLastSlotsHeight is one whose schedule gives slots 20 to 29 to
// one producer. Each holds for about one proof height in 10^7, so both
// were found once by a search over proof heights.
// TestLag_ThreeProducers asserts each confinement.
const (
	worstFirstSlotsHeight = uint64(2873485)
	worstLastSlotsHeight  = uint64(9787172)
)

// testParams are the chain constants of the vectors.
var testParams = Params{ChainIdentifier: 1, GenesisUnix: 1637755200, BlockTime: 10, NodeCount: 30}

// vectorKey returns the deterministic signing key number i.
func vectorKey(i int) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(types.NewHash([]byte(fmt.Sprintf("light-vector-key-%d", i))).Bytes())
}

// vectorAddress returns the address of vectorKey(i).
func vectorAddress(i int) types.Address {
	return types.PubKeyToAddress(vectorKey(i).Public().(ed25519.PublicKey))
}

var keysByAddress = func() map[types.Address]ed25519.PrivateKey {
	m := make(map[types.Address]ed25519.PrivateKey)
	for i := 0; i < 60; i++ {
		m[vectorAddress(i)] = vectorKey(i)
	}
	m[vectorAddress(1000)] = vectorKey(1000)
	return m
}()

// selectedSchedule returns the schedule SelectProducers emits for the
// given tick, pillar count and proof height.
func selectedSchedule(t *testing.T, tick uint64, pillars int, proofHeight uint64) *nom.ProducerSchedule {
	t.Helper()
	delegations := make([]*types.PillarDelegation, pillars)
	for i := range delegations {
		delegations[i] = &types.PillarDelegation{
			Name:      fmt.Sprintf("light-vector-pillar-%d", i),
			Producing: vectorAddress(i),
			Weight:    big.NewInt(int64(1_000_000 - i)),
		}
	}
	algorithm := consensus.NewElectionAlgorithm(consensus.NewConsensusContext(time.Unix(int64(testParams.GenesisUnix), 0)))
	selected, err := algorithm.SelectProducers(consensus.NewAlgorithmContext(delegations, &types.HashHeight{Height: proofHeight}))
	if err != nil {
		t.Fatal(err)
	}
	if uint64(len(selected)) != testParams.NodeCount {
		t.Fatalf("SelectProducers returned %d producers, want %d", len(selected), testParams.NodeCount)
	}
	s := &nom.ProducerSchedule{Tick: tick}
	for _, d := range selected {
		s.Producers = append(s.Producers, d.Producing)
	}
	return s
}

// trust returns s as a TrustedSchedule checked against its own hash.
func trust(t *testing.T, s *nom.ProducerSchedule) *TrustedSchedule {
	t.Helper()
	ts, err := VerifySchedule(testParams, s, s.Hash())
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// hashOf returns the field hash a synthetic header carries.
func hashOf(field string, height uint64) types.Hash {
	return types.NewHash([]byte(fmt.Sprintf("light-vector-%s-%d", field, height)))
}

// resign returns a copy of h re-hashed and re-signed by key.
func resign(h *nom.SignedMomentumHeader, key ed25519.PrivateKey) *nom.SignedMomentumHeader {
	c := *h
	c.Hash = c.ComputeHash()
	c.PublicKey = append(ed25519.PublicKey(nil), key.Public().(ed25519.PublicKey)...)
	c.Signature = ed25519.Sign(key, c.Hash.Bytes())
	return &c
}

// chain builds linked headers one after another.
type chain struct {
	hash   types.Hash
	height uint64
	out    []*nom.SignedMomentumHeader
}

// newChain starts a chain whose first header links to the given parent.
func newChain(parent types.Hash, parentHeight uint64) *chain {
	return &chain{hash: parent, height: parentHeight}
}

// fork returns an independent copy of the chain.
func (c *chain) fork() *chain {
	return &chain{hash: c.hash, height: c.height, out: append([]*nom.SignedMomentumHeader(nil), c.out...)}
}

// add appends a header at the given tick and slot, signed by key, that
// stamps next. edit runs before hashing.
func (c *chain) add(tick, slot uint64, key ed25519.PrivateKey, next types.Hash, edit func(*nom.SignedMomentumHeader)) *nom.SignedMomentumHeader {
	height := c.height + 1
	h := &nom.SignedMomentumHeader{
		Version:          nom.StateRootMomentumVersion,
		ChainIdentifier:  testParams.ChainIdentifier,
		PreviousHash:     c.hash,
		Height:           height,
		TimestampUnix:    testParams.GenesisUnix + tick*testParams.NodeCount*testParams.BlockTime + slot*testParams.BlockTime,
		DataHash:         hashOf("data", height),
		ContentHash:      hashOf("content", height),
		ChangesHash:      hashOf("changes", height),
		NextFusionPrice:  1,
		NextWorkPrice:    1,
		StateRoot:        hashOf("state", height),
		NextScheduleHash: next,
	}
	if edit != nil {
		edit(h)
	}
	h = resign(h, key)
	c.hash, c.height = h.Hash, h.Height
	c.out = append(c.out, h)
	return h
}

// addScheduled appends a header signed by the producer s names for the
// slot.
func (c *chain) addScheduled(tick, slot uint64, s *nom.ProducerSchedule, next types.Hash, edit func(*nom.SignedMomentumHeader)) *nom.SignedMomentumHeader {
	return c.add(tick, slot, keysByAddress[s.Producers[slot]], next, edit)
}

// addTick appends the slots from to to (inclusive) of one tick.
func (c *chain) addTick(tick uint64, from, to int, s *nom.ProducerSchedule, next types.Hash) {
	for slot := from; slot <= to; slot++ {
		c.addScheduled(tick, uint64(slot), s, next, nil)
	}
}

// lagOf returns the seconds from run[0] to the header that completes
// the first accepted prefix of run.
func lagOf(t *testing.T, p Params, schedules map[uint64]*TrustedSchedule, run []*nom.SignedMomentumHeader) uint64 {
	t.Helper()
	for k := 1; k <= len(run); k++ {
		if _, err := VerifyFinal(p, schedules, run[:k]); err == nil {
			return run[k-1].TimestampUnix - run[0].TimestampUnix
		}
	}
	t.Fatal("no prefix of the run is final")
	return 0
}

func TestTickSlot(t *testing.T) {
	g := testParams.GenesisUnix
	for _, c := range []struct {
		ts         uint64
		tick, slot uint64
	}{{g, 0, 0}, {g + 10, 0, 1}, {g + 290, 0, 29}, {g + 300, 1, 0}} {
		tick, slot, err := testParams.TickSlot(c.ts)
		if err != nil || tick != c.tick || slot != c.slot {
			t.Errorf("TickSlot(G+%d) = (%d, %d, %v), want (%d, %d)", c.ts-g, tick, slot, err, c.tick, c.slot)
		}
	}
	for _, ts := range []uint64{g + 305, g - 10} {
		if _, _, err := testParams.TickSlot(ts); !errors.Is(err, ErrSlotTimestamp) {
			t.Errorf("TickSlot(%d) error = %v, want ErrSlotTimestamp", ts, err)
		}
	}
}

func TestQuorum(t *testing.T) {
	for _, c := range []struct{ pillars, distinct, quorum int }{{30, 30, 21}, {3, 3, 3}, {2, 2, 2}, {1, 1, 1}, {60, 30, 21}} {
		distinct, quorum := Quorum(selectedSchedule(t, 1000, c.pillars, 1))
		if distinct != c.distinct || quorum != c.quorum {
			t.Errorf("%d pillars: Quorum = (%d, %d), want (%d, %d)", c.pillars, distinct, quorum, c.distinct, c.quorum)
		}
	}
}

func TestVerifyScheduleCopies(t *testing.T) {
	in := selectedSchedule(t, 1000, 30, 1)
	first := in.Producers[0]
	ts := trust(t, in)
	in.Producers[0] = vectorAddress(1000)
	if ts.Producers()[0] != first {
		t.Error("overwriting the input changed the trusted schedule")
	}
	got := ts.Producers()
	got[0] = vectorAddress(1000)
	if ts.Producers()[0] != first {
		t.Error("overwriting a returned slice changed the trusted schedule")
	}
	if ts.Tick() != 1000 {
		t.Errorf("Tick = %d, want 1000", ts.Tick())
	}
}

func TestVerifyFinalInputs(t *testing.T) {
	const T = 1000
	s := selectedSchedule(t, T, 30, 1)
	ts := trust(t, s)
	next := hashOf("next", 1)

	if _, err := VerifyFinal(testParams, map[uint64]*TrustedSchedule{T: ts}, nil); !errors.Is(err, ErrNotFinal) {
		t.Errorf("empty run: %v, want ErrNotFinal", err)
	}

	c := newChain(hashOf("parent", 0), 0)
	c.addTick(T, 0, 29, s, next)
	if _, err := VerifyFinal(testParams, map[uint64]*TrustedSchedule{T + 1: ts}, c.out); !errors.Is(err, ErrScheduleTick) {
		t.Errorf("mis-keyed map: %v, want ErrScheduleTick", err)
	}
	got, err := NextScheduleHash(testParams, ts, c.out)
	if err != nil || got != next {
		t.Errorf("NextScheduleHash = (%s, %v), want %s", got, err, next)
	}

	later := newChain(hashOf("parent", 0), 0)
	later.addTick(T+1, 0, 29, selectedSchedule(t, T+1, 30, 2), next)
	if _, err := NextScheduleHash(testParams, ts, later.out); !errors.Is(err, ErrNotFinal) {
		t.Errorf("run in the next tick: %v, want ErrNotFinal", err)
	}
}

// fullChain builds one chain over every slot of ticks T and T+1 of the
// given schedules, the first tick stamping the second schedule's hash.
func fullChain(s0, s1 *nom.ProducerSchedule, after types.Hash) *chain {
	c := newChain(hashOf("parent", 0), 0)
	c.addTick(s0.Tick, 0, 29, s0, s1.Hash())
	c.addTick(s1.Tick, 0, 29, s1, after)
	return c
}

func TestLag_ThirtyProducers(t *testing.T) {
	const T = 1000
	s0, s1 := selectedSchedule(t, T, 30, 1), selectedSchedule(t, T+1, 30, 2)
	both := map[uint64]*TrustedSchedule{T: trust(t, s0), T + 1: trust(t, s1)}
	c := fullChain(s0, s1, hashOf("after", 0))
	for slot, want := range map[int]uint64{0: 200, 9: 200, 10: 400, 29: 210} {
		if got := lagOf(t, testParams, both, c.out[slot:]); got != want {
			t.Errorf("lag from slot %d = %d, want %d", slot, got, want)
		}
	}
}

// confined reports whether the producer of slot from holds every slot
// from from to to.
func confined(s *nom.ProducerSchedule, from, to int) bool {
	for i := from; i <= to; i++ {
		if s.Producers[i] != s.Producers[from] {
			return false
		}
	}
	return true
}

func TestLag_ThreeProducers(t *testing.T) {
	const T = 1000
	t.Run("best case", func(t *testing.T) {
		var s *nom.ProducerSchedule
		for h := uint64(1); h <= 1000 && s == nil; h++ {
			c := selectedSchedule(t, T, 3, h)
			if c.Producers[0] != c.Producers[1] && c.Producers[1] != c.Producers[2] && c.Producers[0] != c.Producers[2] {
				s = c
			}
		}
		if s == nil {
			t.Fatal("no proof height below 1000 puts three producers in slots 0 to 2")
		}
		c := newChain(hashOf("parent", 0), 0)
		c.addTick(T, 0, 29, s, hashOf("next", 1))
		if got := lagOf(t, testParams, map[uint64]*TrustedSchedule{T: trust(t, s)}, c.out); got != 20 {
			t.Errorf("lag = %d, want 20", got)
		}
	})

	t.Run("worst case", func(t *testing.T) {
		s0 := selectedSchedule(t, T, 3, worstFirstSlotsHeight)
		s1 := selectedSchedule(t, T+1, 3, worstLastSlotsHeight)
		if !confined(s0, 0, 9) {
			t.Fatalf("proof height %d: slots 0 to 9 are not one producer's", worstFirstSlotsHeight)
		}
		if !confined(s1, 20, 29) {
			t.Fatalf("proof height %d: slots 20 to 29 are not one producer's", worstLastSlotsHeight)
		}
		both := map[uint64]*TrustedSchedule{T: trust(t, s0), T + 1: trust(t, s1)}
		c := fullChain(s0, s1, hashOf("after", 0))

		alone := map[uint64]*TrustedSchedule{T: both[T]}
		if _, err := VerifyFinal(testParams, alone, c.out[10:30]); !errors.Is(err, ErrNotFinal) {
			t.Errorf("tick T slots 10 to 29 alone: %v, want ErrNotFinal", err)
		}
		if got := lagOf(t, testParams, both, c.out[10:]); got != 400 {
			t.Errorf("lag from slot 10 = %d, want 400", got)
		}
	})
}

func TestNilInputs(t *testing.T) {
	const T = 1000
	s := selectedSchedule(t, T, 30, 1)
	ts := trust(t, s)
	next := hashOf("next", 1)
	c := newChain(hashOf("parent", 0), 0)
	c.addTick(T, 0, 29, s, next)
	schedules := map[uint64]*TrustedSchedule{T: ts}

	expect := func(name string, err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}

	if d, q := Quorum(nil); d != 0 || q != 1 {
		t.Errorf("Quorum(nil) = (%d, %d), want (0, 1)", d, q)
	}
	_, err := VerifySchedule(testParams, nil, types.Hash{})
	expect("VerifySchedule nil schedule", err, ErrScheduleSize)
	expect("VerifyHeader nil schedule", VerifyHeader(testParams, nil, c.out[0]), ErrScheduleTick)
	expect("VerifyHeader nil header", VerifyHeader(testParams, ts, nil), ErrHeaderHash)
	_, _, err = Checkpoint(testParams, types.Hash{}, nil)
	expect("Checkpoint nil header", err, ErrHeaderHash)
	expect("VerifyState nil header", VerifyState(nil, []byte{1}, nil, nil), ErrHeaderHash)

	_, err = VerifyFinal(testParams, map[uint64]*TrustedSchedule{T: nil}, c.out)
	expect("VerifyFinal nil map value", err, ErrScheduleTick)
	for _, i := range []int{0, 1} {
		run := append([]*nom.SignedMomentumHeader(nil), c.out...)
		run[i] = nil
		_, err = VerifyFinal(testParams, schedules, run)
		expect(fmt.Sprintf("VerifyFinal nil header at %d", i), err, ErrNotLinked)
	}
	_, err = NextScheduleHash(testParams, nil, c.out)
	expect("NextScheduleHash nil schedule", err, ErrScheduleTick)

	block := &nom.AccountBlock{BlockType: nom.BlockTypeUserSend}
	block.Hash = block.ComputeHash()
	h := c.out[0]
	expect("VerifyAccountBlock nil header", VerifyAccountBlock(nil, nil, block), ErrHeaderHash)
	expect("VerifyAccountBlock nil content entry", VerifyAccountBlock(h, nom.MomentumContent{nil}, block), ErrContentHash)
	empty := nom.MomentumContent{}
	withEmpty := *h
	withEmpty.ContentHash = empty.Hash()
	expect("VerifyAccountBlock nil block", VerifyAccountBlock(&withEmpty, empty, nil), ErrBlockHash)
}

func TestVerifyAccountBlock_Integrity(t *testing.T) {
	const T = 1000
	child := &nom.AccountBlock{BlockType: nom.BlockTypeContractSend, Height: 1, Amount: big.NewInt(7)}
	child.Hash = child.ComputeHash()
	parent := &nom.AccountBlock{
		BlockType: nom.BlockTypeContractReceive, Height: 1,
		DescendantBlocks: []*nom.AccountBlock{child},
	}
	parent.Hash = parent.ComputeHash()
	content := nom.NewMomentumContent([]*nom.AccountBlock{parent})
	s := selectedSchedule(t, T, 30, 1)
	c := newChain(hashOf("parent", 0), 0)
	h := c.addScheduled(T, 5, s, hashOf("next", 1), func(h *nom.SignedMomentumHeader) { h.ContentHash = content.Hash() })

	if err := VerifyAccountBlock(h, content, parent); err != nil {
		t.Fatalf("intact block with descendant: %v", err)
	}

	forged := *child
	forged.Amount = big.NewInt(7000)
	withForged := *parent
	withForged.DescendantBlocks = []*nom.AccountBlock{&forged}
	if err := VerifyAccountBlock(h, content, &withForged); !errors.Is(err, ErrBlockHash) {
		t.Errorf("rewritten descendant: %v, want ErrBlockHash", err)
	}

	withNil := *parent
	withNil.DescendantBlocks = []*nom.AccountBlock{nil}
	if err := VerifyAccountBlock(h, content, &withNil); !errors.Is(err, ErrBlockHash) {
		t.Errorf("nil descendant: %v, want ErrBlockHash", err)
	}

	negated := *child
	negated.Amount = big.NewInt(-7)
	if negated.ComputeHash() != child.Hash {
		t.Fatal("a negated amount no longer keeps the block hash")
	}
	withNegated := *parent
	withNegated.DescendantBlocks = []*nom.AccountBlock{&negated}
	if err := VerifyAccountBlock(h, content, &withNegated); !errors.Is(err, ErrBlockHash) {
		t.Errorf("negated descendant amount: %v, want ErrBlockHash", err)
	}
}
