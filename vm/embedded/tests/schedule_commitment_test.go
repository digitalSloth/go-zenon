package tests

import (
	"testing"
	"time"

	"github.com/pkg/errors"

	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/consensus"
	"github.com/zenon-network/go-zenon/dp"
	"github.com/zenon-network/go-zenon/protocol"
	"github.com/zenon-network/go-zenon/verifier"
	"github.com/zenon-network/go-zenon/vm"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/wallet"
	"github.com/zenon-network/go-zenon/zenon/mock"
)

func tickSeconds() uint64 {
	return uint64(constants.ConsensusConfig.BlockTime) * uint64(constants.ConsensusConfig.NodeCount)
}

// slotOf returns the slot of timestamp within its election tick.
func slotOf(genesisUnix, timestamp uint64) uint64 {
	return ((timestamp - genesisUnix) % tickSeconds()) / uint64(constants.ConsensusConfig.BlockTime)
}

func tickOf(genesisUnix, timestamp uint64) uint64 {
	return (timestamp - genesisUnix) / tickSeconds()
}

func genesisUnix(z mock.MockZenon) uint64 {
	return z.Chain().GetGenesisMomentum().TimestampUnix
}

func scheduleMomentumAt(t *testing.T, z mock.MockZenon, height uint64) *nom.Momentum {
	t.Helper()
	m, err := z.Chain().GetFrontierMomentumStore().GetMomentumByHeight(height)
	common.FailIfErr(t, err)
	if m == nil {
		t.Fatalf("no momentum at height %d", height)
	}
	return m
}

// insertMomentumsTo inserts momentums until the frontier reaches
// target and fails the test when it does not.
func insertMomentumsTo(t *testing.T, z mock.MockZenon, target uint64) {
	t.Helper()
	z.InsertMomentumsTo(target)
	if got := frontierOf(t, z).Height; got != target {
		t.Fatalf("frontier height = %d, want %d", got, target)
	}
}

// insertOneMomentum inserts one momentum and fails the test when the
// frontier height does not advance by one.
func insertOneMomentum(t *testing.T, z mock.MockZenon) {
	t.Helper()
	before := frontierOf(t, z).Height
	z.InsertNewMomentum()
	if got := frontierOf(t, z).Height; got != before+1 {
		t.Fatalf("frontier height = %d after an insert at %d", got, before)
	}
}

func frontierOf(t *testing.T, z mock.MockZenon) *nom.Momentum {
	t.Helper()
	m, err := z.Chain().GetFrontierMomentumStore().GetFrontierMomentum()
	common.FailIfErr(t, err)
	return m
}

// generateAt builds, on z's frontier, a momentum with no content at
// slot, of the given version, signed by the producer z's election
// names for slot. It is not inserted.
func generateAt(t *testing.T, z mock.MockZenon, slot time.Time, version uint64) (*nom.MomentumTransaction, *nom.DetailedMomentum) {
	t.Helper()
	store := z.Chain().GetFrontierMomentumStore()
	frontier := frontierOf(t, z)
	template := &nom.Momentum{
		Version:         version,
		ChainIdentifier: z.Chain().ChainIdentifier(),
		PreviousHash:    frontier.Hash,
		Height:          frontier.Height + 1,
		TimestampUnix:   uint64(slot.Unix()),
		Content:         nom.NewMomentumContent(nil),
	}
	if version >= nom.DynamicPlasmaMomentumVersion {
		config, err := store.GetPlasmaVariables()
		common.FailIfErr(t, err)
		plasma := dp.NewDynamicPlasma(frontier, config)
		template.NextFusionPrice = plasma.NextFusionPrice(0)
		template.NextWorkPrice = plasma.NextWorkPrice(0)
	}
	template.EnsureCache()

	producer, err := z.Consensus().GetMomentumProducer(slot)
	common.FailIfErr(t, err)
	key := pillarKeyOf(t, *producer)

	detailed := &nom.DetailedMomentum{Momentum: template, AccountBlocks: []*nom.AccountBlock{}}
	transaction, err := vm.NewSupervisor(z.Chain(), z.Consensus()).GenerateMomentum(detailed, key.Signer)
	common.FailIfErr(t, err)
	return transaction, detailed
}

func pillarKeyOf(t *testing.T, address types.Address) *wallet.KeyPair {
	t.Helper()
	for _, key := range g.PillarKeys {
		if key.Address == address {
			return key
		}
	}
	t.Fatalf("no pillar key produces at %v", address)
	return nil
}

func newBridge(z mock.MockZenon) protocol.ChainBridge {
	return protocol.NewChainBridge(z.Chain(), z.Consensus(),
		verifier.NewVerifier(z.Chain(), z.Consensus(), vm.CanonicalBasePlasma),
		vm.NewSupervisor(z.Chain(), z.Consensus()))
}

func momentumsBetween(t *testing.T, z mock.MockZenon, from, to uint64) []*nom.DetailedMomentum {
	t.Helper()
	store := z.Chain().GetFrontierMomentumStore()
	var detailed []*nom.DetailedMomentum
	for h := from; h <= to; h++ {
		m, err := store.GetMomentumByHeight(h)
		common.FailIfErr(t, err)
		if m == nil {
			t.Fatalf("no momentum at height %d", h)
		}
		d, err := store.PrefetchMomentum(m)
		common.FailIfErr(t, err)
		detailed = append(detailed, d)
	}
	return detailed
}

// importMomentums inserts from's momentums at heights 2..top into to
// through a ChainBridge, as a syncing node does.
func importMomentums(t *testing.T, from, to mock.MockZenon, top uint64) {
	t.Helper()
	_, err := newBridge(to).InsertChain(momentumsBetween(t, from, 2, top))
	common.FailIfErr(t, err)
}

func timeOf(m *nom.Momentum) time.Time {
	return time.Unix(int64(m.TimestampUnix), 0)
}

func TestScheduleCommitment_ProducerAndSyncingNodeAgree(t *testing.T) {
	a := mock.NewMockZenon(t)
	defer a.StopPanic()
	activateStateRoot(t, a)
	const top = 210
	insertMomentumsTo(t, a, top)

	b := mock.NewMockZenon(t)
	defer b.StopPanic()
	importMomentums(t, a, b, top)
	common.Expect(t, b.Chain().GetFrontierMomentumStore().Identifier(), a.Chain().GetFrontierMomentumStore().Identifier())

	genesis := genesisUnix(a)
	stampOfTick := map[uint64]types.Hash{}
	momentumOfTick := map[uint64]*nom.Momentum{}
	for h := uint64(2); h <= top; h++ {
		m := scheduleMomentumAt(t, a, h)
		if m.Version < nom.StateRootMomentumVersion {
			if !m.NextScheduleHash.IsZero() {
				t.Fatalf("height %d: version %d momentum carries a next schedule hash", h, m.Version)
			}
			continue
		}
		if m.NextScheduleHash.IsZero() {
			t.Fatalf("height %d: version 3 momentum has a zero next schedule hash", h)
		}
		schedule, err := b.Consensus().NextScheduleAt(m.Previous(), timeOf(m))
		common.FailIfErr(t, err)
		if schedule.Hash() != m.NextScheduleHash {
			t.Fatalf("height %d: stamp %v, recomputed by the syncing node %v", h, m.NextScheduleHash, schedule.Hash())
		}
		tick := tickOf(genesis, m.TimestampUnix)
		if stamp, ok := stampOfTick[tick]; ok && stamp != m.NextScheduleHash {
			t.Fatalf("height %d: momentums of tick %d carry different stamps", h, tick)
		}
		stampOfTick[tick] = m.NextScheduleHash
		momentumOfTick[tick] = m
	}
	for tick, stamp := range stampOfTick {
		if next, ok := stampOfTick[tick+1]; ok && next == stamp {
			t.Fatalf("ticks %d and %d carry the same stamp", tick, tick+1)
		}
	}

	pairs := 0
	for tick, m := range momentumOfTick {
		if tickOf(genesis, scheduleMomentumAt(t, a, top).TimestampUnix) < tick+2 {
			continue // tick+1 is not complete
		}
		schedule, err := a.Consensus().NextScheduleAt(m.Previous(), timeOf(m))
		common.FailIfErr(t, err)
		common.Expect(t, schedule.Hash(), m.NextScheduleHash)
		common.Expect(t, schedule.Tick, tick+1)
		for h := uint64(2); h <= top; h++ {
			n := scheduleMomentumAt(t, a, h)
			if tickOf(genesis, n.TimestampUnix) != tick+1 {
				continue
			}
			if got, want := n.Producer(), schedule.Producers[slotOf(genesis, n.TimestampUnix)]; got != want {
				t.Fatalf("height %d: produced by %v, schedule names %v", h, got, want)
			}
		}
		for slot := uint64(0); slot < uint64(constants.ConsensusConfig.NodeCount); slot++ {
			ts := time.Unix(int64(genesis+(tick+1)*tickSeconds()+slot*uint64(constants.ConsensusConfig.BlockTime)), 0)
			producer, err := a.Consensus().GetMomentumProducer(ts)
			common.FailIfErr(t, err)
			if *producer != schedule.Producers[slot] {
				t.Fatalf("tick %d slot %d: GetMomentumProducer %v, schedule %v", tick+1, slot, *producer, schedule.Producers[slot])
			}
		}
		pairs++
	}
	if pairs < 5 {
		t.Fatalf("checked %d tick pairs, want at least 5", pairs)
	}

	for _, below := range []uint64{30, 60, 150} {
		m := scheduleMomentumAt(t, a, top-below)
		stored, err := a.Consensus().StoredNextSchedule(timeOf(m))
		common.FailIfErr(t, err)
		common.Expect(t, stored.Hash(), m.NextScheduleHash)
	}

	memdb := db.NewMemDB()
	fresh := consensus.NewConsensus(memdb, a.Chain(), true)
	m := scheduleMomentumAt(t, a, top-150)
	if _, err := fresh.StoredNextSchedule(timeOf(m)); !errors.Is(err, consensus.ErrScheduleNotStored) {
		t.Fatalf("fresh StoredNextSchedule = %v, want ErrScheduleNotStored", err)
	}
	if memdb.NewIterator([]byte{}).Next() {
		t.Fatalf("StoredNextSchedule wrote to the consensus database")
	}
	computed, err := fresh.NextScheduleAt(m.Previous(), timeOf(m))
	common.FailIfErr(t, err)
	common.Expect(t, computed.Hash(), m.NextScheduleHash)
	if !memdb.NewIterator([]byte{}).Next() {
		t.Fatalf("NextScheduleAt stored nothing in the consensus database")
	}

	frontier := frontierOf(t, a)
	unknown := types.HashHeight{Height: frontier.Height + 5, Hash: types.NewHash([]byte("unknown"))}
	if _, err := a.Consensus().NextScheduleAt(unknown, timeOf(frontier)); err == nil {
		t.Fatalf("NextScheduleAt accepted an unknown previous momentum")
	}
	beforeGenesis := time.Unix(int64(genesis)-1, 0)
	if _, err := a.Consensus().NextScheduleAt(frontier.Identifier(), beforeGenesis); err != consensus.ErrElectionBeforeGenesis {
		t.Fatalf("NextScheduleAt before genesis = %v", err)
	}
	if _, err := a.Consensus().StoredNextSchedule(beforeGenesis); err != consensus.ErrElectionBeforeGenesis {
		t.Fatalf("StoredNextSchedule before genesis = %v", err)
	}
}

func TestScheduleCommitment_ReorgAcrossTickBoundary(t *testing.T) {
	a := mock.NewMockZenon(t)
	defer a.StopPanic()
	activateStateRoot(t, a)
	insertMomentumsTo(t, a, 40)
	const forkBase = 40

	b := mock.NewMockZenon(t)
	defer b.StopPanic()
	importMomentums(t, a, b, forkBase)
	base := frontierOf(t, a).Identifier()
	genesis := genesisUnix(a)

	var depth uint64
	var start time.Time
	for k := uint64(1); k <= 29; k++ {
		insertOneMomentum(t, a)
		head := frontierOf(t, a)
		next := tickOf(genesis, head.TimestampUnix) + 1
		start = time.Unix(int64(genesis+next*tickSeconds()), 0)
		onHead, err := a.Consensus().NextScheduleAt(head.Identifier(), start)
		common.FailIfErr(t, err)
		onBase, err := a.Consensus().NextScheduleAt(base, start)
		common.FailIfErr(t, err)
		if onHead.Hash() != onBase.Hash() {
			depth = k
			break
		}
	}
	if depth == 0 {
		t.Fatal("no momentum above the fork base changes the next tick's schedule")
	}

	canonicalHead := frontierOf(t, a).Identifier()
	canonicalSchedule, err := a.Consensus().NextScheduleAt(canonicalHead, start)
	common.FailIfErr(t, err)
	tx, detailed := generateAt(t, a, start, nom.StateRootMomentumVersion)
	a.Broadcaster().CreateMomentum(tx, detailed)
	canonical := frontierOf(t, a)
	common.Expect(t, canonical.Height, forkBase+depth+1)
	common.Expect(t, canonical.NextScheduleHash, canonicalSchedule.Hash())

	forkSchedule, err := b.Consensus().NextScheduleAt(base, start)
	common.FailIfErr(t, err)
	tx, detailed = generateAt(t, b, start, nom.StateRootMomentumVersion)
	b.Broadcaster().CreateMomentum(tx, detailed)
	insertMomentumsTo(t, b, forkBase+depth+2)
	forkHead := frontierOf(t, b)
	common.Expect(t, forkHead.NextScheduleHash, forkSchedule.Hash())
	if forkHead.NextScheduleHash == canonical.NextScheduleHash {
		t.Fatal("the fork and the canonical chain carry the same stamp")
	}

	rollback := frontierOf(t, a).Height - forkBase
	if rollback > 30 {
		t.Fatalf("rollback of %d exceeds the bridge limit", rollback)
	}
	_, err = newBridge(a).InsertChain(momentumsBetween(t, b, forkBase+1, forkBase+depth+2))
	common.FailIfErr(t, err)
	common.Expect(t, a.Chain().GetFrontierMomentumStore().Identifier(), forkHead.Identifier())
	stored, err := a.Consensus().StoredNextSchedule(start)
	common.FailIfErr(t, err)
	common.Expect(t, stored.Hash(), forkHead.NextScheduleHash)
}

func TestScheduleCommitment_WrongHashRejected(t *testing.T) {
	a := mock.NewMockZenon(t)
	defer a.StopPanic()
	activateStateRoot(t, a)

	slot := timeOf(frontierOf(t, a)).Add(10 * time.Second)
	tx, _ := generateAt(t, a, slot, nom.StateRootMomentumVersion)
	v := verifier.NewVerifier(a.Chain(), a.Consensus(), vm.CanonicalBasePlasma)
	common.FailIfErr(t, v.MomentumTransaction(tx))

	producer, err := a.Consensus().GetMomentumProducer(slot)
	common.FailIfErr(t, err)
	key := pillarKeyOf(t, *producer)
	m := tx.Momentum
	m.NextScheduleHash = types.NewHash([]byte("wrong"))
	m.Hash = m.ComputeHash()
	m.Signature = key.Sign(m.Hash.Bytes())
	if err := v.MomentumTransaction(tx); !errors.Is(err, verifier.ErrMNextScheduleHashInvalid) {
		t.Fatalf("wrong hash: err = %v, want ErrMNextScheduleHashInvalid", err)
	}
}

func TestScheduleCommitment_FieldBeforeActivationRejected(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	insertMomentumsTo(t, z, 10)
	frontier := frontierOf(t, z)
	common.Expect(t, frontier.Height, uint64(10))
	if frontier.Version >= nom.StateRootMomentumVersion {
		t.Fatalf("frontier version = %d, want below %d", frontier.Version, nom.StateRootMomentumVersion)
	}

	tx, _ := generateAt(t, z, timeOf(frontier).Add(10*time.Second), frontier.Version)
	m := tx.Momentum
	before := m.ComputeHash()
	m.NextScheduleHash = types.NewHash([]byte("early"))
	common.Expect(t, m.ComputeHash(), before)

	v := verifier.NewVerifier(z.Chain(), z.Consensus(), vm.CanonicalBasePlasma)
	if err := v.MomentumTransaction(tx); !errors.Is(err, verifier.ErrMNextScheduleHashMustBeZero) {
		t.Fatalf("early field: err = %v, want ErrMNextScheduleHashMustBeZero", err)
	}
}

func TestScheduleCommitment_PrecomputeAtLastSlot(t *testing.T) {
	a := mock.NewMockZenon(t)
	defer a.StopPanic()
	activateStateRoot(t, a)
	genesis := genesisUnix(a)
	lastSlot := uint64(constants.ConsensusConfig.NodeCount) - 1

	for inserted := 0; ; inserted++ {
		head := frontierOf(t, a)
		if slotOf(genesis, head.TimestampUnix) == lastSlot-1 && tickOf(genesis, head.TimestampUnix) >= 2 {
			break
		}
		if inserted > 4*int(constants.ConsensusConfig.NodeCount) {
			t.Fatalf("no momentum at slot %d of tick 2 or later after %d inserts", lastSlot-1, inserted)
		}
		insertOneMomentum(t, a)
	}
	head := frontierOf(t, a)
	tick := tickOf(genesis, head.TimestampUnix)
	start := time.Unix(int64(genesis+(tick+1)*tickSeconds()), 0)

	if _, err := a.Consensus().StoredNextSchedule(start); !errors.Is(err, consensus.ErrScheduleNotStored) {
		t.Fatalf("before the last slot: err = %v, want ErrScheduleNotStored", err)
	}

	insertOneMomentum(t, a)
	common.Expect(t, slotOf(genesis, frontierOf(t, a).TimestampUnix), lastSlot)
	stored, err := a.Consensus().StoredNextSchedule(start)
	common.FailIfErr(t, err)
	common.Expect(t, stored.Tick, tick+2)

	insertOneMomentum(t, a)
	first := frontierOf(t, a)
	common.Expect(t, slotOf(genesis, first.TimestampUnix), uint64(0))
	common.Expect(t, first.NextScheduleHash, stored.Hash())
}
