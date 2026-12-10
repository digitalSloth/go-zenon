package implementation

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"strings"
	"testing"

	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/chain/store"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/crypto"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
	"github.com/zenon-network/go-zenon/vm/vm_context"
)

var feeEpochLen = uint64(constants.MomentumsPerEpoch)

func feeTestAddress(b byte) types.Address {
	var raw [types.AddressSize]byte
	raw[0] = types.UserAddrByte
	for i := 1; i < len(raw); i++ {
		raw[i] = b
	}
	addr, err := types.BytesToAddress(raw[:])
	if err != nil {
		panic(err)
	}
	return addr
}

func feeTestStorage() db.DB {
	return db.DisableNotFound(db.NewMemDB())
}

func feeTestPillars() []*definition.PillarInfo {
	return []*definition.PillarInfo{
		{Name: "pillar-a", RewardWithdrawAddress: feeTestAddress(0xA1)},
		{Name: "pillar-b", RewardWithdrawAddress: feeTestAddress(0xB1)},
	}
}

func seedPending(t *testing.T, storage db.DB, epoch uint64, name string, amount int64) {
	t.Helper()
	common.FailIfErr(t, (&definition.PendingFee{Epoch: epoch, PillarName: name, Amount: big.NewInt(amount)}).Save(storage))
}

func seedEpoch(t *testing.T, storage db.DB, epoch, finality uint64) {
	t.Helper()
	common.FailIfErr(t, (&definition.FeeEpoch{Epoch: epoch, FinalityHeight: finality}).Save(storage))
}

func seedCollected(t *testing.T, storage db.DB, collected int64) {
	t.Helper()
	counters, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	counters.TotalFeesCollected = big.NewInt(collected)
	common.FailIfErr(t, counters.Save(storage))
}

func depositOf(t *testing.T, storage db.DB, addr types.Address) *big.Int {
	t.Helper()
	deposit, err := definition.GetRewardDeposit(storage, &addr)
	common.FailIfErr(t, err)
	return deposit.Znn
}

func expectBig(t *testing.T, label string, got *big.Int, want int64) {
	t.Helper()
	if got == nil || got.Cmp(big.NewInt(want)) != 0 {
		t.Fatalf("%s: got %v want %d", label, got, want)
	}
}

func TestFeeEpochOf(t *testing.T) {
	if feeEpochOf(0) != 0 || feeEpochOf(feeEpochLen-1) != 0 {
		t.Fatal("expected heights inside the first epoch to map to epoch 0")
	}
	if feeEpochOf(feeEpochLen) != 1 || feeEpochOf(5*feeEpochLen+3) != 5 {
		t.Fatal("expected height / MomentumsPerEpoch")
	}
}

func TestAccrueBatchFees_AddsFeeAndQueuesEpoch(t *testing.T) {
	storage := feeTestStorage()
	seedCollected(t, storage, 1000)
	entry := &definition.BatchEntry{
		FirstInputSeq:     0,
		LastInputSeq:      1_000_000,
		ExecutorPillar:    "pillar-a",
		SubmittedAtHeight: 3*feeEpochLen + 5,
		FinalizeAtHeight:  3*feeEpochLen + 50,
	}
	common.FailIfErr(t, accrueBatchFees(storage, entry, big.NewInt(42)))

	pending, err := definition.GetPendingFee(storage, 3, "pillar-a")
	common.FailIfErr(t, err)
	expectBig(t, "pending", pending.Amount, 42)
	expectAccrued(t, storage, 42)

	queued, err := definition.GetFeeEpoch(storage, 3)
	common.FailIfErr(t, err)
	if queued.FinalityHeight != entry.FinalizeAtHeight {
		t.Fatalf("finality: got %d want %d", queued.FinalityHeight, entry.FinalizeAtHeight)
	}
}

func TestAccrueBatchFees_AccumulatesAndKeepsHighestFinality(t *testing.T) {
	storage := feeTestStorage()
	seedCollected(t, storage, 1000)
	base := 2 * feeEpochLen
	first := &definition.BatchEntry{ExecutorPillar: "pillar-a", SubmittedAtHeight: base + 1, FinalizeAtHeight: base + 100}
	second := &definition.BatchEntry{ExecutorPillar: "pillar-a", SubmittedAtHeight: base + 2, FinalizeAtHeight: base + 60}
	other := &definition.BatchEntry{ExecutorPillar: "pillar-b", SubmittedAtHeight: base + 3, FinalizeAtHeight: base + 70}

	common.FailIfErr(t, accrueBatchFees(storage, first, big.NewInt(10)))
	common.FailIfErr(t, accrueBatchFees(storage, second, big.NewInt(5)))
	common.FailIfErr(t, accrueBatchFees(storage, other, big.NewInt(7)))

	a, err := definition.GetPendingFee(storage, 2, "pillar-a")
	common.FailIfErr(t, err)
	expectBig(t, "pillar-a", a.Amount, 15)
	b, err := definition.GetPendingFee(storage, 2, "pillar-b")
	common.FailIfErr(t, err)
	expectBig(t, "pillar-b", b.Amount, 7)
	expectAccrued(t, storage, 22)

	queued, err := definition.GetFeeEpoch(storage, 2)
	common.FailIfErr(t, err)
	if queued.FinalityHeight != base+100 {
		t.Fatalf("expected the highest finality %d, got %d", base+100, queued.FinalityHeight)
	}

	head, err := definition.GetFeeEpochQueueHead(storage)
	common.FailIfErr(t, err)
	if head.Epoch != 2 {
		t.Fatalf("expected one queued epoch 2, got head %d", head.Epoch)
	}
}

func TestAccrueBatchFees_ZeroFeeBatchQueuesEpoch(t *testing.T) {
	storage := feeTestStorage()
	entry := &definition.BatchEntry{ExecutorPillar: "pillar-a", SubmittedAtHeight: 4*feeEpochLen + 1, FinalizeAtHeight: 4*feeEpochLen + 9}
	common.FailIfErr(t, accrueBatchFees(storage, entry, new(big.Int)))

	queued, err := definition.GetFeeEpoch(storage, 4)
	common.FailIfErr(t, err)
	if queued.FinalityHeight != entry.FinalizeAtHeight {
		t.Fatalf("finality: got %d want %d", queued.FinalityHeight, entry.FinalizeAtHeight)
	}
	pending, err := definition.GetPendingFeesForEpoch(storage, 4)
	common.FailIfErr(t, err)
	if len(pending) != 0 {
		t.Fatalf("expected no pending record for a zero-fee batch, got %d", len(pending))
	}
	expectAccrued(t, storage, 0)
}

func expectAccrued(t *testing.T, storage db.DB, want int64) {
	t.Helper()
	counters, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	expectBig(t, "TotalFeesAccrued", counters.TotalFeesAccrued, want)
}

func TestAccrueBatchFees_CapsAtUnaccruedCollectedFees(t *testing.T) {
	storage := feeTestStorage()
	seedCollected(t, storage, 100)
	base := 3 * feeEpochLen
	finality := base + 10
	entry := func(pillar string, height uint64) *definition.BatchEntry {
		return &definition.BatchEntry{ExecutorPillar: pillar, SubmittedAtHeight: height, FinalizeAtHeight: finality}
	}
	common.FailIfErr(t, accrueBatchFees(storage, entry("pillar-a", base+1), big.NewInt(60)))
	common.FailIfErr(t, accrueBatchFees(storage, entry("pillar-b", base+2), big.NewInt(50)))
	common.FailIfErr(t, accrueBatchFees(storage, entry("pillar-a", base+3), big.NewInt(5)))

	a, err := definition.GetPendingFee(storage, 3, "pillar-a")
	common.FailIfErr(t, err)
	expectBig(t, "pillar-a", a.Amount, 60)
	b, err := definition.GetPendingFee(storage, 3, "pillar-b")
	common.FailIfErr(t, err)
	expectBig(t, "pillar-b", b.Amount, 40)
	expectAccrued(t, storage, 100)

	burn, err := settleNextFeeEpoch(storage, 4*feeEpochLen, feeTestPillars())
	common.FailIfErr(t, err)
	if burn == nil {
		t.Fatal("expected epoch 3 to settle")
	}
	counters, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	expectBig(t, "burned", counters.TotalFeesBurned, 30)
	expectBig(t, "credited", counters.TotalFeesCredited, 70)
	left, err := definition.GetPendingFeesForEpoch(storage, 3)
	common.FailIfErr(t, err)
	if len(left) != 0 {
		t.Fatalf("expected no pending record for epoch 3, got %d", len(left))
	}
	if _, err := definition.GetFeeEpochQueueHead(storage); err != constants.ErrDataNonExistent {
		t.Fatalf("expected an empty queue, got %v", err)
	}

	seedCollected(t, storage, 130)
	common.FailIfErr(t, accrueBatchFees(storage, entry("pillar-a", 4*feeEpochLen+1), big.NewInt(50)))
	p, err := definition.GetPendingFee(storage, 4, "pillar-a")
	common.FailIfErr(t, err)
	expectBig(t, "pending (4, pillar-a)", p.Amount, 30)
	expectAccrued(t, storage, 130)
}

func TestSettleNextFeeEpoch_NothingQueued(t *testing.T) {
	storage := feeTestStorage()
	burn, err := settleNextFeeEpoch(storage, 10*feeEpochLen, feeTestPillars())
	common.FailIfErr(t, err)
	if burn != nil {
		t.Fatalf("expected nil, got %v", burn)
	}
}

func TestSettleNextFeeEpoch_WaitsForEpochEndAndFinality(t *testing.T) {
	storage := feeTestStorage()
	seedPending(t, storage, 1, "pillar-a", 101)
	seedEpoch(t, storage, 1, 2*feeEpochLen+500)
	seedCollected(t, storage, 101)

	// epoch 1 has not ended
	burn, err := settleNextFeeEpoch(storage, 2*feeEpochLen-1, feeTestPillars())
	common.FailIfErr(t, err)
	if burn != nil {
		t.Fatalf("expected nil before the epoch ends, got %v", burn)
	}
	// epoch ended, finality still ahead
	burn, err = settleNextFeeEpoch(storage, 2*feeEpochLen+499, feeTestPillars())
	common.FailIfErr(t, err)
	if burn != nil {
		t.Fatalf("expected nil before finality, got %v", burn)
	}
	if _, err := definition.GetFeeEpoch(storage, 1); err != nil {
		t.Fatalf("expected the head to stay queued: %v", err)
	}
	expectBig(t, "deposit", depositOf(t, storage, feeTestAddress(0xA1)), 0)

	// settles exactly at the finality height
	burn, err = settleNextFeeEpoch(storage, 2*feeEpochLen+500, feeTestPillars())
	common.FailIfErr(t, err)
	expectBig(t, "burn", burn, 30)
	expectBig(t, "deposit", depositOf(t, storage, feeTestAddress(0xA1)), 71)

	counters, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	expectBig(t, "burned", counters.TotalFeesBurned, 30)
	expectBig(t, "credited", counters.TotalFeesCredited, 71)

	if _, err := definition.GetFeeEpoch(storage, 1); err != constants.ErrDataNonExistent {
		t.Fatalf("expected the head removed, got %v", err)
	}
	remaining, err := definition.GetPendingFeesForEpoch(storage, 1)
	common.FailIfErr(t, err)
	if len(remaining) != 0 {
		t.Fatalf("expected pending records removed, got %d", len(remaining))
	}
}

func TestSettleNextFeeEpoch_SmallAmountBurnsZero(t *testing.T) {
	storage := feeTestStorage()
	seedPending(t, storage, 0, "pillar-a", 3)
	seedEpoch(t, storage, 0, 0)
	seedCollected(t, storage, 3)

	burn, err := settleNextFeeEpoch(storage, feeEpochLen, feeTestPillars())
	common.FailIfErr(t, err)
	expectBig(t, "burn", burn, 0)
	expectBig(t, "deposit", depositOf(t, storage, feeTestAddress(0xA1)), 3)
	if _, err := definition.GetFeeEpoch(storage, 0); err != constants.ErrDataNonExistent {
		t.Fatalf("expected the head removed, got %v", err)
	}
}

func TestSettleNextFeeEpoch_EmptyEpochOnlyDequeues(t *testing.T) {
	storage := feeTestStorage()
	seedEpoch(t, storage, 0, 0)

	burn, err := settleNextFeeEpoch(storage, feeEpochLen, feeTestPillars())
	common.FailIfErr(t, err)
	expectBig(t, "burn", burn, 0)
	if _, err := definition.GetFeeEpoch(storage, 0); err != constants.ErrDataNonExistent {
		t.Fatalf("expected the head removed, got %v", err)
	}
}

func TestSettleNextFeeEpoch_InactivePillarBurnsAll(t *testing.T) {
	storage := feeTestStorage()
	seedPending(t, storage, 0, "pillar-revoked", 100)
	seedEpoch(t, storage, 0, 0)
	seedCollected(t, storage, 100)

	burn, err := settleNextFeeEpoch(storage, feeEpochLen, feeTestPillars())
	common.FailIfErr(t, err)
	expectBig(t, "burn", burn, 100)
	counters, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	expectBig(t, "credited", counters.TotalFeesCredited, 0)
	expectBig(t, "burned", counters.TotalFeesBurned, 100)
}

func TestSettleNextFeeEpoch_OldAndNewPillarBothCredited(t *testing.T) {
	storage := feeTestStorage()
	seedPending(t, storage, 0, "pillar-a", 100)
	seedPending(t, storage, 0, "pillar-b", 200)
	seedEpoch(t, storage, 0, 0)
	seedCollected(t, storage, 300)

	burn, err := settleNextFeeEpoch(storage, feeEpochLen, feeTestPillars())
	common.FailIfErr(t, err)
	expectBig(t, "burn", burn, 30+60)
	expectBig(t, "pillar-a deposit", depositOf(t, storage, feeTestAddress(0xA1)), 70)
	expectBig(t, "pillar-b deposit", depositOf(t, storage, feeTestAddress(0xB1)), 140)
}

func TestSettleNextFeeEpoch_SharedRewardAddressSumsCredits(t *testing.T) {
	storage := feeTestStorage()
	shared := feeTestAddress(0xC1)
	pillars := []*definition.PillarInfo{
		{Name: "pillar-a", RewardWithdrawAddress: shared},
		{Name: "pillar-b", RewardWithdrawAddress: shared},
	}
	seedPending(t, storage, 0, "pillar-a", 100)
	seedPending(t, storage, 0, "pillar-b", 200)
	seedEpoch(t, storage, 0, 0)
	seedCollected(t, storage, 300)

	_, err := settleNextFeeEpoch(storage, feeEpochLen, pillars)
	common.FailIfErr(t, err)
	expectBig(t, "shared deposit", depositOf(t, storage, shared), 70+140)
}

func TestSettleNextFeeEpoch_OneEpochPerCall(t *testing.T) {
	storage := feeTestStorage()
	seedPending(t, storage, 2, "pillar-a", 100)
	seedEpoch(t, storage, 2, 0)
	seedPending(t, storage, 9, "pillar-a", 200)
	seedEpoch(t, storage, 9, 0)
	seedCollected(t, storage, 300)
	height := 20 * feeEpochLen

	burn, err := settleNextFeeEpoch(storage, height, feeTestPillars())
	common.FailIfErr(t, err)
	expectBig(t, "first burn", burn, 30)
	head, err := definition.GetFeeEpochQueueHead(storage)
	common.FailIfErr(t, err)
	if head.Epoch != 9 {
		t.Fatalf("expected epoch 9 as the new head, got %d", head.Epoch)
	}
	expectBig(t, "deposit after first", depositOf(t, storage, feeTestAddress(0xA1)), 70)

	burn, err = settleNextFeeEpoch(storage, height, feeTestPillars())
	common.FailIfErr(t, err)
	expectBig(t, "second burn", burn, 60)
	expectBig(t, "deposit after second", depositOf(t, storage, feeTestAddress(0xA1)), 70+140)
	if _, err := definition.GetFeeEpochQueueHead(storage); err != constants.ErrDataNonExistent {
		t.Fatalf("expected an empty queue, got %v", err)
	}
}

func TestSettleNextFeeEpoch_GlobalRelayPauseBlocksThenReleases(t *testing.T) {
	storage := feeTestStorage()
	seedPending(t, storage, 0, "pillar-a", 101)
	seedEpoch(t, storage, 0, 0)
	seedCollected(t, storage, 101)
	common.FailIfErr(t, (&definition.PauseState{RelayPaused: true}).SaveGlobal(storage))
	common.FailIfErr(t, (&definition.PauseState{RelayPaused: true}).SaveDomain(storage, 6))

	burn, err := settleNextFeeEpoch(storage, feeEpochLen, feeTestPillars())
	common.FailIfErr(t, err)
	if burn != nil {
		t.Fatalf("expected nil while paused, got %v", burn)
	}
	pending, err := definition.GetPendingFee(storage, 0, "pillar-a")
	common.FailIfErr(t, err)
	expectBig(t, "pending while paused", pending.Amount, 101)
	if _, err := definition.GetFeeEpoch(storage, 0); err != nil {
		t.Fatalf("expected the head to stay queued: %v", err)
	}
	counters, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	expectBig(t, "burned while paused", counters.TotalFeesBurned, 0)
	expectBig(t, "credited while paused", counters.TotalFeesCredited, 0)
	expectBig(t, "deposit while paused", depositOf(t, storage, feeTestAddress(0xA1)), 0)

	// a lifted global pause releases the epoch while domain 6 stays in
	// force
	common.FailIfErr(t, (&definition.PauseState{RelayHeight: feeEpochLen}).SaveGlobal(storage))
	burn, err = settleNextFeeEpoch(storage, feeEpochLen, feeTestPillars())
	common.FailIfErr(t, err)
	expectBig(t, "burn after unpause", burn, 30)
	expectBig(t, "deposit after unpause", depositOf(t, storage, feeTestAddress(0xA1)), 71)
}

func TestSettleNextFeeEpoch_GuardBlocksWhenCollectedBelowPending(t *testing.T) {
	storage := feeTestStorage()
	seedPending(t, storage, 0, "pillar-a", 101)
	seedEpoch(t, storage, 0, 0)
	seedCollected(t, storage, 100)

	burn, err := settleNextFeeEpoch(storage, feeEpochLen, feeTestPillars())
	common.FailIfErr(t, err)
	if burn != nil {
		t.Fatalf("expected nil when the guard breaks, got %v", burn)
	}
	pending, err := definition.GetPendingFee(storage, 0, "pillar-a")
	common.FailIfErr(t, err)
	expectBig(t, "pending", pending.Amount, 101)
	if _, err := definition.GetFeeEpoch(storage, 0); err != nil {
		t.Fatalf("expected the head to stay queued: %v", err)
	}
	counters, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	expectBig(t, "burned", counters.TotalFeesBurned, 0)
	expectBig(t, "credited", counters.TotalFeesCredited, 0)
	expectBig(t, "deposit", depositOf(t, storage, feeTestAddress(0xA1)), 0)
}

func TestFeeGuardHolds(t *testing.T) {
	counters := func(collected, burned, credited, rewards int64) *definition.FeeCounters {
		return &definition.FeeCounters{
			TotalFeesCollected:    big.NewInt(collected),
			TotalFeesBurned:       big.NewInt(burned),
			TotalFeesCredited:     big.NewInt(credited),
			TotalRewardsCollected: big.NewInt(rewards),
		}
	}
	if !feeGuardHolds(counters(0, 0, 0, 0)) || !feeGuardHolds(counters(100, 30, 70, 70)) {
		t.Fatal("expected the guard to hold on balanced counters")
	}
	if feeGuardHolds(counters(100, 30, 71, 0)) {
		t.Fatal("expected burned+credited above collected to fail")
	}
	if feeGuardHolds(counters(100, 30, 70, 71)) {
		t.Fatal("expected rewards above credited to fail")
	}
}

func TestCollectFeeReward_PaysDepositAsContractSend(t *testing.T) {
	storage := feeTestStorage()
	caller := feeTestAddress(0xA1)
	deposit, err := definition.GetRewardDeposit(storage, &caller)
	common.FailIfErr(t, err)
	deposit.Znn = big.NewInt(70)
	deposit.Qsr = big.NewInt(999)
	common.FailIfErr(t, deposit.Save(storage))
	counters, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	counters.TotalFeesCollected = big.NewInt(100)
	counters.TotalFeesBurned = big.NewInt(30)
	counters.TotalFeesCredited = big.NewInt(70)
	common.FailIfErr(t, counters.Save(storage))

	blocks, err := collectFeeReward(storage, caller)
	common.FailIfErr(t, err)
	if len(blocks) != 1 {
		t.Fatalf("expected one block, got %d", len(blocks))
	}
	block := blocks[0]
	if block.ToAddress != caller || block.ToAddress == types.TokenContract {
		t.Fatalf("expected a send to the caller, got %v", block.ToAddress)
	}
	if block.Address != types.SettlementContract || block.TokenStandard != types.ZnnTokenStandard {
		t.Fatalf("unexpected block origin or token: %+v", block)
	}
	if block.Amount.Cmp(big.NewInt(70)) != 0 {
		t.Fatalf("amount: got %v want 70", block.Amount)
	}
	expectBig(t, "znn deposit", depositOf(t, storage, caller), 0)
	after, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	expectBig(t, "rewards collected", after.TotalRewardsCollected, 70)
}

func TestCollectFeeReward_NothingToWithdraw(t *testing.T) {
	storage := feeTestStorage()
	caller := feeTestAddress(0xA1)

	_, err := collectFeeReward(storage, caller)
	common.ExpectError(t, err, constants.ErrNothingToWithdraw)

	// a QSR-only deposit is ignored
	deposit, err := definition.GetRewardDeposit(storage, &caller)
	common.FailIfErr(t, err)
	deposit.Qsr = big.NewInt(50)
	common.FailIfErr(t, deposit.Save(storage))
	_, err = collectFeeReward(storage, caller)
	common.ExpectError(t, err, constants.ErrNothingToWithdraw)
}

func TestCollectFeeReward_GuardFaultWritesNothing(t *testing.T) {
	storage := feeTestStorage()
	caller := feeTestAddress(0xA1)
	deposit, err := definition.GetRewardDeposit(storage, &caller)
	common.FailIfErr(t, err)
	deposit.Znn = big.NewInt(70)
	common.FailIfErr(t, deposit.Save(storage))
	// credited counter is below the deposit, so collecting breaks the guard
	counters, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	counters.TotalFeesCollected = big.NewInt(100)
	counters.TotalFeesCredited = big.NewInt(10)
	common.FailIfErr(t, counters.Save(storage))

	blocks, err := collectFeeReward(storage, caller)
	common.ExpectError(t, err, constants.ErrSettlementFeeGuard)
	if blocks != nil {
		t.Fatalf("expected no blocks, got %d", len(blocks))
	}
	expectBig(t, "znn deposit", depositOf(t, storage, caller), 70)
	after, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	expectBig(t, "rewards collected", after.TotalRewardsCollected, 0)
}

func TestActiveExecutorPillar(t *testing.T) {
	storage := feeTestStorage()
	executor := feeTestAddress(0xE1)
	common.FailIfErr(t, (&definition.ExecutorSetMember{
		PillarName: "pillar-a", ExecutorAddress: executor, Status: definition.ExecutorStatusActive,
	}).Save(storage))

	set, err := definition.GetExecutorSet(storage)
	common.FailIfErr(t, err)
	member, err := activeExecutorPillar(set, feeTestPillars(), executor)
	common.FailIfErr(t, err)
	if member.PillarName != "pillar-a" {
		t.Fatalf("got %q want pillar-a", member.PillarName)
	}

	_, err = activeExecutorPillar(set, feeTestPillars(), feeTestAddress(0xE2))
	common.ExpectError(t, err, constants.ErrPermissionDenied)

	_, err = activeExecutorPillar(set, []*definition.PillarInfo{{Name: "pillar-b"}}, executor)
	common.ExpectError(t, err, constants.ErrPermissionDenied)
}

func TestActiveExecutorPillar_RejectsNonActiveStatus(t *testing.T) {
	storage := feeTestStorage()
	executor := feeTestAddress(0xE1)
	for _, status := range []uint8{1, 2} {
		common.FailIfErr(t, (&definition.ExecutorSetMember{
			PillarName: "pillar-a", ExecutorAddress: executor, Status: status,
		}).Save(storage))
		set, err := definition.GetExecutorSet(storage)
		common.FailIfErr(t, err)
		_, err = activeExecutorPillar(set, feeTestPillars(), executor)
		common.ExpectError(t, err, constants.ErrPermissionDenied)
	}
}

func TestBurnBlocks(t *testing.T) {
	if blocks := burnBlocks(nil); len(blocks) != 0 {
		t.Fatalf("expected no block for a nil burn, got %d", len(blocks))
	}
	if blocks := burnBlocks(big.NewInt(0)); len(blocks) != 0 {
		t.Fatalf("expected no block for a zero burn, got %d", len(blocks))
	}

	blocks := burnBlocks(big.NewInt(30))
	if len(blocks) != 1 {
		t.Fatalf("expected one block, got %d", len(blocks))
	}
	b := blocks[0]
	if b.Address != types.SettlementContract || b.ToAddress != types.TokenContract {
		t.Fatalf("expected Settlement to Token, got %v to %v", b.Address, b.ToAddress)
	}
	if b.BlockType != nom.BlockTypeContractSend || b.TokenStandard != types.ZnnTokenStandard {
		t.Fatalf("unexpected block type %d or token %v", b.BlockType, b.TokenStandard)
	}
	expectBig(t, "amount", b.Amount, 30)
	if !bytes.Equal(b.Data, definition.ABIToken.PackMethodPanic(definition.BurnMethodName)) {
		t.Fatal("expected the Burn call data")
	}
}

func TestBurnBlock_QSR(t *testing.T) {
	b := burnBlock(types.QsrTokenStandard, big.NewInt(7))
	if b.TokenStandard != types.QsrTokenStandard || b.Address != types.SettlementContract || b.ToAddress != types.TokenContract {
		t.Fatalf("unexpected block %+v", b)
	}
	expectBig(t, "amount", b.Amount, 7)
}

func znnAssetId() types.Hash { return definition.AssetIdFromZTS(types.ZnnTokenStandard) }
func qsrAssetId() types.Hash { return definition.AssetIdFromZTS(types.QsrTokenStandard) }

// testMomentum returns a momentum at height with a derived timestamp
// and hash.
func testMomentum(height uint64) *nom.Momentum {
	return &nom.Momentum{Height: height, TimestampUnix: 1700000000 + height, Hash: testHash(byte(height))}
}

// testSend returns a send block with a derived hash, address and
// plasma.
func testSend(b byte) *nom.AccountBlock {
	return &nom.AccountBlock{Hash: testHash(b), Address: feeTestAddress(b), TotalPlasma: 21000 + uint64(b)}
}

func TestAdmitInput_AssignsConsecutiveIndices(t *testing.T) {
	storage := feeTestStorage()
	saveTestDomains(t, storage, 1, 2)
	znn, qsr := znnAssetId(), qsrAssetId()

	common.FailIfErr(t, admitInput(storage, testMomentum(7), 1, testSend(1), nil, znn, big.NewInt(5), nil))
	common.FailIfErr(t, admitInput(storage, testMomentum(7), 1, testSend(2), nil, types.ZeroHash, nil, big.NewInt(2)))
	common.FailIfErr(t, admitInput(storage, testMomentum(7), 2, testSend(3), nil, qsr, big.NewInt(7), nil))
	common.FailIfErr(t, admitInput(storage, testMomentum(7), 1, testSend(4), nil, znn, big.NewInt(3), nil))

	want := []struct {
		domain  uint32
		ordinal uint64
		index   uint64
	}{{1, 0, 0}, {1, 1, 1}, {2, 0, 2}, {1, 2, 3}}
	for _, w := range want {
		o, err := definition.GetDomainInputOrdinal(storage, w.domain, w.ordinal)
		common.FailIfErr(t, err)
		if o.GlobalInputIndex != w.index {
			t.Fatalf("domain %d ordinal %d: expected global index %d, got %d", w.domain, w.ordinal, w.index, o.GlobalInputIndex)
		}
	}
	if _, err := definition.GetDomainInputOrdinal(storage, 2, 1); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no ordinal 1 for domain 2, got %v", err)
	}

	counter, err := definition.GetReceivedInputCounter(storage)
	common.FailIfErr(t, err)
	if counter.Count != 4 {
		t.Fatalf("expected counter 4, got %d", counter.Count)
	}
	for _, c := range []struct {
		domain uint32
		asset  types.Hash
		total  int64
	}{{1, znn, 8}, {2, qsr, 7}} {
		total, err := definition.GetCumulativeDepositTotal(storage, c.domain, c.asset)
		common.FailIfErr(t, err)
		if total.CumulativeDeposited.Cmp(big.NewInt(c.total)) != 0 {
			t.Fatalf("domain %d: expected cumulative %d, got %v", c.domain, c.total, total.CumulativeDeposited)
		}
	}
}

func TestAdmitInput_FoldsInputChain(t *testing.T) {
	storage := feeTestStorage()
	saveTestDomains(t, storage, 1, 2)

	common.FailIfErr(t, admitInput(storage, testMomentum(7), 1, testSend(1), []byte{0xA1}, types.ZeroHash, nil, nil))
	common.FailIfErr(t, admitInput(storage, testMomentum(7), 2, testSend(2), []byte{0xA2}, types.ZeroHash, nil, big.NewInt(50)))
	common.FailIfErr(t, admitInput(storage, testMomentum(8), 1, testSend(3), []byte{0xA3}, types.ZeroHash, nil, big.NewInt(300)))

	noConfig := types.NewHash(nil)
	d1a := definition.NextInputChainValue(types.ZeroHash, &definition.InputRecord{
		InputEncoding: []byte{0xA1}, GlobalInputIndex: 0, MomentumHeight: 7, MomentumTime: 1700000007, MomentumHash: testHash(7),
		L1Sender: feeTestAddress(1), UsedPlasma: 21001, RuntimeConfigHash: noConfig,
	})
	d2a := definition.NextInputChainValue(types.ZeroHash, &definition.InputRecord{
		InputEncoding: []byte{0xA2}, GlobalInputIndex: 1, MomentumHeight: 7, MomentumTime: 1700000007, MomentumHash: testHash(7),
		L1Sender: feeTestAddress(2), UsedPlasma: 21002, Fee: big.NewInt(50), RuntimeConfigHash: noConfig,
	})
	d1b := definition.NextInputChainValue(d1a, &definition.InputRecord{
		InputEncoding: []byte{0xA3}, GlobalInputIndex: 2, MomentumHeight: 8, MomentumTime: 1700000008, MomentumHash: testHash(8),
		L1Sender: feeTestAddress(3), UsedPlasma: 21003, Fee: big.NewInt(300), RuntimeConfigHash: noConfig,
	})

	for _, w := range []struct {
		domain  uint32
		ordinal uint64
		want    types.Hash
	}{{1, 0, d1a}, {1, 1, d1b}, {2, 0, d2a}} {
		o, err := definition.GetDomainInputOrdinal(storage, w.domain, w.ordinal)
		common.FailIfErr(t, err)
		if o.InputChainValueAfter != w.want {
			t.Fatalf("domain %d ordinal %d: chain value %s want %s", w.domain, w.ordinal, o.InputChainValueAfter, w.want)
		}
	}
	for _, w := range []struct {
		domain uint32
		want   types.Hash
	}{{1, d1b}, {2, d2a}} {
		head, err := definition.GetInputChainHead(storage, w.domain)
		common.FailIfErr(t, err)
		if head.Value != w.want {
			t.Fatalf("domain %d: head %s want %s", w.domain, head.Value, w.want)
		}
	}
}

func TestAdmitInput_RejectsExhaustedCounter(t *testing.T) {
	storage := feeTestStorage()
	common.FailIfErr(t, (&definition.ReceivedInputCounter{Count: math.MaxUint64}).Save(storage))

	if err := admitInput(storage, testMomentum(7), 1, testSend(1), nil, znnAssetId(), big.NewInt(5), nil); err != constants.ErrSettlementInputIndexExhausted {
		t.Fatalf("expected ErrSettlementInputIndexExhausted, got %v", err)
	}
	if _, err := definition.GetDomainInputOrdinal(storage, 1, 0); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no ordinal, got %v", err)
	}
	head, err := definition.GetInputChainHead(storage, 1)
	common.FailIfErr(t, err)
	if head.Value != types.ZeroHash {
		t.Fatalf("expected a zero head, got %s", head.Value)
	}
	total, err := definition.GetCumulativeDepositTotal(storage, 1, znnAssetId())
	common.FailIfErr(t, err)
	if total.CumulativeDeposited.Sign() != 0 {
		t.Fatalf("expected no cumulative total, got %v", total.CumulativeDeposited)
	}
	if _, _, err := definition.GetLastInputMomentum(storage, 1); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no last input momentum, got %v", err)
	}
}

func TestAdmitInput_MomentumInputOrdinals(t *testing.T) {
	storage := feeTestStorage()
	saveTestDomains(t, storage, 1, 2)

	steps := []struct {
		domain uint32
		height uint64
		send   byte
	}{{1, 7, 1}, {2, 7, 2}, {1, 7, 3}, {2, 8, 4}, {1, 8, 5}, {1, 8, 6}}
	for _, st := range steps {
		common.FailIfErr(t, admitInput(storage, testMomentum(st.height), st.domain, testSend(st.send), []byte{st.send}, types.ZeroHash, nil, nil))
	}

	noConfig := types.NewHash(nil)
	wantOrdinals := map[uint32][]uint32{1: {0, 1, 0, 1}, 2: {0, 0}}
	seen := map[uint32]int{}
	prev := map[uint32]types.Hash{}
	for i, st := range steps {
		n := seen[st.domain]
		seen[st.domain]++
		ordinal := wantOrdinals[st.domain][n]
		want := definition.NextInputChainValue(prev[st.domain], &definition.InputRecord{
			InputEncoding: []byte{st.send}, GlobalInputIndex: uint64(i), MomentumInputOrdinal: ordinal,
			MomentumHeight: st.height, MomentumTime: 1700000000 + st.height, MomentumHash: testHash(byte(st.height)),
			L1Sender: feeTestAddress(st.send), UsedPlasma: 21000 + uint64(st.send), RuntimeConfigHash: noConfig,
		})
		prev[st.domain] = want
		o, err := definition.GetDomainInputOrdinal(storage, st.domain, uint64(n))
		common.FailIfErr(t, err)
		if o.InputChainValueAfter != want {
			t.Fatalf("domain %d input %d: chain value %s want %s", st.domain, n, o.InputChainValueAfter, want)
		}
	}

	for _, w := range []struct {
		domain  uint32
		height  uint64
		ordinal uint32
	}{{1, 8, 1}, {2, 8, 0}} {
		height, ordinal, err := definition.GetLastInputMomentum(storage, w.domain)
		common.FailIfErr(t, err)
		if height != w.height || ordinal != w.ordinal {
			t.Fatalf("domain %d: last input momentum (%d, %d) want (%d, %d)", w.domain, height, ordinal, w.height, w.ordinal)
		}
	}
	if _, _, err := definition.GetLastInputMomentum(storage, 3); err != constants.ErrDataNonExistent {
		t.Fatalf("domain 3: got %v want ErrDataNonExistent", err)
	}
}

// The first input of a domain at a higher momentum height takes
// ordinal 0, whatever momenta passed in between.
func TestAdmitInput_OrdinalRestartsAfterMomentumWithoutDomainInput(t *testing.T) {
	storage := feeTestStorage()
	saveTestDomains(t, storage, 1, 2)

	steps := []struct {
		domain  uint32
		height  uint64
		send    byte
		ordinal uint32
	}{{1, 7, 1, 0}, {1, 7, 2, 1}, {2, 8, 3, 0}, {1, 9, 4, 0}, {1, 9, 5, 1}, {1, 30, 6, 0}}
	for _, st := range steps {
		common.FailIfErr(t, admitInput(storage, testMomentum(st.height), st.domain, testSend(st.send), []byte{st.send}, types.ZeroHash, nil, nil))
		height, ordinal, err := definition.GetLastInputMomentum(storage, st.domain)
		common.FailIfErr(t, err)
		if height != st.height || ordinal != st.ordinal {
			t.Fatalf("send %d: last input momentum (%d, %d) want (%d, %d)", st.send, height, ordinal, st.height, st.ordinal)
		}
	}
}

// An input at a momentum height below the domain's last input is
// refused and leaves the stored value, counters and chain untouched.
func TestAdmitInput_RefusesMomentumBelowLastInput(t *testing.T) {
	storage := feeTestStorage()
	saveTestDomains(t, storage, 1)
	common.FailIfErr(t, admitInput(storage, testMomentum(9), 1, testSend(1), []byte{1}, types.ZeroHash, nil, nil))

	err := admitInput(storage, testMomentum(8), 1, testSend(2), []byte{2}, types.ZeroHash, nil, nil)
	if err != constants.ErrSettlementInputMomentumOrder {
		t.Fatalf("got %v want ErrSettlementInputMomentumOrder", err)
	}
	height, ordinal, err := definition.GetLastInputMomentum(storage, 1)
	common.FailIfErr(t, err)
	if height != 9 || ordinal != 0 {
		t.Fatalf("last input momentum (%d, %d) want (9, 0)", height, ordinal)
	}
	counter, err := definition.GetDomainInputCounter(storage, 1)
	common.FailIfErr(t, err)
	if counter.Count != 1 {
		t.Fatalf("domain input counter %d want 1", counter.Count)
	}
}

func TestAdmitInput_RecordsRuntimeConfigAtTheReceive(t *testing.T) {
	storage := feeTestStorage()
	configX := (&definition.RuntimeConfig{MaxInputGas: 1}).Encode()
	configY := (&definition.RuntimeConfig{MaxInputGas: 2}).Encode()
	saveConfig := func(config []byte) {
		common.FailIfErr(t, (&definition.DomainRecord{DomainRecordKey: definition.DomainRecordKey{DomainId: 1}, RuntimeConfig: config}).Save(storage))
	}

	saveConfig(configX)
	common.FailIfErr(t, admitInput(storage, testMomentum(7), 1, testSend(1), []byte{0xA1}, types.ZeroHash, nil, nil))
	saveConfig(configY)
	common.FailIfErr(t, admitInput(storage, testMomentum(8), 1, testSend(2), []byte{0xA2}, types.ZeroHash, nil, nil))

	first := definition.NextInputChainValue(types.ZeroHash, &definition.InputRecord{
		InputEncoding: []byte{0xA1}, GlobalInputIndex: 0, MomentumHeight: 7, MomentumTime: 1700000007, MomentumHash: testHash(7),
		L1Sender: feeTestAddress(1), UsedPlasma: 21001, RuntimeConfigHash: types.NewHash(configX),
	})
	second := definition.NextInputChainValue(first, &definition.InputRecord{
		InputEncoding: []byte{0xA2}, GlobalInputIndex: 1, MomentumHeight: 8, MomentumTime: 1700000008, MomentumHash: testHash(8),
		L1Sender: feeTestAddress(2), UsedPlasma: 21002, RuntimeConfigHash: types.NewHash(configY),
	})
	for i, want := range []types.Hash{first, second} {
		o, err := definition.GetDomainInputOrdinal(storage, 1, uint64(i))
		common.FailIfErr(t, err)
		if o.InputChainValueAfter != want {
			t.Fatalf("input %d: chain value %s want %s", i, o.InputChainValueAfter, want)
		}
	}
	if types.NewHash(configX) == types.NewHash(configY) {
		t.Fatal("the two runtime configs hash alike")
	}
}

func TestSaveCustodyCounters_Invariant(t *testing.T) {
	storage := feeTestStorage()
	asset := znnAssetId()
	counters := func(deposited, reserve, released int64) *definition.ConservationCounters {
		return &definition.ConservationCounters{
			DomainId:                 1,
			AssetId:                  asset,
			TotalDeposited:           big.NewInt(deposited),
			PendingWithdrawalReserve: big.NewInt(reserve),
			TotalReleased:            big.NewInt(released),
		}
	}

	common.FailIfErr(t, saveCustodyCounters(storage, counters(100, 100, 0)))

	for _, c := range []*definition.ConservationCounters{
		counters(100, 101, 0),
		counters(100, 0, 101),
		counters(100, 41, 60),
	} {
		if err := saveCustodyCounters(storage, c); err != constants.ErrSettlementConservationViolated {
			t.Fatalf("expected ErrSettlementConservationViolated, got %v", err)
		}
		stored, err := definition.GetConservationCounters(storage, 1, asset)
		common.FailIfErr(t, err)
		if stored.PendingWithdrawalReserve.Cmp(big.NewInt(100)) != 0 || stored.TotalReleased.Sign() != 0 {
			t.Fatalf("expected stored counters unchanged, got %+v", stored)
		}
	}
}

const conformanceAssetFlowHex = "000000020000000000000000000000000000000000000000000004066318c6318c6318c6" +
	"000000000000000000000000000000000000000000000000000000000000000a" +
	"0000000000000000000000000000000000000000000000000000000000000001" +
	"0000000000000000000000000000000000000000000014e66318c6318c6318c6" +
	"0000000000000000000000000000000000000000000000000000000000000000" +
	"0000000000000000000000000000000000000000000000000000000000000002"

var conformanceAsset = types.HexToHashPanic("0000000000000000000000000000000000000000000004066318c6318c6318c6")

func flowEntry(asset types.Hash, credit, debit int64) []byte {
	out := append([]byte{}, asset[:]...)
	for _, v := range []int64{credit, debit} {
		var word [32]byte
		new(big.Int).SetInt64(v).FillBytes(word[:])
		out = append(out, word[:]...)
	}
	return out
}

func flowSummary(entries ...[]byte) []byte {
	out := []byte{0, 0, 0, byte(len(entries))}
	for _, e := range entries {
		out = append(out, e...)
	}
	return out
}

func TestDecodeAssetFlowSummary_ConformanceSummary(t *testing.T) {
	summary, err := hex.DecodeString(conformanceAssetFlowHex)
	common.FailIfErr(t, err)
	if len(summary) != 196 {
		t.Fatalf("expected 196 bytes, got %d", len(summary))
	}
	entries, err := decodeAssetFlowSummary(summary)
	common.FailIfErr(t, err)
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}
	if entries[0].AssetId != conformanceAsset || entries[0].DepositCredit.Cmp(big.NewInt(10)) != 0 || entries[0].WithdrawalDebit.Cmp(big.NewInt(1)) != 0 {
		t.Fatalf("unexpected first entry %+v", entries[0])
	}
	if entries[1].AssetId != znnAssetId() || entries[1].DepositCredit.Sign() != 0 || entries[1].WithdrawalDebit.Cmp(big.NewInt(2)) != 0 {
		t.Fatalf("unexpected second entry %+v", entries[1])
	}
}

func TestDecodeAssetFlowSummary_EmptySummary(t *testing.T) {
	entries, err := decodeAssetFlowSummary([]byte{0, 0, 0, 0})
	common.FailIfErr(t, err)
	if len(entries) != 0 {
		t.Fatalf("expected no entries, got %d", len(entries))
	}
}

func TestDecodeAssetFlowSummary_Rejects(t *testing.T) {
	znn, qsr := znnAssetId(), qsrAssetId()

	many := []byte{0, 0, 0, 17}
	for i := 0; i < 17; i++ {
		var asset types.Hash
		copy(asset[22:], []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, byte(i + 1)})
		many = append(many, flowEntry(asset, 1, 0)...)
	}
	var nonCanonical types.Hash
	nonCanonical[0] = 1
	copy(nonCanonical[22:], types.ZnnTokenStandard.Bytes())

	valid := flowSummary(flowEntry(qsr, 10, 0))
	cases := []struct {
		name    string
		summary []byte
	}{
		{"entries out of order", flowSummary(flowEntry(znn, 2, 0), flowEntry(qsr, 10, 0))},
		{"duplicate asset", flowSummary(flowEntry(qsr, 10, 0), flowEntry(qsr, 10, 0))},
		{"too many entries", many},
		{"entry with both amounts zero", flowSummary(flowEntry(qsr, 0, 0))},
		{"non-canonical asset id", flowSummary(flowEntry(nonCanonical, 1, 0))},
		{"trailing byte", append(append([]byte{}, valid...), 0)},
		{"truncated entry", valid[:len(valid)-1]},
		{"shorter than the count", []byte{0, 0}},
	}
	for _, c := range cases {
		if _, err := decodeAssetFlowSummary(c.summary); err != constants.ErrSettlementInvalidAssetFlow {
			t.Fatalf("%s: expected ErrSettlementInvalidAssetFlow, got %v", c.name, err)
		}
	}
}

func TestInputEncodings_MatchConformanceElements(t *testing.T) {
	elements := conformanceElements(t)

	call := callL2InputEncoding(testHash(0x10), &SettlementCallL2Param{TargetContract: testHash(0x11), PlasmaLimit: 100, Payload: []byte("call")}, znnAssetId(), big.NewInt(1))
	if !bytes.Equal(call, elements[0]) {
		t.Fatalf("CallL2 encoding:\n got %x\nwant %x", call, elements[0])
	}
	deposit := depositInputEncoding(testHash(0x12), &SettlementDepositParam{TargetContract: testHash(0x13), PlasmaLimit: 200}, qsrAssetId(), big.NewInt(2))
	if !bytes.Equal(deposit, elements[1]) {
		t.Fatalf("Deposit encoding:\n got %x\nwant %x", deposit, elements[1])
	}
	buy := buyStorageInputEncoding(testHash(0x22), &SettlementBuyStorageParam{ContractId: testHash(0x23), Bytes: 4096})
	if !bytes.Equal(buy, elements[7]) {
		t.Fatalf("BuyStorage encoding:\n got %x\nwant %x", buy, elements[7])
	}

	valueLess := callL2InputEncoding(testHash(0x10), &SettlementCallL2Param{TargetContract: testHash(0x11), PlasmaLimit: 100}, types.ZeroHash, nil)
	if len(valueLess) != 141 || !bytes.Equal(valueLess[73:141], make([]byte, 68)) {
		t.Fatalf("value-less CallL2 encoding: length %d, bytes [73:141] %x", len(valueLess), valueLess[73:])
	}
}

// ============================================================================
// Chunked-input records and payload fee
// ============================================================================

func testHash(b byte) types.Hash {
	var h types.Hash
	for i := range h {
		h[i] = b
	}
	return h
}

// seedChunkedInputRecord stores a header with chunkCount chunks and one chunk
// entry for each index in filled.
func seedChunkedInputRecord(t *testing.T, storage db.DB, caller types.Address, startHeight uint64, chunkCount uint32, filled ...int) *definition.ChunkedInputRecord {
	t.Helper()
	record := &definition.ChunkedInputRecord{
		ChunkedInputRecordKey: definition.ChunkedInputRecordKey{DomainId: 1, Caller: caller, PayloadHash: testHash(0xC0)},
		TargetContract:        testHash(0xD0),
		PlasmaLimit:           5000,
		TotalSize:             100,
		ChunkCount:            chunkCount,
		StartHeight:           startHeight,
		ReceivedCount:         uint32(len(filled)),
	}
	common.FailIfErr(t, record.Save(storage))
	for _, i := range filled {
		chunk := &definition.ChunkedInputChunk{
			ChunkedInputChunkKey: definition.ChunkedInputChunkKey{ChunkedInputRecordKey: record.ChunkedInputRecordKey, StartHeight: startHeight, ChunkIndex: uint32(i)},
			ChunkHash:            testHash(byte(0x10 + i)),
		}
		common.FailIfErr(t, chunk.Save(storage))
	}
	return record
}

func expectErr(t *testing.T, label string, got, want error) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: got error %v want %v", label, got, want)
	}
}

func TestGetLiveChunkedInputRecord_AbsentAndOtherCaller(t *testing.T) {
	storage := feeTestStorage()
	payloadHash := testHash(0xC0)
	_, err := getLiveChunkedInputRecord(storage, 1, feeTestAddress(0x0A), payloadHash, 10)
	expectErr(t, "absent", err, constants.ErrDataNonExistent)

	seedChunkedInputRecord(t, storage, feeTestAddress(0x0A), 10, 1)
	record, err := getLiveChunkedInputRecord(storage, 1, feeTestAddress(0x0A), payloadHash, 10)
	common.FailIfErr(t, err)
	if record.StartHeight != 10 {
		t.Fatalf("unexpected record %+v", record)
	}
	_, err = getLiveChunkedInputRecord(storage, 1, feeTestAddress(0x0B), payloadHash, 10)
	expectErr(t, "other caller", err, constants.ErrDataNonExistent)
	_, err = getLiveChunkedInputRecord(storage, 2, feeTestAddress(0x0A), payloadHash, 10)
	expectErr(t, "other domain", err, constants.ErrDataNonExistent)
}

func TestGetLiveChunkedInputRecord_ExpiryBoundary(t *testing.T) {
	storage := feeTestStorage()
	caller := feeTestAddress(0x0A)
	seedChunkedInputRecord(t, storage, caller, 100, 1)
	payloadHash := testHash(0xC0)

	_, err := getLiveChunkedInputRecord(storage, 1, caller, payloadHash, 100+constants.ChunkedInputExpiryWindow-1)
	common.FailIfErr(t, err)
	_, err = getLiveChunkedInputRecord(storage, 1, caller, payloadHash, 100+constants.ChunkedInputExpiryWindow)
	expectErr(t, "at expiry height", err, constants.ErrDataNonExistent)
	_, err = getLiveChunkedInputRecord(storage, 1, caller, payloadHash, 100+constants.ChunkedInputExpiryWindow+5)
	expectErr(t, "after expiry height", err, constants.ErrDataNonExistent)
}

func TestConsumeChunkedInputRecord_Rejections(t *testing.T) {
	storage := feeTestStorage()
	caller := feeTestAddress(0x0A)
	payloadHash := testHash(0xC0)
	seedChunkedInputRecord(t, storage, caller, 10, 3, 0, 2)

	_, _, err := consumeChunkedInputRecord(storage, 1, feeTestAddress(0x0B), payloadHash, 11)
	expectErr(t, "other caller", err, constants.ErrDataNonExistent)
	_, _, err = consumeChunkedInputRecord(storage, 1, caller, payloadHash, 11)
	expectErr(t, "missing chunk", err, constants.ErrForbiddenParam)
	_, _, err = consumeChunkedInputRecord(storage, 1, caller, payloadHash, 10+constants.ChunkedInputExpiryWindow)
	expectErr(t, "expired", err, constants.ErrDataNonExistent)

	record, err := definition.GetChunkedInputRecord(storage, 1, caller, payloadHash)
	common.FailIfErr(t, err)
	if record.StartHeight != 10 {
		t.Fatalf("expected the record to stay stored, got %+v", record)
	}
}

func TestConsumeChunkedInputRecord_ReturnsAndDeletes(t *testing.T) {
	storage := feeTestStorage()
	caller := feeTestAddress(0x0A)
	payloadHash := testHash(0xC0)
	seedChunkedInputRecord(t, storage, caller, 10, 3, 0, 1, 2)

	record, chunksHash, err := consumeChunkedInputRecord(storage, 1, caller, payloadHash, 11)
	common.FailIfErr(t, err)
	wantHash := types.BytesToHashPanic(crypto.Hash(testHash(0x10).Bytes(), testHash(0x11).Bytes(), testHash(0x12).Bytes()))
	if chunksHash != wantHash {
		t.Fatalf("chunks hash %s want %s", chunksHash, wantHash)
	}
	if record.ChunkCount != 3 || record.TotalSize != 100 || record.Caller != caller {
		t.Fatalf("unexpected record %+v", record)
	}
	_, err = definition.GetChunkedInputRecord(storage, 1, caller, payloadHash)
	expectErr(t, "after consume", err, constants.ErrDataNonExistent)
	_, _, err = consumeChunkedInputRecord(storage, 1, caller, payloadHash, 11)
	expectErr(t, "second consume", err, constants.ErrDataNonExistent)
	for i := uint32(0); i < 3; i++ {
		_, err = definition.GetChunkedInputChunk(storage, definition.ChunkedInputChunkKey{ChunkedInputRecordKey: record.ChunkedInputRecordKey, StartHeight: 10, ChunkIndex: i})
		expectErr(t, "chunk after consume", err, constants.ErrDataNonExistent)
	}
}

func enqueueSeed(t *testing.T, storage db.DB, record *definition.ChunkedInputRecord) {
	t.Helper()
	common.FailIfErr(t, definition.EnqueueChunkedInputStart(storage, &definition.ChunkedInputStartQueueEntry{
		DomainId:    record.DomainId,
		Caller:      record.Caller,
		PayloadHash: record.PayloadHash,
		StartHeight: record.StartHeight,
	}))
}

func hasChunkedInputRecord(t *testing.T, storage db.DB, caller types.Address) bool {
	t.Helper()
	_, err := definition.GetChunkedInputRecord(storage, 1, caller, testHash(0xC0))
	if err == constants.ErrDataNonExistent {
		return false
	}
	common.FailIfErr(t, err)
	return true
}

func hasChunkedInputChunk(t *testing.T, storage db.DB, caller types.Address, startHeight uint64, index uint32) bool {
	t.Helper()
	key := definition.ChunkedInputChunkKey{
		ChunkedInputRecordKey: definition.ChunkedInputRecordKey{DomainId: 1, Caller: caller, PayloadHash: testHash(0xC0)},
		StartHeight:           startHeight,
		ChunkIndex:            index,
	}
	_, err := definition.GetChunkedInputChunk(storage, key)
	if err == constants.ErrDataNonExistent {
		return false
	}
	common.FailIfErr(t, err)
	return true
}

func queueHead(t *testing.T, storage db.DB) (uint64, uint64) {
	t.Helper()
	meta, err := definition.GetChunkedInputStartQueueMeta(storage)
	common.FailIfErr(t, err)
	return meta.Head, meta.Tail
}

func TestSweepExpiredChunkedInputStarts_DrainsTwoPerStart(t *testing.T) {
	storage := feeTestStorage()
	w := uint64(constants.ChunkedInputExpiryWindow)
	for i := 0; i < 5; i++ {
		enqueueSeed(t, storage, seedChunkedInputRecord(t, storage, feeTestAddress(byte(0x0A+i)), 10, 2, 0))
	}
	for n := 1; n <= 3; n++ {
		common.FailIfErr(t, sweepExpiredChunkedInputStarts(storage, 10+w))
		head, _ := queueHead(t, storage)
		want := 2 * n
		if want > 5 {
			want = 5
		}
		if head != uint64(want) {
			t.Fatalf("call %d: head %d want %d", n, head, want)
		}
		for i := 0; i < 5; i++ {
			caller := feeTestAddress(byte(0x0A + i))
			swept := i < want
			if hasChunkedInputRecord(t, storage, caller) == swept || hasChunkedInputChunk(t, storage, caller, 10, 0) == swept {
				t.Fatalf("call %d: caller %d swept=%v mismatch", n, i, swept)
			}
		}
	}
	common.FailIfErr(t, sweepExpiredChunkedInputStarts(storage, 10+w))
	head, tail := queueHead(t, storage)
	if head != 5 || tail != 5 {
		t.Fatalf("head %d tail %d, want 5 5", head, tail)
	}
	_, err := definition.PeekChunkedInputStart(storage)
	expectErr(t, "peek drained", err, constants.ErrDataNonExistent)
}

func TestSweepExpiredChunkedInputStarts_StopsAtFirstUnexpired(t *testing.T) {
	storage := feeTestStorage()
	w := uint64(constants.ChunkedInputExpiryWindow)
	a, b := feeTestAddress(0x0A), feeTestAddress(0x0B)
	enqueueSeed(t, storage, seedChunkedInputRecord(t, storage, a, 10, 1))
	enqueueSeed(t, storage, seedChunkedInputRecord(t, storage, b, 11, 1))

	common.FailIfErr(t, sweepExpiredChunkedInputStarts(storage, 10+w-1))
	if head, _ := queueHead(t, storage); head != 0 || !hasChunkedInputRecord(t, storage, a) {
		t.Fatalf("expected nothing removed, head %d", head)
	}
	common.FailIfErr(t, sweepExpiredChunkedInputStarts(storage, 10+w))
	if head, _ := queueHead(t, storage); head != 1 {
		t.Fatalf("head %d want 1", head)
	}
	if hasChunkedInputRecord(t, storage, a) || !hasChunkedInputRecord(t, storage, b) {
		t.Fatal("expected only A removed")
	}
}

func TestSweepExpiredChunkedInputStarts_ConsumedRecordLeavesNothing(t *testing.T) {
	storage := feeTestStorage()
	w := uint64(constants.ChunkedInputExpiryWindow)
	a := feeTestAddress(0x0A)
	enqueueSeed(t, storage, seedChunkedInputRecord(t, storage, a, 10, 2, 0, 1))
	_, _, err := consumeChunkedInputRecord(storage, 1, a, testHash(0xC0), 11)
	common.FailIfErr(t, err)

	common.FailIfErr(t, sweepExpiredChunkedInputStarts(storage, 10+w))
	if head, _ := queueHead(t, storage); head != 1 {
		t.Fatalf("head %d want 1", head)
	}
	if hasChunkedInputRecord(t, storage, a) || hasChunkedInputChunk(t, storage, a, 10, 0) || hasChunkedInputChunk(t, storage, a, 10, 1) {
		t.Fatal("expected no header and no chunk entries")
	}
}

func TestSweepExpiredChunkedInputStarts_KeepsRestartedRecord(t *testing.T) {
	storage := feeTestStorage()
	w := uint64(constants.ChunkedInputExpiryWindow)
	a := feeTestAddress(0x0A)
	enqueueSeed(t, storage, seedChunkedInputRecord(t, storage, a, 10, 2, 0))
	enqueueSeed(t, storage, seedChunkedInputRecord(t, storage, a, 10+w, 2, 0))

	common.FailIfErr(t, sweepExpiredChunkedInputStarts(storage, 10+w))
	if head, _ := queueHead(t, storage); head != 1 {
		t.Fatalf("head %d want 1", head)
	}
	record, err := definition.GetChunkedInputRecord(storage, 1, a, testHash(0xC0))
	common.FailIfErr(t, err)
	if record.StartHeight != 10+w || record.ReceivedCount != 1 {
		t.Fatalf("unexpected record %+v", record)
	}
	if !hasChunkedInputChunk(t, storage, a, 10+w, 0) || hasChunkedInputChunk(t, storage, a, 10, 0) {
		t.Fatal("expected the restart's chunk kept and the predecessor's chunk gone")
	}
}

// chunkedInputContext serves a chunked-input receive from a storage and a
// frontier height; the receive reads nothing else from the context.
type chunkedInputContext struct {
	vm_context.AccountVmContext
	storage db.DB
	height  uint64
}

func (c *chunkedInputContext) Storage() db.DB { return c.storage }
func (c *chunkedInputContext) GetFrontierMomentum() (*nom.Momentum, error) {
	return &nom.Momentum{Height: c.height}, nil
}

// chunkedInputBase returns a storage holding domain 1 with the given
// runtime bounds, a Periphery config with payload price 3 and a complete
// two-chunk record of the starter at height 10.
func chunkedInputBase(t *testing.T, maxInputGas uint64, maxChunkedPayload uint32) (db.DB, types.Address) {
	t.Helper()
	base := feeTestStorage()
	starter := feeTestAddress(0x0D)
	seedChunkedInputRecord(t, base, starter, 10, 2, 0, 1)
	runtimeConfig := &definition.RuntimeConfig{MaxInputGas: maxInputGas, MaxChunkedPayload: maxChunkedPayload}
	domain := &definition.DomainRecord{
		DomainRecordKey: definition.DomainRecordKey{DomainId: 1},
		DomainClass:     1,
		RuntimeConfig:   runtimeConfig.Encode(),
	}
	common.FailIfErr(t, domain.Save(base))
	common.FailIfErr(t, (&definition.PeripheryConfig{ZnnPerByteOfPayload: big.NewInt(3), ZnnPerByteOfState: big.NewInt(1)}).Save(base))
	return base, starter
}

func chunkedInputFinalizeSend(t *testing.T, from types.Address, zts types.ZenonTokenStandard, amount int64) *nom.AccountBlock {
	t.Helper()
	data, err := definition.ABISettlement.PackMethod(definition.SettlementChunkedInputFinalizeMethodName, uint32(1), testHash(0xC0))
	common.FailIfErr(t, err)
	return &nom.AccountBlock{Address: from, TokenStandard: zts, Amount: big.NewInt(amount), Data: data}
}

// The chain value of a finalize input depends on every stored chunk
// hash.
func TestChunkedInputFinalize_ChainBindsChunkHashes(t *testing.T) {
	method := &SettlementChunkedInputFinalizeMethod{MethodName: definition.SettlementChunkedInputFinalizeMethodName}
	run := func(altered bool) (types.Hash, types.Address) {
		base, starter := chunkedInputBase(t, constants.MaxInputGas, 262144)
		if altered {
			chunk := &definition.ChunkedInputChunk{
				ChunkedInputChunkKey: definition.ChunkedInputChunkKey{
					ChunkedInputRecordKey: definition.ChunkedInputRecordKey{DomainId: 1, Caller: starter, PayloadHash: testHash(0xC0)},
					StartHeight:           10,
					ChunkIndex:            1,
				},
				ChunkHash: testHash(0x99),
			}
			common.FailIfErr(t, chunk.Save(base))
		}
		attempt := db.DisableNotFound(base.Snapshot())
		_, err := method.ReceiveBlock(&chunkedInputContext{storage: attempt, height: 11}, chunkedInputFinalizeSend(t, starter, types.ZnnTokenStandard, 300))
		common.FailIfErr(t, err)
		o, err := definition.GetDomainInputOrdinal(attempt, 1, 0)
		common.FailIfErr(t, err)
		return o.InputChainValueAfter, starter
	}
	plain, starter := run(false)
	altered, _ := run(true)
	if plain == altered {
		t.Fatal("changing a stored chunk hash left the chain value unchanged")
	}

	header := &definition.ChunkedInputRecord{
		ChunkedInputRecordKey: definition.ChunkedInputRecordKey{DomainId: 1, Caller: starter, PayloadHash: testHash(0xC0)},
		TargetContract:        testHash(0xD0),
		PlasmaLimit:           5000,
		TotalSize:             100,
	}
	chunksHash := types.BytesToHashPanic(crypto.Hash(testHash(0x10).Bytes(), testHash(0x11).Bytes()))
	runtimeConfig := (&definition.RuntimeConfig{MaxInputGas: constants.MaxInputGas, MaxChunkedPayload: 262144}).Encode()
	want := definition.NextInputChainValue(types.ZeroHash, &definition.InputRecord{
		InputEncoding:     header.InputEncoding(types.ZeroHash, chunksHash),
		GlobalInputIndex:  0,
		MomentumHeight:    11,
		L1Sender:          starter,
		Fee:               big.NewInt(300),
		RuntimeConfigHash: types.NewHash(runtimeConfig),
	})
	if plain != want {
		t.Fatalf("chain value %s want %s", plain, want)
	}
}

// A finalize whose input index is exhausted fails after the record is
// consumed. The receive runs on a snapshot, which the caller drops when
// the receive fails, so the base storage keeps the record and its chunk
// entries.
func TestChunkedInputFinalize_ExhaustedInputIndexKeepsRecord(t *testing.T) {
	base, starter := chunkedInputBase(t, constants.MaxInputGas, 262144)
	common.FailIfErr(t, (&definition.ReceivedInputCounter{Count: math.MaxUint64}).Save(base))

	method := &SettlementChunkedInputFinalizeMethod{MethodName: definition.SettlementChunkedInputFinalizeMethodName}
	attempt := db.DisableNotFound(base.Snapshot())
	_, err := method.ReceiveBlock(&chunkedInputContext{storage: attempt, height: 11}, chunkedInputFinalizeSend(t, starter, types.ZnnTokenStandard, 300))
	expectErr(t, "exhausted finalize", err, constants.ErrSettlementInputIndexExhausted)

	if !hasChunkedInputRecord(t, base, starter) {
		t.Fatal("header missing after the rejected finalize")
	}
	for chunk := uint32(0); chunk < 2; chunk++ {
		if !hasChunkedInputChunk(t, base, starter, 10, chunk) {
			t.Fatalf("chunk %d missing after the rejected finalize", chunk)
		}
	}
	if got := collectedOf(t, base); got.Sign() != 0 {
		t.Fatalf("expected no fee collected, got %s", got)
	}
	counter, err := definition.GetReceivedInputCounter(base)
	common.FailIfErr(t, err)
	if counter.Count != math.MaxUint64 {
		t.Fatalf("expected the counter unchanged, got %d", counter.Count)
	}
}

func TestChunkedInput_ReceiveRejections(t *testing.T) {
	finalize := &SettlementChunkedInputFinalizeMethod{MethodName: definition.SettlementChunkedInputFinalizeMethodName}
	chunk := &SettlementChunkedInputChunkMethod{MethodName: definition.SettlementChunkedInputChunkMethodName}

	t.Run("finalize record plasma limit above the domain's", func(t *testing.T) {
		base, starter := chunkedInputBase(t, 4999, 262144)
		attempt := db.DisableNotFound(base.Snapshot())
		_, err := finalize.ReceiveBlock(&chunkedInputContext{storage: attempt, height: 11}, chunkedInputFinalizeSend(t, starter, types.ZnnTokenStandard, 300))
		expectErr(t, "plasma limit", err, constants.ErrForbiddenParam)
	})
	t.Run("finalize record total size above the domain's", func(t *testing.T) {
		base, starter := chunkedInputBase(t, constants.MaxInputGas, 99)
		attempt := db.DisableNotFound(base.Snapshot())
		_, err := finalize.ReceiveBlock(&chunkedInputContext{storage: attempt, height: 11}, chunkedInputFinalizeSend(t, starter, types.ZnnTokenStandard, 300))
		expectErr(t, "total size", err, constants.ErrForbiddenParam)
	})
	t.Run("finalize with a QSR attachment", func(t *testing.T) {
		base, starter := chunkedInputBase(t, 4999, 262144)
		attempt := db.DisableNotFound(base.Snapshot())
		_, err := finalize.ReceiveBlock(&chunkedInputContext{storage: attempt, height: 11}, chunkedInputFinalizeSend(t, starter, types.QsrTokenStandard, 300))
		expectErr(t, "QSR attachment", err, constants.ErrInvalidTokenOrAmount)
	})
	t.Run("chunk hash that does not match the chunk data", func(t *testing.T) {
		base, starter := chunkedInputBase(t, 4999, 262144)
		attempt := db.DisableNotFound(base.Snapshot())
		data, err := definition.ABISettlement.PackMethod(definition.SettlementChunkedInputChunkMethodName,
			uint32(1), testHash(0xC0), uint32(0), testHash(0x01), []byte("chunk"))
		common.FailIfErr(t, err)
		send := &nom.AccountBlock{Address: starter, Amount: big.NewInt(0), Data: data}
		_, err = chunk.ReceiveBlock(&chunkedInputContext{storage: attempt, height: 11}, send)
		expectErr(t, "chunk hash", err, constants.ErrForbiddenParam)
	})
}

func feeBlock(zts types.ZenonTokenStandard, amount int64) *nom.AccountBlock {
	return &nom.AccountBlock{TokenStandard: zts, Amount: big.NewInt(amount)}
}

func collectedOf(t *testing.T, storage db.DB) *big.Int {
	t.Helper()
	counters, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	return counters.TotalFeesCollected
}

func TestChargePayloadFee_NoPeripheryConfig(t *testing.T) {
	storage := feeTestStorage()
	_, err := chargePayloadFee(storage, 100, feeBlock(types.ZnnTokenStandard, 100))
	expectErr(t, "no config", err, constants.ErrDataNonExistent)
	expectBig(t, "collected", collectedOf(t, storage), 0)
}

func TestChargePayloadFee_RejectsWrongTokenOrAmount(t *testing.T) {
	storage := feeTestStorage()
	common.FailIfErr(t, (&definition.PeripheryConfig{ZnnPerByteOfPayload: big.NewInt(3), ZnnPerByteOfState: big.NewInt(1)}).Save(storage))
	// fee = 100 * 3 = 300
	for _, tc := range []struct {
		name string
		blk  *nom.AccountBlock
	}{
		{"qsr right amount", feeBlock(types.QsrTokenStandard, 300)},
		{"znn one short", feeBlock(types.ZnnTokenStandard, 299)},
		{"znn one over", feeBlock(types.ZnnTokenStandard, 301)},
		{"znn zero", feeBlock(types.ZnnTokenStandard, 0)},
	} {
		_, err := chargePayloadFee(storage, 100, tc.blk)
		expectErr(t, tc.name, err, constants.ErrInvalidTokenOrAmount)
		expectBig(t, tc.name+" collected", collectedOf(t, storage), 0)
	}
}

func TestChargePayloadFee_ExactFeeIsCollected(t *testing.T) {
	storage := feeTestStorage()
	common.FailIfErr(t, (&definition.PeripheryConfig{ZnnPerByteOfPayload: big.NewInt(3), ZnnPerByteOfState: big.NewInt(1)}).Save(storage))
	seedCollected(t, storage, 50)

	fee, err := chargePayloadFee(storage, 100, feeBlock(types.ZnnTokenStandard, 300))
	common.FailIfErr(t, err)
	expectBig(t, "fee", fee, 300)
	expectBig(t, "collected", collectedOf(t, storage), 350)

	fee, err = chargePayloadFee(storage, 1, feeBlock(types.ZnnTokenStandard, 3))
	common.FailIfErr(t, err)
	expectBig(t, "second fee", fee, 3)
	expectBig(t, "second collected", collectedOf(t, storage), 353)
}

// ============================================================================
// SubmitBatch
// ============================================================================

// phase1CommitmentHex is the Phase 1 (protocol_version 1) commitment vector, which Settlement rejects.
const phase1CommitmentHex = "00010001000100010001000100020001000100000001000000000000006400000000000000000000000000000005010101010101010101010101010101010101010101010101010101010101010102020202020202020202020202020202020202020202020202020202020202020303030303030303030303030303030303030303030303030303030303030303040404040404040404040404040404040404040404040404040404040404040405050505050505050505050505050505050505050505050505050505050505050606060606060606060606060606060606060606060606060606060606060606070707070707070707070707070707070707070707070707070707070707070700eeee0000000000000000000000000000000000000000000000003039000000020000000000000000000000000000000000000000000004066318c6318c6318c6000000000000000000000000000000000000000000000000000000000000000a00000000000000000000000000000000000000000000000000000000000000010000000000000000000000000000000000000000000014e66318c6318c6318c60000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000200000000"

// conformanceCommitmentV2Hex is a protocol_version 2 commitment carrying
// the Phase 1 commitment vector's values without inputRoot and
// eventRoot, and a feeTotal of 300.
var conformanceCommitmentV2Hex = "0002" + "0001" + "0001" + // protocol, outbox, damode versions
	"00000001" + // domainId
	"0000000000000064" + // batchId
	"0000000000000000" + "0000000000000005" + // firstInputSeq, lastInputSeq
	strings.Repeat("01", 32) + strings.Repeat("02", 32) + // preStateRoot, postStateRoot
	strings.Repeat("04", 32) + strings.Repeat("06", 32) + strings.Repeat("07", 32) + // receiptRoot, outboxRoot, DAHash
	"00" + // DAMode
	"eeee" + strings.Repeat("00", 18) + // executorId
	"0000000000003039" + // submittedAtHeight
	conformanceAssetFlowHex +
	strings.Repeat("00", 30) + "012c" + // feeTotal
	"00000000" // proofData, zero length

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	common.FailIfErr(t, err)
	return b
}

func TestDecodeBatchCommitment_DecodesV2Vector(t *testing.T) {
	b := mustHex(t, conformanceCommitmentV2Hex)
	if len(b) != 455 {
		t.Fatalf("vector length %d want 455", len(b))
	}
	entry, executor, height, err := decodeBatchCommitment(b)
	common.FailIfErr(t, err)

	if entry.DomainId != 1 || entry.BatchId != 100 || entry.FirstInputSeq != 0 || entry.LastInputSeq != 5 {
		t.Fatalf("unexpected key or bounds %+v", entry)
	}
	if entry.ProtocolVersion != 2 || entry.DaMode != 0 {
		t.Fatalf("unexpected version %d or mode %d", entry.ProtocolVersion, entry.DaMode)
	}
	for i, h := range []types.Hash{entry.PreStateRoot, entry.PostStateRoot, entry.ReceiptRoot, entry.OutboxRoot, entry.DaHash} {
		if want := testHash([]byte{1, 2, 4, 6, 7}[i]); h != want {
			t.Fatalf("hash %d: got %v", i, h)
		}
	}
	var wantExecutor types.Address
	wantExecutor[0], wantExecutor[1] = 0xee, 0xee
	if executor != wantExecutor || height != 12345 {
		t.Fatalf("unexpected executor %v or height %d", executor, height)
	}
	if !bytes.Equal(entry.AssetFlowSummary, mustHex(t, conformanceAssetFlowHex)) {
		t.Fatalf("unexpected summary %x", entry.AssetFlowSummary)
	}
	expectBig(t, "feeTotal", entry.FeeTotal, 300)
	if len(entry.ProofData) != 0 || entry.ProofData == nil {
		t.Fatalf("unexpected proofData %v", entry.ProofData)
	}

	for i := 419; i < 451; i++ {
		b[i] = 0xff
	}
	entry, _, _, err = decodeBatchCommitment(b)
	common.FailIfErr(t, err)
	if entry.FeeTotal.Cmp(common.BigP256m1) != 0 {
		t.Fatalf("feeTotal %v want 2^256-1", entry.FeeTotal)
	}
}

func TestDecodeBatchCommitment_RejectsVersions(t *testing.T) {
	for _, c := range []struct {
		offset int
		value  uint16
	}{{0, 0}, {0, 1}, {0, 3}, {2, 0}, {2, 2}, {4, 0}, {4, 2}} {
		b := mustHex(t, conformanceCommitmentV2Hex)
		binary.BigEndian.PutUint16(b[c.offset:], c.value)
		_, _, _, err := decodeBatchCommitment(b)
		expectErr(t, fmt.Sprintf("u16 %d at offset %d", c.value, c.offset), err, constants.ErrForbiddenParam)
	}
	_, _, _, err := decodeBatchCommitment(mustHex(t, phase1CommitmentHex))
	expectErr(t, "phase 1 layout", err, constants.ErrForbiddenParam)
	_, _, _, err = decodeBatchCommitment([]byte{0x00})
	expectErr(t, "one byte", err, constants.ErrForbiddenParam)
}

func TestDecodeBatchCommitment_RejectsMalformed(t *testing.T) {
	valid := mustHex(t, conformanceCommitmentV2Hex)
	withProof := func(tail string) []byte { return append(append([]byte{}, valid[:451]...), mustHex(t, tail)...) }
	withCount := func(n byte) []byte {
		b := append([]byte{}, valid...)
		b[223], b[224], b[225], b[226] = 0, 0, 0, n
		return b
	}

	for _, c := range []struct {
		name string
		data []byte
		want error
	}{
		{"non-empty proofData", withProof("00000001ab"), constants.ErrForbiddenParam},
		{"declared proofData without bytes", withProof("00000001"), constants.ErrForbiddenParam},
		{"trailing byte", append(append([]byte{}, valid...), 0), constants.ErrForbiddenParam},
		{"5 bytes", valid[:5], constants.ErrForbiddenParam},
		{"6 bytes", valid[:6], constants.ErrForbiddenParam},
		{"226 bytes", valid[:226], constants.ErrForbiddenParam},
		{"262 bytes", valid[:262], constants.ErrForbiddenParam},
		{"missing last byte", valid[:len(valid)-1], constants.ErrForbiddenParam},
		{"17 assets", withCount(17), constants.ErrSettlementInvalidAssetFlow},
		{"3 assets run past the end", withCount(3), constants.ErrSettlementInvalidAssetFlow},
	} {
		_, _, _, err := decodeBatchCommitment(c.data)
		expectErr(t, c.name, err, c.want)
	}
}

// batchSpec describes a commitment for encodeCommitment; the versions are
// pinned and the wire height is 0.
type batchSpec struct {
	domain        uint32
	batchId       uint64
	first, last   uint64
	pre, post     types.Hash
	daMode        uint8
	executor      types.Address
	summary       []byte
	outbox        types.Hash
	wireHeight    uint64
	proofDataSize uint32
	feeTotal      *big.Int // nil is zero
}

func encodeCommitment(s batchSpec) []byte {
	var out []byte
	for _, v := range []uint16{2, 1, 1} {
		out = binary.BigEndian.AppendUint16(out, v)
	}
	out = binary.BigEndian.AppendUint32(out, s.domain)
	out = binary.BigEndian.AppendUint64(out, s.batchId)
	out = binary.BigEndian.AppendUint64(out, s.first)
	out = binary.BigEndian.AppendUint64(out, s.last)
	out = append(out, s.pre[:]...)
	out = append(out, s.post[:]...)
	outbox := testHash(0x33)
	if s.outbox != types.ZeroHash {
		outbox = s.outbox
	}
	for _, h := range []types.Hash{testHash(0x31), outbox, testHash(0x34)} {
		out = append(out, h.Bytes()...)
	}
	out = append(out, s.daMode)
	out = append(out, s.executor[:]...)
	out = binary.BigEndian.AppendUint64(out, s.wireHeight)
	summary := s.summary
	if summary == nil {
		summary = flowSummary()
	}
	out = append(out, summary...)
	out = append(out, common.BigIntToBytes(s.feeTotal)...)
	return binary.BigEndian.AppendUint32(out, s.proofDataSize)
}

func submitBlock(t *testing.T, method *SettlementSubmitBatchMethod, sender types.Address, commitment []byte) *nom.AccountBlock {
	t.Helper()
	data, err := definition.ABISettlement.PackMethod(method.MethodName, commitment)
	common.FailIfErr(t, err)
	return &nom.AccountBlock{Address: sender, Amount: big.NewInt(0), Data: data}
}

func TestSubmitBatchValidateSendBlock(t *testing.T) {
	method := &SettlementSubmitBatchMethod{MethodName: definition.SettlementSubmitBatchMethodName}
	executor := feeTestAddress(0xE1)
	good := batchSpec{domain: 1, executor: executor}

	common.FailIfErr(t, method.ValidateSendBlock(submitBlock(t, method, executor, encodeCommitment(good))))

	oversize := make([]byte, constants.MaxOnChainCommitmentSize+1)
	expectErr(t, "oversize commitment", method.ValidateSendBlock(submitBlock(t, method, executor, oversize)), constants.ErrForbiddenParam)

	expectErr(t, "other sender", method.ValidateSendBlock(submitBlock(t, method, feeTestAddress(0xE2), encodeCommitment(good))), constants.ErrPermissionDenied)

	withHeight := good
	withHeight.wireHeight = 7
	expectErr(t, "wire height", method.ValidateSendBlock(submitBlock(t, method, executor, encodeCommitment(withHeight))), constants.ErrForbiddenParam)

	oldVersion := encodeCommitment(good)
	oldVersion[1] = 1
	expectErr(t, "protocol_version 1", method.ValidateSendBlock(submitBlock(t, method, executor, oldVersion)), constants.ErrForbiddenParam)

	paid := submitBlock(t, method, executor, encodeCommitment(good))
	paid.Amount = big.NewInt(1)
	expectErr(t, "attached amount", method.ValidateSendBlock(paid), constants.ErrInvalidTokenOrAmount)

	expectErr(t, "bad data", method.ValidateSendBlock(&nom.AccountBlock{Address: executor, Amount: big.NewInt(0), Data: []byte{1, 2}}), constants.ErrUnpackError)
}

func TestAdmitInput_AssignsDomainOrdinals(t *testing.T) {
	storage := feeTestStorage()
	saveTestDomains(t, storage, 1, 2)
	for i, domain := range []uint32{1, 2, 1, 2, 1} {
		common.FailIfErr(t, admitInput(storage, testMomentum(7), domain, testSend(byte(i+1)), nil, types.ZeroHash, nil, nil))
	}

	for _, w := range []struct {
		domain  uint32
		ordinal uint64
		global  uint64
		send    types.Hash
	}{
		{1, 0, 0, testHash(1)},
		{1, 1, 2, testHash(3)},
		{1, 2, 4, testHash(5)},
		{2, 0, 1, testHash(2)},
		{2, 1, 3, testHash(4)},
	} {
		o, err := definition.GetDomainInputOrdinal(storage, w.domain, w.ordinal)
		common.FailIfErr(t, err)
		if o.GlobalInputIndex != w.global {
			t.Fatalf("domain %d ordinal %d: got global %d want %d", w.domain, w.ordinal, o.GlobalInputIndex, w.global)
		}
		if o.SourceAccountBlockHash != w.send {
			t.Fatalf("domain %d ordinal %d: got send hash %s want %s", w.domain, w.ordinal, o.SourceAccountBlockHash, w.send)
		}
	}
	for domain, want := range map[uint32]uint64{1: 3, 2: 2} {
		counter, err := definition.GetDomainInputCounter(storage, domain)
		common.FailIfErr(t, err)
		if counter.Count != want {
			t.Fatalf("domain %d: counter %d want %d", domain, counter.Count, want)
		}
	}
}

const (
	batchDelay    = uint64(10)
	batchDomain   = uint32(1)
	otherDomain   = uint32(2)
	submitHeight0 = uint64(100)
)

var batchExecutor = feeTestAddress(0xE1)

// batchStorage returns a storage with registered domains 1 and 2, an
// approved DA mode 0, and an active executor for pillar-a.
func batchStorage(t *testing.T) db.DB {
	storage := feeTestStorage()
	for _, id := range []uint32{batchDomain, otherDomain} {
		common.FailIfErr(t, (&definition.DomainRecord{DomainRecordKey: definition.DomainRecordKey{DomainId: id}, DomainClass: 1}).Save(storage))
		common.FailIfErr(t, (&definition.DomainConfig{DomainId: id, WithdrawalDelay: batchDelay}).Save(storage))
		common.FailIfErr(t, (&definition.ApprovedDAModeSet{DomainId: id, Modes: []byte{0}}).Save(storage))
	}
	common.FailIfErr(t, (&definition.ExecutorSetMember{
		PillarName: "pillar-a", ExecutorAddress: batchExecutor, Status: definition.ExecutorStatusActive,
	}).Save(storage))
	return storage
}

func saveTestDomains(t *testing.T, storage db.DB, ids ...uint32) {
	t.Helper()
	for _, id := range ids {
		common.FailIfErr(t, (&definition.DomainRecord{DomainRecordKey: definition.DomainRecordKey{DomainId: id}}).Save(storage))
	}
}

func admitN(t *testing.T, storage db.DB, domain uint32, n int, fee int64) {
	t.Helper()
	for i := 0; i < n; i++ {
		common.FailIfErr(t, admitInput(storage, testMomentum(7), domain, testSend(byte(i+1)), nil, types.ZeroHash, nil, big.NewInt(fee)))
	}
}

func rootOf(b byte) types.Hash { return testHash(b) }

// submitBatch decodes spec through the wire format and accepts it at height.
func submitBatch(t *testing.T, storage db.DB, height uint64, spec batchSpec) error {
	t.Helper()
	spec.executor = batchExecutor
	entry, _, _, err := decodeBatchCommitment(encodeCommitment(spec))
	common.FailIfErr(t, err)
	return acceptBatch(storage, height, feeTestPillars(), batchExecutor, entry)
}

func cursorOf(t *testing.T, storage db.DB, domain uint32) definition.InputSequenceCursor {
	t.Helper()
	cursor, err := definition.GetInputSequenceCursor(storage, domain)
	common.FailIfErr(t, err)
	return *cursor
}

// hasInput reports whether the per-input record at (domain, ordinal)
// exists.
func hasInput(t *testing.T, storage db.DB, domain uint32, ordinal uint64) bool {
	t.Helper()
	_, err := definition.GetDomainInputOrdinal(storage, domain, ordinal)
	if err != nil && err != constants.ErrDataNonExistent {
		t.Fatal(err)
	}
	return err == nil
}

func TestAcceptBatch_AcceptsFirstAndChainedBatches(t *testing.T) {
	storage := batchStorage(t)
	admitN(t, storage, batchDomain, 5, 3)

	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, batchId: 0, first: 0, last: 1, pre: types.ZeroHash, post: rootOf(0x51)}))
	entry, err := definition.GetBatchEntry(storage, batchDomain, 0)
	common.FailIfErr(t, err)
	if entry.ExecutorPillar != "pillar-a" || entry.SubmittedAtHeight != submitHeight0 || entry.FinalizeAtHeight != submitHeight0+batchDelay || entry.State != definition.BatchStateSubmitted {
		t.Fatalf("unexpected entry %+v", entry)
	}
	if got := cursorOf(t, storage, batchDomain); got.ConsumedInputCount != 2 || got.NextBatchId != 1 {
		t.Fatalf("unexpected cursor %+v", got)
	}
	for ordinal := uint64(0); ordinal < 5; ordinal++ {
		if got, want := hasInput(t, storage, batchDomain, ordinal), ordinal >= 2; got != want {
			t.Fatalf("after batch 0, ordinal %d present: %v want %v", ordinal, got, want)
		}
	}
	pending, err := definition.GetPendingFeesForEpoch(storage, feeEpochOf(submitHeight0))
	common.FailIfErr(t, err)
	if len(pending) != 0 {
		t.Fatalf("expected no pending fee record, got %d", len(pending))
	}
	if _, err := definition.GetFeeEpoch(storage, feeEpochOf(submitHeight0)); err != nil {
		t.Fatalf("expected the epoch queued, got %v", err)
	}

	common.FailIfErr(t, submitBatch(t, storage, submitHeight0+1, batchSpec{domain: batchDomain, batchId: 1, first: 2, last: 4, pre: rootOf(0x51), post: rootOf(0x52)}))
	if got := cursorOf(t, storage, batchDomain); got.ConsumedInputCount != 5 || got.NextBatchId != 2 {
		t.Fatalf("unexpected cursor %+v", got)
	}
	for ordinal := uint64(2); ordinal < 5; ordinal++ {
		if hasInput(t, storage, batchDomain, ordinal) {
			t.Fatalf("after batch 1, ordinal %d still present", ordinal)
		}
	}
}

func creditedOf(t *testing.T, storage db.DB, domain uint32, asset types.Hash) int64 {
	t.Helper()
	total, err := definition.GetCumulativeDepositTotal(storage, domain, asset)
	common.FailIfErr(t, err)
	return total.CumulativeCredited.Int64()
}

func TestAcceptBatch_CreditBoundedByDeposits(t *testing.T) {
	znn := znnAssetId()
	deposit := func(storage db.DB, n byte, amount int64) {
		common.FailIfErr(t, admitInput(storage, testMomentum(7), batchDomain, testSend(n), nil, znn, big.NewInt(amount), nil))
	}

	t.Run("over", func(t *testing.T) {
		storage := batchStorage(t)
		deposit(storage, 1, 5)
		err := submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 0, summary: flowSummary(flowEntry(znn, 6, 0))})
		expectErr(t, "credit above deposits", err, constants.ErrSettlementInvalidAssetFlow)
		if _, err := definition.GetBatchEntry(storage, batchDomain, 0); err != constants.ErrDataNonExistent {
			t.Fatalf("expected no batch, got %v", err)
		}
		if got := cursorOf(t, storage, batchDomain); got != (definition.InputSequenceCursor{DomainId: batchDomain}) {
			t.Fatalf("cursor changed to %+v", got)
		}
		if !hasInput(t, storage, batchDomain, 0) {
			t.Fatal("record deleted by a rejected batch")
		}
		if got := creditedOf(t, storage, batchDomain, znn); got != 0 {
			t.Fatalf("credited %d want 0", got)
		}
	})

	t.Run("exact boundary", func(t *testing.T) {
		storage := batchStorage(t)
		deposit(storage, 1, 5)
		common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 0, post: rootOf(0x51), summary: flowSummary(flowEntry(znn, 5, 0))}))
		if got := creditedOf(t, storage, batchDomain, znn); got != 5 {
			t.Fatalf("credited %d want 5", got)
		}
		deposit(storage, 2, 3)
		err := submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, batchId: 1, first: 1, last: 1, pre: rootOf(0x51), post: rootOf(0x52), summary: flowSummary(flowEntry(znn, 4, 0))})
		expectErr(t, "credit 9 of 8", err, constants.ErrSettlementInvalidAssetFlow)
		common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, batchId: 1, first: 1, last: 1, pre: rootOf(0x51), post: rootOf(0x52), summary: flowSummary(flowEntry(znn, 3, 0))}))
		if got := creditedOf(t, storage, batchDomain, znn); got != 8 {
			t.Fatalf("credited %d want 8", got)
		}
	})

	t.Run("shifted credit", func(t *testing.T) {
		storage := batchStorage(t)
		deposit(storage, 1, 5)
		admitN(t, storage, batchDomain, 1, 0)
		common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 0, post: rootOf(0x51)}))
		common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, batchId: 1, first: 1, last: 1, pre: rootOf(0x51), summary: flowSummary(flowEntry(znn, 5, 0))}))
		if got := creditedOf(t, storage, batchDomain, znn); got != 5 {
			t.Fatalf("credited %d want 5", got)
		}
	})

	t.Run("undeposited asset", func(t *testing.T) {
		storage := batchStorage(t)
		admitN(t, storage, batchDomain, 1, 0)
		err := submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 0, summary: flowSummary(flowEntry(qsrAssetId(), 1, 0))})
		expectErr(t, "no QSR deposit", err, constants.ErrSettlementInvalidAssetFlow)
	})
}

func TestAcceptBatch_RefundRelayBoundedByClaimedCredit(t *testing.T) {
	storage := batchStorage(t)
	znn := znnAssetId()
	common.FailIfErr(t, admitInput(storage, testMomentum(7), batchDomain, testSend(1), nil, znn, big.NewInt(10), nil))
	common.FailIfErr(t, (&definition.AssetConfig{DomainId: batchDomain, AssetId: znn, MaxBatchWithdrawal: big.NewInt(1000)}).Save(storage))
	seedCounters(t, storage, batchDomain, znn, 10, 0, 0)

	seedPeak(t, storage, batchDomain, relayPeak)
	elements := encodeAll(refundMsg(0, 0, relayRecipientA, 6), refundMsg(0, 1, relayRecipientB, 1))
	tree := buildTestTree(elements)
	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{
		domain: batchDomain, first: 0, last: 0, outbox: tree.root(),
		summary: flowSummary(flowEntry(znn, 6, 7)),
	}))

	height := submitHeight0 + batchDelay
	_, err := relayOutboxMessage(storage, height, batchDomain, 0, elements[0], tree.proof(0))
	common.FailIfErr(t, err)
	_, err = relayOutboxMessage(storage, height, batchDomain, 0, elements[1], tree.proof(1))
	expectErr(t, "refund above the claimed credit", err, constants.ErrSettlementWithdrawalCapExceeded)
}

func TestAcceptBatch_AccruesCappedFeeTotal(t *testing.T) {
	storage := batchStorage(t)
	admitN(t, storage, batchDomain, 3, 0)
	seedCollected(t, storage, 10)

	for _, c := range []struct {
		batchId uint64
		pre     types.Hash
		post    types.Hash
		fee     *big.Int
		pending int64
	}{
		{0, types.ZeroHash, rootOf(0x51), big.NewInt(7), 7},
		{1, rootOf(0x51), rootOf(0x52), big.NewInt(5), 10},
		{2, rootOf(0x52), types.ZeroHash, common.BigP256m1, 10},
	} {
		common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{
			domain: batchDomain, batchId: c.batchId, first: c.batchId, last: c.batchId, pre: c.pre, post: c.post, feeTotal: c.fee,
		}))
		entry, err := definition.GetBatchEntry(storage, batchDomain, c.batchId)
		common.FailIfErr(t, err)
		if entry.FeeTotal.Cmp(c.fee) != 0 {
			t.Fatalf("batch %d: stored feeTotal %v want %v", c.batchId, entry.FeeTotal, c.fee)
		}
		pending, err := definition.GetPendingFee(storage, feeEpochOf(submitHeight0), "pillar-a")
		common.FailIfErr(t, err)
		expectBig(t, fmt.Sprintf("pending after batch %d", c.batchId), pending.Amount, c.pending)
	}
	expectAccrued(t, storage, 10)
}

func TestAcceptBatch_InterleavedDomains(t *testing.T) {
	storage := batchStorage(t)
	for _, domain := range []uint32{batchDomain, otherDomain, batchDomain, otherDomain, batchDomain} {
		admitN(t, storage, domain, 1, 0)
	}
	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 2}))

	err := submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, batchId: 1, first: 2, last: 4, pre: types.ZeroHash})
	expectErr(t, "overlap", err, constants.ErrForbiddenParam)
	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, batchId: 1, first: 4, last: 4}))
}

// rejection pairs a submission with the error it must return.
func TestAcceptBatch_RejectsAndWritesNothing(t *testing.T) {
	setup := func() db.DB {
		storage := batchStorage(t)
		seedCollected(t, storage, 10)
		admitN(t, storage, batchDomain, 2, 3)
		admitN(t, storage, otherDomain, 1, 0)
		common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 0, post: rootOf(0x51)}))
		return storage
	}
	// the domain-1 batch starts at global index 1, since index 0 is consumed.
	valid := batchSpec{domain: batchDomain, batchId: 1, first: 1, last: 1, pre: rootOf(0x51), feeTotal: big.NewInt(4)}
	with := func(f func(*batchSpec)) batchSpec { s := valid; f(&s); return s }

	for _, c := range []struct {
		name string
		spec batchSpec
		want error
	}{
		{"replayed batchId", with(func(s *batchSpec) { s.batchId = 0 }), constants.ErrForbiddenParam},
		{"skipped batchId", with(func(s *batchSpec) { s.batchId = 2 }), constants.ErrForbiddenParam},
		{"wrong preStateRoot", with(func(s *batchSpec) { s.pre = rootOf(0x99) }), constants.ErrForbiddenParam},
		{"unregistered domain", with(func(s *batchSpec) { s.domain = 9 }), constants.ErrForbiddenParam},
		{"unregistered domain 0", with(func(s *batchSpec) { s.domain = 0 }), constants.ErrForbiddenParam},
		{"unapproved DA mode", with(func(s *batchSpec) { s.daMode = 1 }), constants.ErrForbiddenParam},
		{"gap", with(func(s *batchSpec) { s.first = 2 }), constants.ErrForbiddenParam},
		{"last not yet assigned", with(func(s *batchSpec) { s.last = 5 }), constants.ErrForbiddenParam},
		{"last below first", with(func(s *batchSpec) { s.last = 0 }), constants.ErrForbiddenParam},
		{"last in another domain", with(func(s *batchSpec) { s.last = 2 }), constants.ErrForbiddenParam},
	} {
		storage := setup()
		beforeCursor := cursorOf(t, storage, batchDomain)
		err := submitBatch(t, storage, submitHeight0+1, c.spec)
		expectErr(t, c.name, err, c.want)

		if got := cursorOf(t, storage, batchDomain); got != beforeCursor {
			t.Fatalf("%s: cursor changed to %+v", c.name, got)
		}
		if _, err := definition.GetBatchEntry(storage, batchDomain, 1); err != constants.ErrDataNonExistent {
			t.Fatalf("%s: expected no batch 1, got %v", c.name, err)
		}
		pending, err := definition.GetPendingFeesForEpoch(storage, feeEpochOf(submitHeight0))
		common.FailIfErr(t, err)
		if len(pending) != 0 {
			t.Fatalf("%s: expected no pending fee record, got %d", c.name, len(pending))
		}
		expectAccrued(t, storage, 0)
		for _, in := range []struct {
			domain  uint32
			ordinal uint64
			want    bool
		}{{batchDomain, 0, false}, {batchDomain, 1, true}, {otherDomain, 0, true}} {
			if got := hasInput(t, storage, in.domain, in.ordinal); got != in.want {
				t.Fatalf("%s: record (%d, %d) present: %v want %v", c.name, in.domain, in.ordinal, got, in.want)
			}
		}
	}

	var nonCanonical types.Hash
	nonCanonical[0] = 1
	copy(nonCanonical[22:], types.ZnnTokenStandard.Bytes())
	_, _, _, err := decodeBatchCommitment(encodeCommitment(with(func(s *batchSpec) {
		s.summary = flowSummary(flowEntry(nonCanonical, 1, 0))
	})))
	expectErr(t, "non-canonical asset", err, constants.ErrSettlementInvalidAssetFlow)
}

func TestAcceptBatch_InputCountBound(t *testing.T) {
	storage := batchStorage(t)
	admitN(t, storage, batchDomain, constants.MaxBatchInputs+1, 0)

	err := submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: constants.MaxBatchInputs})
	expectErr(t, "65 inputs", err, constants.ErrForbiddenParam)
	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: constants.MaxBatchInputs - 1}))
	if got := cursorOf(t, storage, batchDomain); got.ConsumedInputCount != constants.MaxBatchInputs {
		t.Fatalf("unexpected cursor %+v", got)
	}
}

func TestAcceptBatch_FirstBatchNeedsGenesisStateRoot(t *testing.T) {
	storage := batchStorage(t)
	admitN(t, storage, batchDomain, 1, 0)
	err := submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 0, pre: rootOf(0x01)})
	expectErr(t, "non-zero first preStateRoot with zero genesisStateRoot", err, constants.ErrForbiddenParam)

	storage = batchStorage(t)
	common.FailIfErr(t, (&definition.DomainRecord{DomainRecordKey: definition.DomainRecordKey{DomainId: batchDomain}, DomainClass: 1, GenesisStateRoot: rootOf(0x05)}).Save(storage))
	admitN(t, storage, batchDomain, 1, 0)
	err = submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 0})
	expectErr(t, "zero first preStateRoot with genesisStateRoot", err, constants.ErrForbiddenParam)
	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 0, pre: rootOf(0x05)}))
}

func TestAcceptBatch_NoApprovedDAModes(t *testing.T) {
	storage := batchStorage(t)
	common.FailIfErr(t, (&definition.ApprovedDAModeSet{DomainId: batchDomain}).Save(storage))
	admitN(t, storage, batchDomain, 1, 0)
	err := submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 0})
	expectErr(t, "no approved modes", err, constants.ErrForbiddenParam)
}

func TestAcceptBatch_PauseScopes(t *testing.T) {
	spec := batchSpec{domain: batchDomain, first: 0, last: 0}
	for _, c := range []struct {
		name  string
		pause func(storage db.DB)
		want  error
	}{
		{"global submit", func(s db.DB) { common.FailIfErr(t, (&definition.PauseState{SubmitPaused: true}).SaveGlobal(s)) }, constants.ErrSettlementSubmitPaused},
		{"domain submit", func(s db.DB) {
			common.FailIfErr(t, (&definition.PauseState{SubmitPaused: true}).SaveDomain(s, batchDomain))
		}, constants.ErrSettlementSubmitPaused},
		{"global relay", func(s db.DB) { common.FailIfErr(t, (&definition.PauseState{RelayPaused: true}).SaveGlobal(s)) }, nil},
	} {
		storage := batchStorage(t)
		admitN(t, storage, batchDomain, 1, 0)
		c.pause(storage)
		err := submitBatch(t, storage, submitHeight0, spec)
		if c.want == nil {
			common.FailIfErr(t, err)
		} else {
			expectErr(t, c.name, err, c.want)
		}
	}
}

func TestAcceptBatch_PausedDomainStillBatches(t *testing.T) {
	storage := batchStorage(t)
	admitN(t, storage, batchDomain, 1, 0)
	common.FailIfErr(t, (&definition.DomainRecord{DomainRecordKey: definition.DomainRecordKey{DomainId: batchDomain}, DomainClass: 1, Status: definition.DomainStatusPaused}).Save(storage))
	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 0}))
}

func TestAcceptBatch_RejectsUnentitledCaller(t *testing.T) {
	storage := batchStorage(t)
	admitN(t, storage, batchDomain, 1, 0)
	entry, _, _, err := decodeBatchCommitment(encodeCommitment(batchSpec{domain: batchDomain, first: 0, last: 0}))
	common.FailIfErr(t, err)

	expectErr(t, "other caller", acceptBatch(storage, submitHeight0, feeTestPillars(), feeTestAddress(0xE2), entry), constants.ErrPermissionDenied)
	expectErr(t, "pillar not active", acceptBatch(storage, submitHeight0, []*definition.PillarInfo{{Name: "pillar-b"}}, batchExecutor, entry), constants.ErrPermissionDenied)
}

func TestAcceptBatch_ReplacedExecutorChainsFromLastRoot(t *testing.T) {
	storage := batchStorage(t)
	admitN(t, storage, batchDomain, 3, 0)
	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 0, post: rootOf(0x51)}))

	newExecutor := feeTestAddress(0xE3)
	common.FailIfErr(t, (&definition.ExecutorSetMember{PillarName: "pillar-a", ExecutorAddress: feeTestAddress(0xE4), Status: definition.ExecutorStatusActive}).Save(storage))
	common.FailIfErr(t, (&definition.ExecutorSetMember{PillarName: "pillar-b", ExecutorAddress: newExecutor, Status: definition.ExecutorStatusActive}).Save(storage))

	onlyB := []*definition.PillarInfo{{Name: "pillar-b"}}
	next := batchSpec{domain: batchDomain, batchId: 1, first: 1, last: 1, pre: rootOf(0x51), executor: newExecutor}
	entry, _, _, err := decodeBatchCommitment(encodeCommitment(next))
	common.FailIfErr(t, err)
	expectErr(t, "old executor", acceptBatch(storage, submitHeight0+1, onlyB, batchExecutor, entry), constants.ErrPermissionDenied)

	next.pre = rootOf(0x99)
	wrong, _, _, err := decodeBatchCommitment(encodeCommitment(next))
	common.FailIfErr(t, err)
	expectErr(t, "wrong pre root", acceptBatch(storage, submitHeight0+1, onlyB, newExecutor, wrong), constants.ErrForbiddenParam)

	common.FailIfErr(t, acceptBatch(storage, submitHeight0+1, onlyB, newExecutor, entry))
	stored, err := definition.GetBatchEntry(storage, batchDomain, 1)
	common.FailIfErr(t, err)
	if stored.ExecutorPillar != "pillar-b" {
		t.Fatalf("got pillar %q want pillar-b", stored.ExecutorPillar)
	}
}

func TestAcceptBatch_ConfigChangeKeepsFinalizeAtHeight(t *testing.T) {
	storage := batchStorage(t)
	admitN(t, storage, batchDomain, 2, 0)
	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 0}))
	common.FailIfErr(t, (&definition.DomainConfig{DomainId: batchDomain, WithdrawalDelay: 500}).Save(storage))
	entry, err := definition.GetBatchEntry(storage, batchDomain, 0)
	common.FailIfErr(t, err)
	if entry.FinalizeAtHeight != submitHeight0+batchDelay {
		t.Fatalf("got FinalizeAtHeight %d", entry.FinalizeAtHeight)
	}
}

// submitSingles accepts n one-input batches for domain, batchId from first.
func submitSingles(t *testing.T, storage db.DB, domain uint32, n int, height uint64) {
	t.Helper()
	cursor := cursorOf(t, storage, domain)
	for i := 0; i < n; i++ {
		b := cursor.NextBatchId
		pre := types.ZeroHash
		if b > 0 {
			pre = rootOf(byte(0x50 + b - 1))
		}
		first := cursor.ConsumedInputCount
		o, err := definition.GetDomainInputOrdinal(storage, domain, first)
		common.FailIfErr(t, err)
		common.FailIfErr(t, submitBatch(t, storage, height, batchSpec{domain: domain, batchId: b, first: o.GlobalInputIndex, last: o.GlobalInputIndex, pre: pre, post: rootOf(byte(0x50 + b))}))
		cursor = cursorOf(t, storage, domain)
	}
}

func TestAcceptBatch_DeletesConsumedRecords(t *testing.T) {
	storage := batchStorage(t)
	// globals: A0 B1 A2 A3 B4 A5 A6
	for _, domain := range []uint32{batchDomain, otherDomain, batchDomain, batchDomain, otherDomain, batchDomain, batchDomain} {
		admitN(t, storage, domain, 1, 0)
	}
	headBefore, err := definition.GetInputChainHead(storage, batchDomain)
	common.FailIfErr(t, err)

	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 2, post: rootOf(0x50)}))
	for ordinal, want := range []bool{false, false, true, true, true} {
		if got := hasInput(t, storage, batchDomain, uint64(ordinal)); got != want {
			t.Fatalf("after batch 0, ordinal %d present: %v want %v", ordinal, got, want)
		}
	}
	for ordinal := uint64(0); ordinal < 2; ordinal++ {
		if !hasInput(t, storage, otherDomain, ordinal) {
			t.Fatalf("other domain ordinal %d deleted", ordinal)
		}
	}
	headAfter, err := definition.GetInputChainHead(storage, batchDomain)
	common.FailIfErr(t, err)
	if headAfter.Value != headBefore.Value {
		t.Fatalf("head changed from %s to %s", headBefore.Value, headAfter.Value)
	}

	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, batchId: 1, first: 3, last: 5, pre: rootOf(0x50), post: rootOf(0x51)}))
	for ordinal, want := range []bool{false, false, false, false, true} {
		if got := hasInput(t, storage, batchDomain, uint64(ordinal)); got != want {
			t.Fatalf("after batch 1, ordinal %d present: %v want %v", ordinal, got, want)
		}
	}
}

func TestAcceptBatch_RejectionsKeepRecords(t *testing.T) {
	setup := func() db.DB {
		storage := batchStorage(t)
		admitN(t, storage, batchDomain, 3, 0)
		submitSingles(t, storage, batchDomain, 2, submitHeight0)
		return storage
	}
	valid := batchSpec{domain: batchDomain, batchId: 2, first: 2, last: 2, pre: rootOf(0x51)}
	height := submitHeight0 + batchDelay

	for _, c := range []struct {
		name string
		run  func(storage db.DB) error
		want error
	}{
		{"submit paused", func(s db.DB) error {
			common.FailIfErr(t, (&definition.PauseState{SubmitPaused: true}).SaveDomain(s, batchDomain))
			return submitBatch(t, s, height, valid)
		}, constants.ErrSettlementSubmitPaused},
		{"unentitled caller", func(s db.DB) error {
			entry, _, _, err := decodeBatchCommitment(encodeCommitment(valid))
			common.FailIfErr(t, err)
			return acceptBatch(s, height, feeTestPillars(), feeTestAddress(0xE2), entry)
		}, constants.ErrPermissionDenied},
		{"unapproved DA mode", func(s db.DB) error {
			spec := valid
			spec.daMode = 1
			return submitBatch(t, s, height, spec)
		}, constants.ErrForbiddenParam},
		{"overlapping inputs", func(s db.DB) error {
			spec := valid
			spec.first = 1
			return submitBatch(t, s, height, spec)
		}, constants.ErrForbiddenParam},
	} {
		storage := setup()
		before := cursorOf(t, storage, batchDomain)
		expectErr(t, c.name, c.run(storage), c.want)
		if got := cursorOf(t, storage, batchDomain); got != before {
			t.Fatalf("%s: cursor changed to %+v", c.name, got)
		}
		if !hasInput(t, storage, batchDomain, 2) {
			t.Fatalf("%s: ordinal 2 deleted", c.name)
		}
	}
}

// ============================================================================
// RelayMessage registration and withdrawal release
// ============================================================================

const (
	relayDomain = uint32(1)
	relayBatch  = uint64(0)
	// relayFinalizeAt is the batch's FinalizeAtHeight in the fixtures
	// below.
	relayFinalizeAt = uint64(100)
)

var (
	relayRecipientA = feeTestAddress(0xC1)
	relayRecipientB = feeTestAddress(0xC2)
)

// wmsg describes one outbox message. A nil kind is encoded as 1.
type wmsg struct {
	source     types.Hash
	input      uint64
	outbox     uint32
	kind       *byte
	recipient  types.Address
	asset      types.Hash
	amount     *big.Int
	payloadLen uint32
}

func kindOf(k byte) *byte { return &k }

func (m wmsg) encode() []byte {
	out := append([]byte{}, m.source[:]...)
	out = binary.BigEndian.AppendUint64(out, m.input)
	out = binary.BigEndian.AppendUint32(out, m.outbox)
	kind := byte(1)
	if m.kind != nil {
		kind = *m.kind
	}
	out = append(out, kind)
	if kind != 2 {
		out = append(out, m.recipient[:]...)
	}
	asset := m.asset
	if asset == types.ZeroHash {
		asset = znnAssetId()
	}
	out = append(out, asset[:]...)
	var word [32]byte
	amount := m.amount
	if amount == nil {
		amount = big.NewInt(1)
	}
	amount.FillBytes(word[:])
	out = append(out, word[:]...)
	return binary.BigEndian.AppendUint32(out, m.payloadLen)
}

// contractMsg is a contract-emitted withdrawal of amount ZNN.
func contractMsg(input uint64, outbox uint32, to types.Address, amount int64) wmsg {
	return wmsg{source: testHash(0x77), input: input, outbox: outbox, recipient: to, amount: big.NewInt(amount)}
}

// refundMsg is a runtime-emitted refund (zero source contract).
func refundMsg(input uint64, outbox uint32, to types.Address, amount int64) wmsg {
	return wmsg{input: input, outbox: outbox, recipient: to, amount: big.NewInt(amount)}
}

// burnMsg is a kind 2 ZNN burn emitted by source.
func burnMsg(source types.Hash, input uint64, outbox uint32, amount int64) wmsg {
	return wmsg{source: source, input: input, outbox: outbox, kind: kindOf(2), amount: big.NewInt(amount)}
}

// testTree builds the batch-root Merkle tree level by level: leaf
// SHA3-256(0x00 || element), node SHA3-256(0x01 || left || right), an
// odd trailing node promoted unchanged. It shares no code with
// outboxProofRoot.
type testTree struct{ levels [][][]byte }

func buildTestTree(elements [][]byte) *testTree {
	level := make([][]byte, len(elements))
	for i, e := range elements {
		level[i] = crypto.Hash([]byte{0x00}, e)
	}
	tree := &testTree{levels: [][][]byte{level}}
	for len(level) > 1 {
		var next [][]byte
		i := 0
		for ; i+1 < len(level); i += 2 {
			next = append(next, crypto.Hash([]byte{0x01}, level[i], level[i+1]))
		}
		if i < len(level) {
			next = append(next, level[i])
		}
		tree.levels = append(tree.levels, next)
		level = next
	}
	return tree
}

func (tr *testTree) root() types.Hash {
	return types.BytesToHashPanic(tr.levels[len(tr.levels)-1][0])
}

// proof returns the encoded proof of leaf i: a promoted node adds no
// step.
func (tr *testTree) proof(i int) []byte {
	var steps []byte
	count := uint32(0)
	idx := i
	for _, level := range tr.levels[:len(tr.levels)-1] {
		if idx%2 == 1 {
			steps = append(steps, 0)
			steps = append(steps, level[idx-1]...)
			count++
		} else if idx+1 < len(level) {
			steps = append(steps, 1)
			steps = append(steps, level[idx+1]...)
			count++
		}
		idx /= 2
	}
	return append(binary.BigEndian.AppendUint32(nil, count), steps...)
}

func encodeAll(msgs ...wmsg) [][]byte {
	out := make([][]byte, len(msgs))
	for i, m := range msgs {
		out[i] = m.encode()
	}
	return out
}

func proofOf(count uint32, steps ...[]byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, count)
	for _, st := range steps {
		out = append(out, st...)
	}
	return out
}

func step(side byte, sibling types.Hash) []byte { return append([]byte{side}, sibling[:]...) }

var conformanceInputRootElements = []string{
	"001010101010101010101010101010101010101010101010101010101010101010111111111111111111111111111111111111111111111111111111111111111100000000000000640000000000000000000000000000000000000000000014e66318c6318c6318c600000000000000000000000000000000000000000000000000000000000000010000000463616c6c",
	"011212121212121212121212121212121212121212121212121212121212121212131313131313131313131313131313131313131313131313131313131313131300000000000000c80000000000000000000000000000000000000000000004066318c6318c6318c60000000000000000000000000000000000000000000000000000000000000002",
	"02141414141414141414141414141414141414141414141414141414141414141415151515151515151515151515151515151515151515151515151515151515153b552fdc9b613ed4cc2668f65e6ede473caa412b1506deb0706848e7613ffa4f000000000000100000000002000000170001000000000000000000000000000000000000000000",
	"0317171717171717171717171717171717171717171717171717171717171717171818181818181818181818181818181818181818181818181818181818181818000000001919191919191919191919191919191919191919191919191919191919191919",
	"041a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b1b",
	"051c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1c1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e1e",
	"061f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f1f20202020202020202020202020202020202020202020202020202020202020202121212121212121212121212121212121212121",
	"07222222222222222222222222222222222222222222222222222222222222222223232323232323232323232323232323232323232323232323232323232323230000000000001000",
}

const conformanceInputRoot = "47f19e1e068fa6f6ba7f62688536a8956f4d8d865a4e161e5e024e0f5ec3ad09"

// conformanceInputRootProofs holds the batch-root Merkle proof of each
// conformanceInputRootElements entry against conformanceInputRoot.
var conformanceInputRootProofs = []string{
	"0000000301bad27f23307aa3d0ab3134bb6192ba42e5e00ecb2a63f6b121437085f0d729db019e87e462b8684c764b19c42fa659f68451a0eb13788a817d7d1b3497d7e5f56c0191ab666fb84cc441e3c26510e4f7e3566f7c97c0b0d29c291c57fa20829a856c",
	"000000030002534b41423de8a759cc74313c7416d609cf1c91be0f0ec7476a2b5b83727bf1019e87e462b8684c764b19c42fa659f68451a0eb13788a817d7d1b3497d7e5f56c0191ab666fb84cc441e3c26510e4f7e3566f7c97c0b0d29c291c57fa20829a856c",
	"000000030197b06e980d7a5746b84191b8580432538dd8a083fad850b70ebf24bc857b125300fa988aefe6268e86e8b2aabeeaff7cd6fc34a8604378f5ee4226612458ce7f0e0191ab666fb84cc441e3c26510e4f7e3566f7c97c0b0d29c291c57fa20829a856c",
	"00000003003842f22d437726d20a5a3c644114cba60628fb071770fc320ef06fe6967fe08400fa988aefe6268e86e8b2aabeeaff7cd6fc34a8604378f5ee4226612458ce7f0e0191ab666fb84cc441e3c26510e4f7e3566f7c97c0b0d29c291c57fa20829a856c",
	"0000000301193f6fd4fd18589de719e22c3eccb8db2c3cb4061b7b9b88813bedf60180249e01303e89f17f7f8bacf199ca8c195b883937aaf68a2e7459b61c13f414d382bbdc00bc09a63e6e3c8e724fa71a48e2940ed904134ec3e99533fe062f318c5653e43f",
	"0000000300cdec3f0803be01ff35fd3a83eba49f3d1760b06b52b1e004bfc9e5b43a9a404a01303e89f17f7f8bacf199ca8c195b883937aaf68a2e7459b61c13f414d382bbdc00bc09a63e6e3c8e724fa71a48e2940ed904134ec3e99533fe062f318c5653e43f",
	"0000000301cae89611400c4035d12c983ba07e12fca03b6f29f631cddd0576c07caebcabda00a7095013d68f4258af32cb2061e988a30f0834aa6dab50ee100f114f399fb38000bc09a63e6e3c8e724fa71a48e2940ed904134ec3e99533fe062f318c5653e43f",
	"0000000300284b3238148cfa51d5f83cf23e392616e6427e3ce074cd3d23d9fbd37df5902200a7095013d68f4258af32cb2061e988a30f0834aa6dab50ee100f114f399fb38000bc09a63e6e3c8e724fa71a48e2940ed904134ec3e99533fe062f318c5653e43f",
}

// conformancePrefixRoot is the root over the first five
// conformanceInputRootElements entries. Element 4 is promoted at two
// consecutive levels.
const conformancePrefixRoot = "074288b9fa53e780096e8e40fa3c8e6b90a3320e9451e6b74e6fc4f37a88ad36"

// conformancePrefixProofs holds the proof of each of those five entries
// against conformancePrefixRoot.
var conformancePrefixProofs = []string{
	"0000000301bad27f23307aa3d0ab3134bb6192ba42e5e00ecb2a63f6b121437085f0d729db019e87e462b8684c764b19c42fa659f68451a0eb13788a817d7d1b3497d7e5f56c01cdec3f0803be01ff35fd3a83eba49f3d1760b06b52b1e004bfc9e5b43a9a404a",
	"000000030002534b41423de8a759cc74313c7416d609cf1c91be0f0ec7476a2b5b83727bf1019e87e462b8684c764b19c42fa659f68451a0eb13788a817d7d1b3497d7e5f56c01cdec3f0803be01ff35fd3a83eba49f3d1760b06b52b1e004bfc9e5b43a9a404a",
	"000000030197b06e980d7a5746b84191b8580432538dd8a083fad850b70ebf24bc857b125300fa988aefe6268e86e8b2aabeeaff7cd6fc34a8604378f5ee4226612458ce7f0e01cdec3f0803be01ff35fd3a83eba49f3d1760b06b52b1e004bfc9e5b43a9a404a",
	"00000003003842f22d437726d20a5a3c644114cba60628fb071770fc320ef06fe6967fe08400fa988aefe6268e86e8b2aabeeaff7cd6fc34a8604378f5ee4226612458ce7f0e01cdec3f0803be01ff35fd3a83eba49f3d1760b06b52b1e004bfc9e5b43a9a404a",
	"0000000100bc09a63e6e3c8e724fa71a48e2940ed904134ec3e99533fe062f318c5653e43f",
}

// conformanceOutboxRejected is a withdrawal with a one-byte payload.
const conformanceOutboxRejected = "30303030303030303030303030303030303030303030303030303030303030300000000000000000000000000101000000000000000000000000000000000000000000000000000000000000000000000000000000000014e66318c6318c6318c6000000000000000000000000000000000000000000000000000000000000000100000001ff"

func conformanceElements(t *testing.T) [][]byte {
	t.Helper()
	out := make([][]byte, len(conformanceInputRootElements))
	for i, h := range conformanceInputRootElements {
		out[i] = mustHex(t, h)
	}
	return out
}

func TestOutboxTree_ReproducesConformanceRoot(t *testing.T) {
	elements := conformanceElements(t)
	tree := buildTestTree(elements)
	if got := hex.EncodeToString(tree.root().Bytes()); got != conformanceInputRoot {
		t.Fatalf("tree builder root: got %s want %s", got, conformanceInputRoot)
	}
	want := types.HexToHashPanic(conformanceInputRoot)
	for i, e := range elements {
		got, err := outboxProofRoot(e, tree.proof(i))
		common.FailIfErr(t, err)
		if got != want {
			t.Fatalf("leaf %d: proof root %s want %s", i, got, want)
		}
	}
}

func TestOutboxProofRoot_AllLeavesOfSmallTrees(t *testing.T) {
	for _, n := range []int{1, 2, 3, 4, 5, 7, 9} {
		msgs := make([]wmsg, n)
		for i := range msgs {
			msgs[i] = contractMsg(uint64(i), 0, relayRecipientA, int64(i+1))
		}
		elements := encodeAll(msgs...)
		tree := buildTestTree(elements)
		for i := range elements {
			got, err := outboxProofRoot(elements[i], tree.proof(i))
			common.FailIfErr(t, err)
			if got != tree.root() {
				t.Fatalf("%d leaves, leaf %d: wrong root", n, i)
			}
		}
	}
}

func TestOutboxProofRoot_SingleLeafHasNoSteps(t *testing.T) {
	leaf := contractMsg(0, 0, relayRecipientA, 5).encode()
	tree := buildTestTree([][]byte{leaf})
	if !bytes.Equal(tree.proof(0), []byte{0, 0, 0, 0}) {
		t.Fatalf("expected a zero-step proof, got %x", tree.proof(0))
	}
	got, err := outboxProofRoot(leaf, tree.proof(0))
	common.FailIfErr(t, err)
	if !bytes.Equal(got.Bytes(), crypto.Hash([]byte{0x00}, leaf)) {
		t.Fatal("a single-leaf root must equal the leaf hash")
	}
}

func TestOutboxTree_PromotedNodesContributeNoStep(t *testing.T) {
	// 3 leaves: leaf 2 is promoted past level 0 and has one step.
	three := buildTestTree(encodeAll(
		contractMsg(0, 0, relayRecipientA, 1), contractMsg(1, 0, relayRecipientA, 1), contractMsg(2, 0, relayRecipientA, 1)))
	for i, want := range []uint32{2, 2, 1} {
		if got := binary.BigEndian.Uint32(three.proof(i)[:4]); got != want {
			t.Fatalf("3 leaves, leaf %d: step count %d want %d", i, got, want)
		}
	}
	// 5 leaves: leaf 4 is promoted at levels 0 and 1 and has one step.
	msgs := make([]wmsg, 5)
	for i := range msgs {
		msgs[i] = contractMsg(uint64(i), 0, relayRecipientA, 1)
	}
	five := buildTestTree(encodeAll(msgs...))
	for i, want := range []uint32{3, 3, 3, 3, 1} {
		if got := binary.BigEndian.Uint32(five.proof(i)[:4]); got != want {
			t.Fatalf("5 leaves, leaf %d: step count %d want %d", i, got, want)
		}
	}
}

func TestOutboxProofRoot_Rejects(t *testing.T) {
	msgs := make([]wmsg, 5)
	for i := range msgs {
		msgs[i] = contractMsg(uint64(i), 0, relayRecipientA, int64(i+1))
	}
	elements := encodeAll(msgs...)
	tree := buildTestTree(elements)
	good := tree.proof(1)

	flipSide := append([]byte{}, good...)
	flipSide[4] ^= 1
	wrongSibling := append([]byte{}, good...)
	wrongSibling[5] ^= 0xFF
	badSide := append([]byte{}, good...)
	badSide[4] = 2
	manySteps := make([][]byte, 33)
	for i := range manySteps {
		manySteps[i] = step(0, testHash(byte(i)))
	}

	for _, c := range []struct {
		name  string
		proof []byte
	}{
		{"empty", nil},
		{"short count", []byte{0, 0, 0}},
		{"trailing byte", append(append([]byte{}, good...), 0)},
		{"truncated step", good[:len(good)-1]},
		{"count above length", proofOf(5, step(0, rootOf(1)))},
		{"count below length", proofOf(1, step(0, rootOf(1)), step(0, rootOf(2)))},
		{"side 2", badSide},
		{"count 33 with 33 steps", proofOf(33, manySteps...)},
		{"max count with no steps", proofOf(math.MaxUint32)},
	} {
		if _, err := outboxProofRoot(elements[1], c.proof); err != constants.ErrForbiddenParam {
			t.Fatalf("%s: got %v want ErrForbiddenParam", c.name, err)
		}
	}

	for _, c := range []struct {
		name  string
		leaf  []byte
		proof []byte
	}{
		{"flipped side", elements[1], flipSide},
		{"wrong sibling", elements[1], wrongSibling},
		{"proof of another leaf", elements[1], tree.proof(2)},
		{"other message", elements[2], good},
		{"leaf hash in place of the message", crypto.Hash([]byte{0x00}, elements[1]), good},
	} {
		got, err := outboxProofRoot(c.leaf, c.proof)
		common.FailIfErr(t, err)
		if got == tree.root() {
			t.Fatalf("%s: verified against the real root", c.name)
		}
	}
}

func TestOutboxProofRoot_CountBoundaries(t *testing.T) {
	steps := make([][]byte, 22)
	for i := range steps {
		steps[i] = step(byte(i%2), testHash(byte(i)))
	}
	if _, err := outboxProofRoot([]byte("leaf"), proofOf(22, steps...)); err != nil {
		t.Fatalf("22 steps are read: %v", err)
	}
	// The count is rejected before any step is read, so the error is the
	// same whether or not 23 well-formed steps follow.
	if _, err := outboxProofRoot([]byte("leaf"), proofOf(23, append(steps, step(0, rootOf(9)))...)); err != constants.ErrForbiddenParam {
		t.Fatalf("23 steps: got %v want ErrForbiddenParam", err)
	}
}

func TestOutboxId(t *testing.T) {
	var pre []byte
	pre = binary.BigEndian.AppendUint32(pre, 7)
	pre = binary.BigEndian.AppendUint64(pre, 1234)
	pre = binary.BigEndian.AppendUint64(pre, 5678)
	pre = binary.BigEndian.AppendUint32(pre, 9)
	if len(pre) != 24 {
		t.Fatalf("preimage length %d", len(pre))
	}
	if got := outboxId(7, 1234, 5678, 9); !bytes.Equal(got.Bytes(), crypto.Hash(pre)) {
		t.Fatalf("outboxId mismatch: %s", got)
	}
	seen := map[types.Hash]bool{}
	for _, id := range []types.Hash{outboxId(7, 1234, 5678, 9), outboxId(8, 1234, 5678, 9), outboxId(7, 1235, 5678, 9), outboxId(7, 1234, 5679, 9), outboxId(7, 1234, 5678, 10)} {
		if seen[id] {
			t.Fatal("outboxId must change with each field")
		}
		seen[id] = true
	}
}

func TestDecodeOutboxWithdrawal_DecodesFields(t *testing.T) {
	m := wmsg{
		source: testHash(0x55), input: 0x0102030405060708, outbox: 0x0A0B0C0D,
		recipient: relayRecipientA, asset: qsrAssetId(),
		amount: new(big.Int).Lsh(big.NewInt(3), 130),
	}
	raw := m.encode()
	if len(raw) != 133 {
		t.Fatalf("encoded length %d", len(raw))
	}
	w, err := decodeOutboxMessage(raw)
	common.FailIfErr(t, err)
	if w.SourceContract != m.source || w.InputIndex != m.input || w.OutboxIndex != m.outbox ||
		w.Recipient != m.recipient || w.AssetId != m.asset || w.Amount.Cmp(m.amount) != 0 {
		t.Fatalf("decoded fields mismatch: %+v", w)
	}
}

func TestDecodeOutboxWithdrawal_Rejects(t *testing.T) {
	good := contractMsg(1, 2, relayRecipientA, 5)
	nonCanonical := znnAssetId()
	nonCanonical[0] = 1
	zeroAmount := good
	zeroAmount.amount = big.NewInt(0)
	nonCanonicalMsg := good
	nonCanonicalMsg.asset = nonCanonical
	payload := good
	payload.payloadLen = 1
	toSettlement := good
	toSettlement.recipient = types.SettlementContract
	toToken := good
	toToken.recipient = types.TokenContract
	toPlasma := good
	toPlasma.recipient = types.PlasmaContract
	short := good.encode()[:132]
	long := append(good.encode(), 0)
	kind0 := good
	kind0.kind = kindOf(0)
	kind2 := good.encode()
	kind2[44] = 2

	for _, c := range []struct {
		name string
		raw  []byte
	}{
		{"132 bytes", short},
		{"134 bytes", long},
		{"empty", nil},
		{"kind 0", kind0.encode()},
		{"kind 2 at withdrawal length", kind2},
		{"payload length 1", payload.encode()},
		{"non-canonical asset", nonCanonicalMsg.encode()},
		{"zero amount", zeroAmount.encode()},
		{"settlement recipient", toSettlement.encode()},
		{"token recipient", toToken.encode()},
		{"plasma recipient", toPlasma.encode()},
		{"conformance vector with payload", mustHex(t, conformanceOutboxRejected)},
	} {
		if _, err := decodeOutboxMessage(c.raw); err != constants.ErrForbiddenParam {
			t.Fatalf("%s: got %v want ErrForbiddenParam", c.name, err)
		}
	}
}

func TestDecodeOutboxWithdrawal_ConformanceVectorFields(t *testing.T) {
	raw := mustHex(t, conformanceOutboxRejected)
	raw = append(raw[:129:129], 0, 0, 0, 0)
	if len(raw) != 133 {
		t.Fatalf("length %d", len(raw))
	}
	// The vector's recipient starts with the embedded-contract byte, so
	// the payload fix alone still leaves the message unregistrable.
	if _, err := decodeOutboxMessage(raw); err != constants.ErrForbiddenParam {
		t.Fatalf("embedded recipient: got %v want ErrForbiddenParam", err)
	}
	raw[45] = types.UserAddrByte
	w, err := decodeOutboxMessage(raw)
	common.FailIfErr(t, err)
	wantRecipient := types.Address{}
	if w.SourceContract != types.HexToHashPanic(strings.Repeat("30", 32)) || w.InputIndex != 0 || w.OutboxIndex != 0 ||
		w.Recipient != wantRecipient || w.AssetId != znnAssetId() || w.Amount.Cmp(big.NewInt(1)) != 0 {
		t.Fatalf("decoded fields mismatch: %+v", w)
	}
}

func TestDepositCreditOf(t *testing.T) {
	summary := flowSummary(flowEntry(conformanceAsset, 7, 0), flowEntry(znnAssetId(), 150, 140))
	got, err := depositCreditOf(summary, znnAssetId())
	common.FailIfErr(t, err)
	expectBig(t, "znn credit", got, 150)
	got, err = depositCreditOf(summary, conformanceAsset)
	common.FailIfErr(t, err)
	expectBig(t, "second asset credit", got, 7)
	got, err = depositCreditOf(summary, rootOf(0x09))
	common.FailIfErr(t, err)
	expectBig(t, "unlisted asset", got, 0)
	got, err = depositCreditOf(flowSummary(), znnAssetId())
	common.FailIfErr(t, err)
	expectBig(t, "empty summary", got, 0)
	if _, err := depositCreditOf([]byte{1}, znnAssetId()); err != constants.ErrSettlementInvalidAssetFlow {
		t.Fatalf("malformed summary: got %v", err)
	}
}

// relayFixture holds a finalized batch whose outbox is the given
// messages.
type relayFixture struct {
	storage  db.DB
	elements [][]byte
	tree     *testTree
}

// newRelayFixture stores batch (relayDomain, relayBatch), finalized at
// relayFinalizeAt, with deposit credit 150 and withdrawal debit 140 for
// ZNN. ZNN has a per-batch cap of maxBatch and totalDeposited in
// custody.
func newRelayFixture(t *testing.T, maxBatch, totalDeposited int64, msgs ...wmsg) *relayFixture {
	t.Helper()
	storage := feeTestStorage()
	elements := encodeAll(msgs...)
	tree := buildTestTree(elements)
	first, last := inputSpan(msgs)
	common.FailIfErr(t, (&definition.BatchEntry{
		BatchEntryKey:    definition.BatchEntryKey{DomainId: relayDomain, BatchId: relayBatch},
		FirstInputSeq:    first,
		LastInputSeq:     last,
		OutboxRoot:       tree.root(),
		FinalizeAtHeight: relayFinalizeAt,
		AssetFlowSummary: flowSummary(flowEntry(znnAssetId(), 150, 140)),
	}).Save(storage))
	common.FailIfErr(t, (&definition.AssetConfig{DomainId: relayDomain, AssetId: znnAssetId(), MaxBatchWithdrawal: big.NewInt(maxBatch)}).Save(storage))
	seedCounters(t, storage, relayDomain, znnAssetId(), totalDeposited, 0, 0)
	seedPeak(t, storage, relayDomain, relayPeak)
	return &relayFixture{storage: storage, elements: elements, tree: tree}
}

// relayPeak is the highest max_outbox_per_execution the relay fixtures
// seed for their domain.
const relayPeak = 32

// inputSpan returns the lowest and highest input index of msgs.
func inputSpan(msgs []wmsg) (first, last uint64) {
	first = math.MaxUint64
	for _, m := range msgs {
		if m.input < first {
			first = m.input
		}
		if m.input > last {
			last = m.input
		}
	}
	return first, last
}

func seedPeak(t *testing.T, storage db.DB, domain uint32, peak uint16) {
	t.Helper()
	common.FailIfErr(t, definition.RaisePeakMaxOutboxPerExecution(storage, domain, peak))
}

// setInputRange rewrites the fixture batch's input range.
func (f *relayFixture) setInputRange(t *testing.T, first, last uint64) {
	t.Helper()
	batch, err := definition.GetBatchEntry(f.storage, relayDomain, relayBatch)
	common.FailIfErr(t, err)
	batch.FirstInputSeq, batch.LastInputSeq = first, last
	common.FailIfErr(t, batch.Save(f.storage))
}

func seedCounters(t *testing.T, storage db.DB, domain uint32, asset types.Hash, deposited, reserve, released int64) {
	t.Helper()
	common.FailIfErr(t, (&definition.ConservationCounters{
		DomainId: domain, AssetId: asset,
		TotalDeposited: big.NewInt(deposited), PendingWithdrawalReserve: big.NewInt(reserve), TotalReleased: big.NewInt(released),
	}).Save(storage))
}

func (f *relayFixture) relay(t *testing.T, height uint64, i int) ([]*nom.AccountBlock, error) {
	t.Helper()
	return relayOutboxMessage(f.storage, height, relayDomain, relayBatch, f.elements[i], f.tree.proof(i))
}

// relayErr relays message i and drops the descendant blocks.
func (f *relayFixture) relayErr(t *testing.T, height uint64, i int) error {
	t.Helper()
	_, err := f.relay(t, height, i)
	return err
}

func countersOf(t *testing.T, storage db.DB, domain uint32, asset types.Hash) (deposited, reserve, released int64) {
	t.Helper()
	c, err := definition.GetConservationCounters(storage, domain, asset)
	common.FailIfErr(t, err)
	return c.TotalDeposited.Int64(), c.PendingWithdrawalReserve.Int64(), c.TotalReleased.Int64()
}

// relayState snapshots everything a registration can write.
func (f *relayFixture) relayState(t *testing.T) string {
	t.Helper()
	d, r, rel := countersOf(t, f.storage, relayDomain, znnAssetId())
	meta, err := definition.GetReleaseQueueMeta(f.storage, relayDomain)
	common.FailIfErr(t, err)
	total, err := definition.GetBatchWithdrawalTotal(f.storage, relayDomain, relayBatch, znnAssetId())
	common.FailIfErr(t, err)
	processed := ""
	for _, m := range f.elements {
		w, err := decodeOutboxMessage(m)
		if err != nil {
			continue
		}
		ok, err := definition.IsOutboxProcessed(f.storage, outboxId(relayDomain, relayBatch, w.InputIndex, w.OutboxIndex))
		common.FailIfErr(t, err)
		if ok {
			processed += "1"
		} else {
			processed += "0"
		}
	}
	return fmt.Sprintf("%d/%d/%d head=%d tail=%d contract=%v refund=%v processed=%s",
		d, r, rel, meta.Head, meta.Tail, total.ContractAmount, total.RefundAmount, processed)
}

func (f *relayFixture) expectRejected(t *testing.T, label string, height uint64, i int, want error) {
	t.Helper()
	before := f.relayState(t)
	blocks, err := f.relay(t, height, i)
	expectErr(t, label, err, want)
	if blocks != nil {
		t.Fatalf("%s: rejected relay returned %d blocks", label, len(blocks))
	}
	if after := f.relayState(t); after != before {
		t.Fatalf("%s: rejected relay changed state: %s -> %s", label, before, after)
	}
}

func (f *relayFixture) totals(t *testing.T) (contract, refund int64) {
	t.Helper()
	total, err := definition.GetBatchWithdrawalTotal(f.storage, relayDomain, relayBatch, znnAssetId())
	common.FailIfErr(t, err)
	return total.ContractAmount.Int64(), total.RefundAmount.Int64()
}

func TestRegisterWithdrawal_RegistersAndEnqueues(t *testing.T) {
	f := newRelayFixture(t, 1000, 500, contractMsg(3, 4, relayRecipientA, 40))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))

	_, reserve, released := countersOf(t, f.storage, relayDomain, znnAssetId())
	if reserve != 40 || released != 0 {
		t.Fatalf("counters: reserve %d released %d", reserve, released)
	}
	if contract, refund := f.totals(t); contract != 40 || refund != 0 {
		t.Fatalf("totals: %d/%d", contract, refund)
	}
	id := outboxId(relayDomain, relayBatch, 3, 4)
	processed, err := definition.IsOutboxProcessed(f.storage, id)
	common.FailIfErr(t, err)
	if !processed {
		t.Fatal("outboxId not recorded")
	}
	entry, err := definition.DequeueRelease(f.storage, relayDomain)
	common.FailIfErr(t, err)
	if entry.Recipient != relayRecipientA || entry.AssetId != znnAssetId() || entry.Amount.Int64() != 40 || entry.OutboxId != id {
		t.Fatalf("queue entry mismatch: %+v", entry)
	}
}

func TestRegisterWithdrawal_FinalityIsTheOnlyTimeGate(t *testing.T) {
	f := newRelayFixture(t, 1000, 500, contractMsg(0, 0, relayRecipientA, 1))
	f.expectRejected(t, "before finality", relayFinalizeAt-1, 0, constants.ErrForbiddenParam)
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))
}

func TestRegisterWithdrawal_RejectsMalformedMessage(t *testing.T) {
	f := newRelayFixture(t, 1000, 500, contractMsg(0, 0, relayRecipientA, 1))
	short := f.elements[0][:132]
	_, err := relayOutboxMessage(f.storage, relayFinalizeAt, relayDomain, relayBatch, short, f.tree.proof(0))
	expectErr(t, "short message", err, constants.ErrForbiddenParam)
}

func TestRegisterWithdrawal_MissingBatch(t *testing.T) {
	f := newRelayFixture(t, 1000, 500, contractMsg(0, 0, relayRecipientA, 1))
	for _, c := range []struct {
		domain uint32
		batch  uint64
	}{{relayDomain, 1}, {2, relayBatch}, {99, 99}} {
		_, err := relayOutboxMessage(f.storage, relayFinalizeAt, c.domain, c.batch, f.elements[0], f.tree.proof(0))
		expectErr(t, "missing batch", err, constants.ErrForbiddenParam)
	}
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))
}

func TestRegisterWithdrawal_ProofBoundToDomainAndBatch(t *testing.T) {
	f := newRelayFixture(t, 1000, 500, contractMsg(0, 0, relayRecipientA, 1))
	// Batches (2, 0) and (1, 1) exist with other roots.
	for _, key := range []definition.BatchEntryKey{{DomainId: 2, BatchId: 0}, {DomainId: relayDomain, BatchId: 1}} {
		common.FailIfErr(t, (&definition.BatchEntry{BatchEntryKey: key, OutboxRoot: rootOf(0x99), FinalizeAtHeight: 1}).Save(f.storage))
	}
	seedPeak(t, f.storage, 2, relayPeak)
	before := f.relayState(t)
	for _, key := range []definition.BatchEntryKey{{DomainId: 2, BatchId: 0}, {DomainId: relayDomain, BatchId: 1}} {
		_, err := relayOutboxMessage(f.storage, relayFinalizeAt, key.DomainId, key.BatchId, f.elements[0], f.tree.proof(0))
		expectErr(t, "mismatched domain or batch", err, constants.ErrForbiddenParam)
	}
	if f.relayState(t) != before {
		t.Fatal("mismatched relay changed state")
	}
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))
}

func TestRegisterWithdrawal_RejectsBadProofs(t *testing.T) {
	f := newRelayFixture(t, 1000, 500,
		contractMsg(0, 0, relayRecipientA, 1), contractMsg(1, 0, relayRecipientA, 2), contractMsg(2, 0, relayRecipientA, 3))
	good := f.tree.proof(0)
	wrongSibling := append([]byte{}, good...)
	wrongSibling[10] ^= 1
	for _, c := range []struct {
		name  string
		proof []byte
	}{
		{"empty", nil},
		{"trailing byte", append(append([]byte{}, good...), 0)},
		{"wrong sibling", wrongSibling},
		{"proof of another leaf", f.tree.proof(1)},
		{"count 33", proofOf(33)},
		{"side 2", proofOf(1, step(2, rootOf(1)))},
	} {
		before := f.relayState(t)
		_, err := relayOutboxMessage(f.storage, relayFinalizeAt, relayDomain, relayBatch, f.elements[0], c.proof)
		expectErr(t, c.name, err, constants.ErrForbiddenParam)
		if f.relayState(t) != before {
			t.Fatalf("%s: state changed", c.name)
		}
	}
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))
}

func TestRegisterWithdrawal_Replay(t *testing.T) {
	f := newRelayFixture(t, 1000, 500, contractMsg(0, 0, relayRecipientA, 40))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))
	f.expectRejected(t, "replay", relayFinalizeAt+5, 0, constants.ErrSettlementOutboxProcessed)
	meta, err := definition.GetReleaseQueueMeta(f.storage, relayDomain)
	common.FailIfErr(t, err)
	if meta.Tail-meta.Head != 1 {
		t.Fatalf("expected one queued entry, got %d", meta.Tail-meta.Head)
	}
}

func TestRegisterWithdrawal_InertMessagesRecordNothing(t *testing.T) {
	embedded := contractMsg(0, 0, types.SettlementContract, 5)
	zero := contractMsg(1, 0, relayRecipientA, 0)
	kind0 := contractMsg(2, 0, relayRecipientA, 5)
	kind0.kind = kindOf(0)
	f := newRelayFixture(t, 1000, 500, embedded, zero, kind0)
	// The tree commits to the inert messages, so each proof is valid and
	// only the message rules reject them.
	for i, name := range []string{"embedded recipient", "zero amount", "kind 0"} {
		err := f.relayErr(t, relayFinalizeAt, i)
		expectErr(t, name, err, constants.ErrForbiddenParam)
	}
	if got := f.relayState(t); got != "500/0/0 head=0 tail=0 contract=0 refund=0 processed=" {
		t.Fatalf("inert relays changed state: %s", got)
	}
	for _, id := range []types.Hash{outboxId(relayDomain, relayBatch, 0, 0), outboxId(relayDomain, relayBatch, 1, 0), outboxId(relayDomain, relayBatch, 2, 0)} {
		processed, err := definition.IsOutboxProcessed(f.storage, id)
		common.FailIfErr(t, err)
		if processed {
			t.Fatal("an inert message recorded its outboxId")
		}
	}
}

func TestRegisterWithdrawal_ContractCap(t *testing.T) {
	f := newRelayFixture(t, 100, 500,
		contractMsg(0, 0, relayRecipientA, 60), contractMsg(1, 0, relayRecipientA, 40), contractMsg(2, 0, relayRecipientA, 1))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 1)) // exactly at the cap
	f.expectRejected(t, "one unit above the cap", relayFinalizeAt, 2, constants.ErrSettlementWithdrawalCapExceeded)
	if contract, _ := f.totals(t); contract != 100 {
		t.Fatalf("contract total %d", contract)
	}
}

func TestRegisterWithdrawal_RefundCapIsDepositCredit(t *testing.T) {
	// deposit_credit 150, withdrawal_debit 140. The refund cap is the
	// credit; the contract cap is far below it.
	f := newRelayFixture(t, 10, 500,
		refundMsg(0, 0, relayRecipientA, 100), refundMsg(1, 0, relayRecipientB, 50), refundMsg(2, 0, relayRecipientA, 1))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0)) // 100 > MaxBatchWithdrawal 10, still accepted
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 1)) // exactly 150
	f.expectRejected(t, "one unit above the credit", relayFinalizeAt, 2, constants.ErrSettlementWithdrawalCapExceeded)
	if contract, refund := f.totals(t); contract != 0 || refund != 150 {
		t.Fatalf("totals: %d/%d", contract, refund)
	}
}

func TestRegisterWithdrawal_RefundInUnlistedAssetHasZeroCap(t *testing.T) {
	m := refundMsg(0, 0, relayRecipientA, 1)
	m.asset = qsrAssetId()
	f := newRelayFixture(t, 1000, 500, m)
	seedCounters(t, f.storage, relayDomain, qsrAssetId(), 500, 0, 0)
	before := f.relayState(t)
	expectErr(t, "unlisted asset refund", f.relayErr(t, relayFinalizeAt, 0), constants.ErrSettlementWithdrawalCapExceeded)
	if f.relayState(t) != before {
		t.Fatal("state changed")
	}
}

func TestRegisterWithdrawal_ContractWithdrawalNeedsAssetConfig(t *testing.T) {
	m := contractMsg(0, 0, relayRecipientA, 1)
	m.asset = qsrAssetId()
	f := newRelayFixture(t, 1000, 500, m)
	f.expectRejected(t, "no asset config", relayFinalizeAt, 0, constants.ErrForbiddenParam)
}

func TestRegisterWithdrawal_RefundAndContractTotalsAreSeparate(t *testing.T) {
	f := newRelayFixture(t, 100, 500,
		contractMsg(0, 0, relayRecipientA, 100), refundMsg(1, 0, relayRecipientB, 150), contractMsg(2, 0, relayRecipientA, 1), refundMsg(3, 0, relayRecipientB, 1))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 1))
	if contract, refund := f.totals(t); contract != 100 || refund != 150 {
		t.Fatalf("totals: %d/%d", contract, refund)
	}
	f.expectRejected(t, "contract cap full", relayFinalizeAt, 2, constants.ErrSettlementWithdrawalCapExceeded)
	f.expectRejected(t, "refund cap full", relayFinalizeAt, 3, constants.ErrSettlementWithdrawalCapExceeded)
}

func TestRegisterWithdrawal_TotalsArePerBatchAndAsset(t *testing.T) {
	zeroCredit := wmsg{source: testHash(0x77), input: 0, outbox: 0, recipient: relayRecipientA, amount: big.NewInt(100)}
	f := newRelayFixture(t, 100, 500, zeroCredit)
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))

	// A second batch with the same message shape starts from zero.
	second := encodeAll(contractMsg(5, 0, relayRecipientA, 100))
	tree2 := buildTestTree(second)
	common.FailIfErr(t, (&definition.BatchEntry{
		BatchEntryKey: definition.BatchEntryKey{DomainId: relayDomain, BatchId: 1},
		FirstInputSeq: 5, LastInputSeq: 5,
		OutboxRoot: tree2.root(), FinalizeAtHeight: 1, AssetFlowSummary: flowSummary(),
	}).Save(f.storage))
	_, err := relayOutboxMessage(f.storage, relayFinalizeAt, relayDomain, 1, second[0], tree2.proof(0))
	common.FailIfErr(t, err)

	// A second asset starts from zero too.
	qsr := contractMsg(6, 0, relayRecipientA, 100)
	qsr.asset = qsrAssetId()
	third := encodeAll(qsr)
	tree3 := buildTestTree(third)
	common.FailIfErr(t, (&definition.BatchEntry{
		BatchEntryKey: definition.BatchEntryKey{DomainId: relayDomain, BatchId: 2},
		FirstInputSeq: 6, LastInputSeq: 6,
		OutboxRoot: tree3.root(), FinalizeAtHeight: 1, AssetFlowSummary: flowSummary(),
	}).Save(f.storage))
	common.FailIfErr(t, (&definition.AssetConfig{DomainId: relayDomain, AssetId: qsrAssetId(), MaxBatchWithdrawal: big.NewInt(100)}).Save(f.storage))
	seedCounters(t, f.storage, relayDomain, qsrAssetId(), 500, 0, 0)
	_, err = relayOutboxMessage(f.storage, relayFinalizeAt, relayDomain, 2, third[0], tree3.proof(0))
	common.FailIfErr(t, err)
}

func TestRegisterWithdrawal_InputIndexOutsideBatchRangeIsRejected(t *testing.T) {
	f := newRelayFixture(t, 1000, 500, contractMsg(1<<40, 7, relayRecipientA, 1))
	f.setInputRange(t, 0, 10)
	f.expectRejected(t, "input index above the batch range", relayFinalizeAt, 0, constants.ErrForbiddenParam)
}

func TestRegisterWithdrawal_ConservationViolation(t *testing.T) {
	// The cap has room (1000), custody does not (30 deposited).
	f := newRelayFixture(t, 1000, 30, contractMsg(0, 0, relayRecipientA, 20), contractMsg(1, 0, relayRecipientA, 11))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))
	f.expectRejected(t, "reserve above custody", relayFinalizeAt, 1, constants.ErrSettlementConservationViolated)
	// Released funds count against custody too.
	seedCounters(t, f.storage, relayDomain, znnAssetId(), 30, 20, 10)
	f.expectRejected(t, "released plus reserved above custody", relayFinalizeAt, 1, constants.ErrSettlementConservationViolated)
	// The id stays free: more custody lets the same relay through.
	seedCounters(t, f.storage, relayDomain, znnAssetId(), 41, 20, 0)
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 1))
}

func TestRegisterWithdrawal_RelayPause(t *testing.T) {
	for _, c := range []struct {
		name    string
		pause   func(db.DB)
		blocked bool
	}{
		{"global relay", func(s db.DB) { common.FailIfErr(t, (&definition.PauseState{RelayPaused: true}).SaveGlobal(s)) }, true},
		{"domain relay", func(s db.DB) {
			common.FailIfErr(t, (&definition.PauseState{RelayPaused: true}).SaveDomain(s, relayDomain))
		}, true},
		{"other domain relay", func(s db.DB) { common.FailIfErr(t, (&definition.PauseState{RelayPaused: true}).SaveDomain(s, 2)) }, false},
		{"global submit", func(s db.DB) { common.FailIfErr(t, (&definition.PauseState{SubmitPaused: true}).SaveGlobal(s)) }, false},
		{"domain submit", func(s db.DB) {
			common.FailIfErr(t, (&definition.PauseState{SubmitPaused: true}).SaveDomain(s, relayDomain))
		}, false},
	} {
		f := newRelayFixture(t, 1000, 500, contractMsg(0, 0, relayRecipientA, 5))
		c.pause(f.storage)
		if c.blocked {
			f.expectRejected(t, c.name, relayFinalizeAt, 0, constants.ErrSettlementRelayPaused)
		} else if err := f.relayErr(t, relayFinalizeAt, 0); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
}

func TestRegisterWithdrawal_PausedDomainStatusStillRegisters(t *testing.T) {
	f := newRelayFixture(t, 1000, 500, contractMsg(0, 0, relayRecipientA, 5))
	common.FailIfErr(t, (&definition.DomainRecord{DomainRecordKey: definition.DomainRecordKey{DomainId: relayDomain}, DomainClass: 1, Status: definition.DomainStatusPaused}).Save(f.storage))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))
}

func TestRegisterWithdrawal_MessagesOfOneBatchRegisterIndependently(t *testing.T) {
	msgs := make([]wmsg, 5)
	for i := range msgs {
		msgs[i] = contractMsg(uint64(i), 0, relayRecipientA, int64(i+1))
	}
	f := newRelayFixture(t, 1000, 500, msgs...)
	for i := range msgs {
		common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, i))
	}
	if _, reserve, _ := countersOf(t, f.storage, relayDomain, znnAssetId()); reserve != 15 {
		t.Fatalf("reserve %d", reserve)
	}
}

// releaseFixture queues n ZNN withdrawals of amounts 1 to n,
// alternating recipients, through registerWithdrawal.
func releaseFixture(t *testing.T, n int) *relayFixture {
	t.Helper()
	msgs := make([]wmsg, n)
	for i := range msgs {
		to := relayRecipientA
		if i%2 == 1 {
			to = relayRecipientB
		}
		msgs[i] = contractMsg(uint64(i), 0, to, int64(i+1))
	}
	f := newRelayFixture(t, 1000, 1000, msgs...)
	for i := range msgs {
		common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, i))
	}
	return f
}

func sendsSummary(sends []*nom.AccountBlock) string {
	out := ""
	for _, s := range sends {
		out += fmt.Sprintf("%s:%v:%s;", s.ToAddress, s.Amount, s.TokenStandard)
	}
	return out
}

func TestReleaseWithdrawals_SeventeenEntriesTwoCalls(t *testing.T) {
	f := releaseFixture(t, 17)
	const first = uint64(1000)

	sends, err := releaseWithdrawals(f.storage, first, relayDomain)
	common.FailIfErr(t, err)
	if len(sends) != constants.MaxWithdrawalsPerUpdate {
		t.Fatalf("expected %d sends, got %d", constants.MaxWithdrawalsPerUpdate, len(sends))
	}
	for i, s := range sends {
		to := relayRecipientA
		if i%2 == 1 {
			to = relayRecipientB
		}
		if s.Address != types.SettlementContract || s.ToAddress != to || s.BlockType != nom.BlockTypeContractSend ||
			s.Amount.Int64() != int64(i+1) || s.TokenStandard != types.ZnnTokenStandard || len(s.Data) != 0 {
			t.Fatalf("send %d mismatch: %+v", i, s)
		}
	}
	// Amounts 1..16 released, amount 17 pending.
	_, reserve, released := countersOf(t, f.storage, relayDomain, znnAssetId())
	if released != 136 || reserve != 17 {
		t.Fatalf("after first call: released %d reserve %d", released, reserve)
	}

	_, err = releaseWithdrawals(f.storage, first, relayDomain)
	expectErr(t, "inside the rate limit", err, constants.ErrUpdateTooRecent)
	_, reserve, released = countersOf(t, f.storage, relayDomain, znnAssetId())
	if released != 136 || reserve != 17 {
		t.Fatalf("rejected call changed counters: released %d reserve %d", released, reserve)
	}

	sends, err = releaseWithdrawals(f.storage, first+1, relayDomain)
	common.FailIfErr(t, err)
	if len(sends) != 1 || sends[0].Amount.Int64() != 17 || sends[0].ToAddress != relayRecipientA {
		t.Fatalf("second call: %s", sendsSummary(sends))
	}
	_, reserve, released = countersOf(t, f.storage, relayDomain, znnAssetId())
	if released != 153 || reserve != 0 {
		t.Fatalf("after second call: released %d reserve %d", released, reserve)
	}
}

func TestReleaseWithdrawals_ExactlyOneBatchOfSixteen(t *testing.T) {
	f := releaseFixture(t, 16)
	sends, err := releaseWithdrawals(f.storage, 500, relayDomain)
	common.FailIfErr(t, err)
	if len(sends) != 16 {
		t.Fatalf("got %d sends", len(sends))
	}
	_, err = releaseWithdrawals(f.storage, 500+constants.ReleaseIntervalMomentums, relayDomain)
	expectErr(t, "drained queue", err, constants.ErrNothingToWithdraw)
}

func TestReleaseWithdrawals_EmptyQueueLeavesRateLimitUntouched(t *testing.T) {
	f := newRelayFixture(t, 1000, 1000, contractMsg(0, 0, relayRecipientA, 5))
	_, err := releaseWithdrawals(f.storage, 700, relayDomain)
	expectErr(t, "empty queue", err, constants.ErrNothingToWithdraw)
	limit, err := definition.GetReleaseRateLimit(f.storage, relayDomain)
	common.FailIfErr(t, err)
	if limit.Height != 0 {
		t.Fatalf("empty call stamped the rate limit at %d", limit.Height)
	}
	// The next release is not delayed by the failed call.
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))
	sends, err := releaseWithdrawals(f.storage, 701, relayDomain)
	common.FailIfErr(t, err)
	if len(sends) != 1 {
		t.Fatalf("got %d sends", len(sends))
	}
}

func TestReleaseWithdrawals_FirstCallPassesAtAnyHeight(t *testing.T) {
	f := releaseFixture(t, 1)
	_, err := releaseWithdrawals(f.storage, 1, relayDomain)
	common.FailIfErr(t, err)
	limit, err := definition.GetReleaseRateLimit(f.storage, relayDomain)
	common.FailIfErr(t, err)
	if limit.Height != 1 {
		t.Fatalf("rate limit height %d", limit.Height)
	}
}

func TestReleaseWithdrawals_RateLimitIsPerDomain(t *testing.T) {
	f := releaseFixture(t, 17)
	// Domain 2 has its own queued withdrawal.
	common.FailIfErr(t, definition.EnqueueRelease(f.storage, 2, &definition.ReleaseQueueEntry{
		Recipient: relayRecipientB, AssetId: znnAssetId(), Amount: big.NewInt(3), OutboxId: rootOf(0x61),
	}))
	seedCounters(t, f.storage, 2, znnAssetId(), 3, 3, 0)

	_, err := releaseWithdrawals(f.storage, 1000, relayDomain)
	common.FailIfErr(t, err)
	sends, err := releaseWithdrawals(f.storage, 1000, 2)
	common.FailIfErr(t, err)
	if len(sends) != 1 || sends[0].Amount.Int64() != 3 {
		t.Fatalf("domain 2 release: %s", sendsSummary(sends))
	}
	_, err = releaseWithdrawals(f.storage, 1000, relayDomain)
	expectErr(t, "domain 1 stays limited", err, constants.ErrUpdateTooRecent)
}

func TestReleaseWithdrawals_MixedAssetsInOrder(t *testing.T) {
	qsrMsg := contractMsg(1, 0, relayRecipientB, 7)
	qsrMsg.asset = qsrAssetId()
	f := newRelayFixture(t, 1000, 1000, contractMsg(0, 0, relayRecipientA, 5), qsrMsg, contractMsg(2, 0, relayRecipientA, 6))
	common.FailIfErr(t, (&definition.AssetConfig{DomainId: relayDomain, AssetId: qsrAssetId(), MaxBatchWithdrawal: big.NewInt(100)}).Save(f.storage))
	seedCounters(t, f.storage, relayDomain, qsrAssetId(), 50, 0, 0)
	for i := 0; i < 3; i++ {
		common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, i))
	}

	sends, err := releaseWithdrawals(f.storage, 10, relayDomain)
	common.FailIfErr(t, err)
	want := fmt.Sprintf("%s:5:%s;%s:7:%s;%s:6:%s;", relayRecipientA, types.ZnnTokenStandard, relayRecipientB, types.QsrTokenStandard, relayRecipientA, types.ZnnTokenStandard)
	if got := sendsSummary(sends); got != want {
		t.Fatalf("sends: got %s want %s", got, want)
	}
	_, reserve, released := countersOf(t, f.storage, relayDomain, znnAssetId())
	if reserve != 0 || released != 11 {
		t.Fatalf("znn counters: reserve %d released %d", reserve, released)
	}
	_, reserve, released = countersOf(t, f.storage, relayDomain, qsrAssetId())
	if reserve != 0 || released != 7 {
		t.Fatalf("qsr counters: reserve %d released %d", reserve, released)
	}
}

func TestReleaseWithdrawals_KeepsCustodyInvariant(t *testing.T) {
	f := releaseFixture(t, 3)
	before := func() int64 {
		_, reserve, released := countersOf(t, f.storage, relayDomain, znnAssetId())
		return reserve + released
	}
	total := before()
	_, err := releaseWithdrawals(f.storage, 5, relayDomain)
	common.FailIfErr(t, err)
	if after := before(); after != total {
		t.Fatalf("released plus reserved changed: %d -> %d", total, after)
	}
}

func TestReleaseWithdrawals_RelayPauseBlocksThenReleasesInOrder(t *testing.T) {
	f := releaseFixture(t, 3)
	common.FailIfErr(t, (&definition.PauseState{RelayPaused: true}).SaveDomain(f.storage, relayDomain))
	before := f.relayState(t)
	_, err := releaseWithdrawals(f.storage, 10, relayDomain)
	expectErr(t, "paused", err, constants.ErrSettlementRelayPaused)
	if f.relayState(t) != before {
		t.Fatal("paused release changed state")
	}
	if limit, _ := definition.GetReleaseRateLimit(f.storage, relayDomain); limit.Height != 0 {
		t.Fatal("paused release stamped the rate limit")
	}

	common.FailIfErr(t, (&definition.PauseState{}).SaveDomain(f.storage, relayDomain))
	sends, err := releaseWithdrawals(f.storage, 11, relayDomain)
	common.FailIfErr(t, err)
	amounts := ""
	for _, s := range sends {
		amounts += s.Amount.String() + ","
	}
	if amounts != "1,2,3," {
		t.Fatalf("release order after unpause: %s", amounts)
	}
}

func TestReleaseWithdrawals_PauseScopes(t *testing.T) {
	for _, c := range []struct {
		name    string
		pause   func(db.DB)
		blocked bool
	}{
		{"global relay", func(s db.DB) { common.FailIfErr(t, (&definition.PauseState{RelayPaused: true}).SaveGlobal(s)) }, true},
		{"other domain relay", func(s db.DB) { common.FailIfErr(t, (&definition.PauseState{RelayPaused: true}).SaveDomain(s, 2)) }, false},
		{"global submit", func(s db.DB) { common.FailIfErr(t, (&definition.PauseState{SubmitPaused: true}).SaveGlobal(s)) }, false},
		{"domain submit", func(s db.DB) {
			common.FailIfErr(t, (&definition.PauseState{SubmitPaused: true}).SaveDomain(s, relayDomain))
		}, false},
	} {
		f := releaseFixture(t, 1)
		c.pause(f.storage)
		_, err := releaseWithdrawals(f.storage, 10, relayDomain)
		if c.blocked {
			expectErr(t, c.name, err, constants.ErrSettlementRelayPaused)
		} else {
			common.FailIfErr(t, err)
		}
	}
}

func TestSettlementRelayMessageValidateSendBlock(t *testing.T) {
	method := &SettlementRelayMessageMethod{MethodName: definition.SettlementRelayMessageMethodName}
	good := contractMsg(0, 0, relayRecipientA, 5).encode()
	block := func(amount int64, message, proof []byte) *nom.AccountBlock {
		data, err := definition.ABISettlement.PackMethod(method.MethodName, relayDomain, relayBatch, message, proof)
		common.FailIfErr(t, err)
		return &nom.AccountBlock{Address: relayRecipientA, Amount: big.NewInt(amount), Data: data}
	}
	common.FailIfErr(t, method.ValidateSendBlock(block(0, good, nil)))
	expectErr(t, "attached amount", method.ValidateSendBlock(block(1, good, nil)), constants.ErrInvalidTokenOrAmount)
	expectErr(t, "malformed message", method.ValidateSendBlock(block(0, good[:132], nil)), constants.ErrForbiddenParam)
	expectErr(t, "garbage data", method.ValidateSendBlock(&nom.AccountBlock{Amount: big.NewInt(0), Data: []byte{1, 2, 3}}), constants.ErrUnpackError)

	burn := burnMsg(testHash(0x77), 0, 0, 5).encode()
	common.FailIfErr(t, method.ValidateSendBlock(block(0, burn, nil)))
	expectErr(t, "112-byte burn", method.ValidateSendBlock(block(0, burn[:112], nil)), constants.ErrForbiddenParam)

	plasma, err := method.GetPlasma(&constants.PlasmaTable{EmbeddedSimple: 1, EmbeddedWWithdraw: 2})
	common.FailIfErr(t, err)
	if plasma != 2 {
		t.Fatalf("plasma %d, want the EmbeddedWWithdraw tier", plasma)
	}
}

type leafField struct {
	name  string
	width int
}

// splitLeaf cuts a canonical input leaf into named fields. A width of -1
// is a length-prefixed Bytes field, and the slice holds the data only.
func splitLeaf(t *testing.T, leaf []byte, fields []leafField) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	rest := leaf
	for _, f := range fields {
		width := f.width
		if width == -1 {
			if len(rest) < 4 {
				t.Fatalf("field %s: leaf too short for a length prefix", f.name)
			}
			width = int(binary.BigEndian.Uint32(rest[:4]))
			rest = rest[4:]
		}
		if width > len(rest) {
			t.Fatalf("field %s: need %d bytes, have %d", f.name, width, len(rest))
		}
		out[f.name] = rest[:width]
		rest = rest[width:]
	}
	if len(rest) != 0 {
		t.Fatalf("%d trailing bytes after the last field", len(rest))
	}
	return out
}

func beUint32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
func beUint64(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }

func TestInputMethods_MatchConformanceLeafFields(t *testing.T) {
	elements := conformanceElements(t)
	fill := func(b byte, n int) []byte { return bytes.Repeat([]byte{b}, n) }
	hashOf := func(b byte) types.Hash { return types.BytesToHashPanic(fill(b, 32)) }
	znnAsset := definition.AssetIdFromZTS(types.ZnnTokenStandard)
	qsrAsset := definition.AssetIdFromZTS(types.QsrTokenStandard)
	one := make([]byte, 32)
	one[31] = 1
	two := make([]byte, 32)
	two[31] = 2
	head := []leafField{{"input_kind", 1}, {"source_account_block_hash", 32}}

	rows := []struct {
		name   string
		kind   int
		method string
		args   []interface{}
		param  interface{}
		tail   []leafField
		// settle maps the unpacked param to its leaf fields
		settle func(p interface{}) map[string][]byte
	}{
		{
			name: "CallL2", kind: 0, method: definition.SettlementCallL2MethodName,
			args:  []interface{}{uint32(1), hashOf(0x11), uint64(100), []byte("call")},
			param: new(SettlementCallL2Param),
			tail:  []leafField{{"target_contract", 32}, {"plasma_limit", 8}, {"deposit_asset", 32}, {"deposit_amount", 32}, {"payload", -1}},
			settle: func(p interface{}) map[string][]byte {
				v := p.(*SettlementCallL2Param)
				return map[string][]byte{"target_contract": v.TargetContract.Bytes(), "plasma_limit": beUint64(v.PlasmaLimit), "payload": v.Payload,
					"deposit_asset": znnAsset.Bytes(), "deposit_amount": one}
			},
		},
		{
			name: "Deposit", kind: 1, method: definition.SettlementDepositMethodName,
			args:  []interface{}{uint32(1), hashOf(0x13), uint64(200)},
			param: new(SettlementDepositParam),
			tail:  []leafField{{"target_contract", 32}, {"plasma_limit", 8}, {"deposit_asset", 32}, {"deposit_amount", 32}},
			settle: func(p interface{}) map[string][]byte {
				v := p.(*SettlementDepositParam)
				return map[string][]byte{"target_contract": v.TargetContract.Bytes(), "plasma_limit": beUint64(v.PlasmaLimit),
					"deposit_asset": qsrAsset.Bytes(), "deposit_amount": two}
			},
		},
		{
			name: "BuyStorage", kind: 7, method: definition.SettlementBuyStorageMethodName,
			args:  []interface{}{uint32(1), hashOf(0x23), uint64(4096)},
			param: new(SettlementBuyStorageParam),
			tail:  []leafField{{"contract_id", 32}, {"bytes", 8}},
			settle: func(p interface{}) map[string][]byte {
				v := p.(*SettlementBuyStorageParam)
				return map[string][]byte{"contract_id": v.ContractId.Bytes(), "bytes": beUint64(v.Bytes)}
			},
		},
	}

	for _, row := range rows {
		kind := row.kind
		t.Run(row.name, func(t *testing.T) {
			data, err := definition.ABISettlement.PackMethod(row.method, row.args...)
			if err != nil {
				t.Fatalf("kind %d: pack: %v", kind, err)
			}
			if err := definition.ABISettlement.UnpackMethod(row.param, row.method, data); err != nil {
				t.Fatalf("kind %d: unpack: %v", kind, err)
			}
			leaf := splitLeaf(t, elements[kind], append(append([]leafField{}, head...), row.tail...))
			got := row.settle(row.param)
			got["input_kind"] = []byte{byte(kind)}
			got["source_account_block_hash"] = leaf["source_account_block_hash"]
			for name := range leaf {
				if _, ok := got[name]; !ok {
					t.Errorf("kind %d: field %s is in the leaf but not in the method", kind, name)
				}
			}
			for name, value := range got {
				want, ok := leaf[name]
				if !ok {
					t.Errorf("kind %d: field %s is in the method but not in the leaf", kind, name)
					continue
				}
				if !bytes.Equal(value, want) {
					t.Errorf("kind %d: field %s: method %x, leaf %x", kind, name, value, want)
				}
			}
		})
	}
}

func TestOutboxProofRoot_FrozenConformanceVector(t *testing.T) {
	elements := conformanceElements(t)
	if got := hex.EncodeToString(buildTestTree(elements[:5]).root().Bytes()); got != conformancePrefixRoot {
		t.Fatalf("prefix tree root: got %s want %s", got, conformancePrefixRoot)
	}

	for _, list := range []struct {
		name     string
		elements [][]byte
		proofs   []string
		root     string
	}{
		{"eight elements", elements, conformanceInputRootProofs, conformanceInputRoot},
		{"five elements", elements[:5], conformancePrefixProofs, conformancePrefixRoot},
	} {
		tree := buildTestTree(list.elements)
		want := types.HexToHashPanic(list.root)
		for i, e := range list.elements {
			if got := hex.EncodeToString(tree.proof(i)); got != list.proofs[i] {
				t.Fatalf("%s leaf %d: reference proof %s want %s", list.name, i, got, list.proofs[i])
			}
			frozen := mustHex(t, list.proofs[i])
			got, err := outboxProofRoot(e, frozen)
			common.FailIfErr(t, err)
			if got != want {
				t.Fatalf("%s leaf %d: proof root %s want %s", list.name, i, got, want)
			}

			tampered := append([]byte(nil), frozen...)
			tampered[len(tampered)-1] ^= 0x01
			if got, err := outboxProofRoot(e, tampered); err == nil && got == want {
				t.Fatalf("%s leaf %d: tampered proof still reaches the root", list.name, i)
			}
		}
	}
}

// depositContext serves a custody deposit from a storage; the deposit
// reads nothing else from the context when the asset has a config.
type depositContext struct {
	vm_context.AccountVmContext
	storage db.DB
}

func (c *depositContext) Storage() db.DB { return c.storage }

func TestCustodyDeposit_RejectsTotalDepositedPastU256(t *testing.T) {
	storage := feeTestStorage()
	asset := definition.AssetIdFromZTS(types.ZnnTokenStandard)
	common.FailIfErr(t, (&definition.AssetConfig{DomainId: 1, AssetId: asset, MaxBatchWithdrawal: common.BigP256m1}).Save(storage))
	start := new(big.Int).Sub(common.BigP256m1, big.NewInt(5))
	common.FailIfErr(t, (&definition.ConservationCounters{
		DomainId:                 1,
		AssetId:                  asset,
		TotalDeposited:           start,
		PendingWithdrawalReserve: big.NewInt(0),
		TotalReleased:            big.NewInt(0),
	}).Save(storage))
	context := &depositContext{storage: storage}
	send := func(amount int64) *nom.AccountBlock {
		return &nom.AccountBlock{TokenStandard: types.ZnnTokenStandard, Amount: big.NewInt(amount)}
	}

	if _, err := custodyDeposit(context, 1, send(6)); err != constants.ErrInvalidTokenOrAmount {
		t.Fatalf("expected ErrInvalidTokenOrAmount, got %v", err)
	}
	counters, err := definition.GetConservationCounters(storage, 1, asset)
	common.FailIfErr(t, err)
	if counters.TotalDeposited.Cmp(start) != 0 {
		t.Fatalf("expected counters unchanged, got %v", counters.TotalDeposited)
	}

	if _, err := custodyDeposit(context, 1, send(5)); err != nil {
		t.Fatalf("expected the deposit to succeed, got %v", err)
	}
	counters, err = definition.GetConservationCounters(storage, 1, asset)
	common.FailIfErr(t, err)
	if counters.TotalDeposited.Cmp(common.BigP256m1) != 0 {
		t.Fatalf("expected TotalDeposited at the bound, got %v", counters.TotalDeposited)
	}
}

// tokenStore serves token owners to the classification read.
type tokenStore struct {
	store.Momentum
	owners map[types.ZenonTokenStandard]types.Address
	err    error
	reads  int
}

func (s *tokenStore) GetTokenInfoByTs(ts types.ZenonTokenStandard) (*definition.TokenInfo, error) {
	s.reads++
	if s.err != nil {
		return nil, s.err
	}
	owner, ok := s.owners[ts]
	if !ok {
		return nil, constants.ErrDataNonExistent
	}
	return &definition.TokenInfo{Owner: owner}, nil
}

type classifyContext struct {
	vm_context.AccountVmContext
	storage  db.DB
	momentum store.Momentum
}

func (c *classifyContext) Storage() db.DB                { return c.storage }
func (c *classifyContext) MomentumStore() store.Momentum { return c.momentum }

var (
	userOwnedToken     = types.ZenonTokenStandard{1, 2, 3}
	embeddedOwnedToken = types.ZenonTokenStandard{4, 5, 6}
)

func newClassifyContext(tokens *tokenStore) *classifyContext {
	return &classifyContext{storage: feeTestStorage(), momentum: tokens}
}

func classifyTokens() *tokenStore {
	return &tokenStore{owners: map[types.ZenonTokenStandard]types.Address{
		userOwnedToken:         feeTestAddress(0x11),
		embeddedOwnedToken:     types.BridgeContract,
		types.ZnnTokenStandard: feeTestAddress(0x22),
		types.QsrTokenStandard: feeTestAddress(0x33),
	}}
}

func TestIsEmbeddedOwned_ZnnAndQsrWithoutOwnerRead(t *testing.T) {
	tokens := classifyTokens()
	context := newClassifyContext(tokens)
	for _, zts := range []types.ZenonTokenStandard{types.ZnnTokenStandard, types.QsrTokenStandard} {
		embedded, err := isEmbeddedOwned(context, zts)
		common.FailIfErr(t, err)
		if !embedded {
			t.Fatalf("expected %v to be embedded-owned despite a user owner", zts)
		}
	}
	if tokens.reads != 0 {
		t.Fatalf("expected no token reads, got %d", tokens.reads)
	}
}

func TestIsEmbeddedOwned_ClassifiesByOwner(t *testing.T) {
	context := newClassifyContext(classifyTokens())
	cases := []struct {
		name string
		zts  types.ZenonTokenStandard
		want bool
	}{
		{"user owner", userOwnedToken, false},
		{"embedded owner", embeddedOwnedToken, true},
		{"no token record", types.ZenonTokenStandard{9, 9, 9}, false},
	}
	for _, c := range cases {
		got, err := isEmbeddedOwned(context, c.zts)
		common.FailIfErr(t, err)
		if got != c.want {
			t.Fatalf("%s: expected %v, got %v", c.name, c.want, got)
		}
	}
}

func TestIsEmbeddedOwned_PropagatesReadError(t *testing.T) {
	boom := fmt.Errorf("token read failed")
	context := newClassifyContext(&tokenStore{err: boom})
	if _, err := isEmbeddedOwned(context, userOwnedToken); err != boom {
		t.Fatalf("expected the read error, got %v", err)
	}
}

func TestCustodyDeposit_UserTokenFirstDepositWritesUncappedConfig(t *testing.T) {
	context := newClassifyContext(classifyTokens())
	asset := definition.AssetIdFromZTS(userOwnedToken)
	send := &nom.AccountBlock{TokenStandard: userOwnedToken, Amount: big.NewInt(10)}

	if _, err := custodyDeposit(context, 1, send); err != nil {
		t.Fatalf("expected the deposit to succeed, got %v", err)
	}
	config, err := definition.GetAssetConfig(context.storage, 1, asset)
	common.FailIfErr(t, err)
	if config.MaxBatchWithdrawal.Cmp(common.BigP256m1) != 0 {
		t.Fatalf("expected uncapped record, got %v", config.MaxBatchWithdrawal)
	}
	counters, err := definition.GetConservationCounters(context.storage, 1, asset)
	common.FailIfErr(t, err)
	if counters.TotalDeposited.Cmp(big.NewInt(10)) != 0 {
		t.Fatalf("expected TotalDeposited 10, got %v", counters.TotalDeposited)
	}
	if _, err := definition.GetAssetConfig(context.storage, 2, asset); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record in domain 2, got %v", err)
	}
}

func TestCustodyDeposit_ExistingConfigIsNotReclassified(t *testing.T) {
	tokens := classifyTokens()
	context := newClassifyContext(tokens)
	asset := definition.AssetIdFromZTS(embeddedOwnedToken)
	common.FailIfErr(t, (&definition.AssetConfig{DomainId: 1, AssetId: asset, MaxBatchWithdrawal: big.NewInt(1000)}).Save(context.storage))

	if _, err := custodyDeposit(context, 1, &nom.AccountBlock{TokenStandard: embeddedOwnedToken, Amount: big.NewInt(3)}); err != nil {
		t.Fatalf("expected the deposit to succeed, got %v", err)
	}
	config, err := definition.GetAssetConfig(context.storage, 1, asset)
	common.FailIfErr(t, err)
	if config.MaxBatchWithdrawal.Cmp(big.NewInt(1000)) != 0 {
		t.Fatalf("expected the admin cap to stand, got %v", config.MaxBatchWithdrawal)
	}
	if tokens.reads != 0 {
		t.Fatalf("expected no owner read for a configured asset, got %d", tokens.reads)
	}
}

func TestCustodyDeposit_ClassifiesPerDomain(t *testing.T) {
	context := newClassifyContext(classifyTokens())
	asset := definition.AssetIdFromZTS(embeddedOwnedToken)
	common.FailIfErr(t, (&definition.AssetConfig{DomainId: 1, AssetId: asset, MaxBatchWithdrawal: common.BigP256m1}).Save(context.storage))

	if _, err := custodyDeposit(context, 1, &nom.AccountBlock{TokenStandard: embeddedOwnedToken, Amount: big.NewInt(1)}); err != nil {
		t.Fatalf("expected domain 1 to accept the deposit, got %v", err)
	}
	if _, err := custodyDeposit(context, 2, &nom.AccountBlock{TokenStandard: embeddedOwnedToken, Amount: big.NewInt(1)}); err != constants.ErrInvalidToken {
		t.Fatalf("expected ErrInvalidToken in domain 2, got %v", err)
	}
	if _, err := definition.GetAssetConfig(context.storage, 2, asset); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record in domain 2, got %v", err)
	}
}

func TestCustodyDeposit_UnconfiguredEmbeddedOwnedAssetWritesNothing(t *testing.T) {
	context := newClassifyContext(classifyTokens())
	for _, zts := range []types.ZenonTokenStandard{types.ZnnTokenStandard, types.QsrTokenStandard, embeddedOwnedToken} {
		if _, err := custodyDeposit(context, 1, &nom.AccountBlock{TokenStandard: zts, Amount: big.NewInt(1)}); err != constants.ErrInvalidToken {
			t.Fatalf("%v: expected ErrInvalidToken, got %v", zts, err)
		}
		if _, err := definition.GetAssetConfig(context.storage, 1, definition.AssetIdFromZTS(zts)); err != constants.ErrDataNonExistent {
			t.Fatalf("%v: expected no record, got %v", zts, err)
		}
	}
}

func TestCustodyDeposit_TokenWithoutRecordIsUserIssued(t *testing.T) {
	context := newClassifyContext(classifyTokens())
	zts := types.ZenonTokenStandard{9, 9, 9}
	if _, err := custodyDeposit(context, 1, &nom.AccountBlock{TokenStandard: zts, Amount: big.NewInt(1)}); err != nil {
		t.Fatalf("expected the deposit to be accepted as user-issued, got %v", err)
	}
	config, err := definition.GetAssetConfig(context.storage, 1, definition.AssetIdFromZTS(zts))
	common.FailIfErr(t, err)
	if config.MaxBatchWithdrawal.Cmp(common.BigP256m1) != 0 {
		t.Fatalf("expected uncapped record, got %v", config.MaxBatchWithdrawal)
	}
}

func TestCustodyDeposit_OwnerReadErrorFailsClosed(t *testing.T) {
	boom := fmt.Errorf("token read failed")
	context := newClassifyContext(&tokenStore{err: boom})
	if _, err := custodyDeposit(context, 1, &nom.AccountBlock{TokenStandard: userOwnedToken, Amount: big.NewInt(1)}); err != boom {
		t.Fatalf("expected the read error, got %v", err)
	}
	if _, err := definition.GetAssetConfig(context.storage, 1, definition.AssetIdFromZTS(userOwnedToken)); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record, got %v", err)
	}
}

func TestCustodyDeposit_FirstDepositAtBoundIsAcceptedAndPastItRejected(t *testing.T) {
	asset := definition.AssetIdFromZTS(userOwnedToken)

	context := newClassifyContext(classifyTokens())
	if _, err := custodyDeposit(context, 1, &nom.AccountBlock{TokenStandard: userOwnedToken, Amount: new(big.Int).Set(common.BigP256m1)}); err != nil {
		t.Fatalf("expected a deposit of 2^256-1 to succeed, got %v", err)
	}
	counters, err := definition.GetConservationCounters(context.storage, 1, asset)
	common.FailIfErr(t, err)
	if counters.TotalDeposited.Cmp(common.BigP256m1) != 0 {
		t.Fatalf("expected TotalDeposited at the bound, got %v", counters.TotalDeposited)
	}

	context = newClassifyContext(classifyTokens())
	over := new(big.Int).Add(common.BigP256m1, big.NewInt(1))
	if _, err := custodyDeposit(context, 1, &nom.AccountBlock{TokenStandard: userOwnedToken, Amount: over}); err != constants.ErrInvalidTokenOrAmount {
		t.Fatalf("expected ErrInvalidTokenOrAmount, got %v", err)
	}
	counters, err = definition.GetConservationCounters(context.storage, 1, asset)
	common.FailIfErr(t, err)
	if counters.TotalDeposited.Sign() != 0 {
		t.Fatalf("expected counters unchanged, got %v", counters.TotalDeposited)
	}
}

func TestDecodeOutboxMessage_Burn(t *testing.T) {
	m := burnMsg(testHash(0x55), 0x0102030405060708, 0x0A0B0C0D, 0)
	m.asset = qsrAssetId()
	m.amount = new(big.Int).Lsh(big.NewInt(3), 130)
	raw := m.encode()
	if len(raw) != 113 {
		t.Fatalf("encoded length %d", len(raw))
	}
	b, err := decodeOutboxMessage(raw)
	common.FailIfErr(t, err)
	if b.Kind != 2 || b.SourceContract != m.source || b.InputIndex != m.input || b.OutboxIndex != m.outbox ||
		b.Recipient != (types.Address{}) || b.AssetId != m.asset || b.Amount.Cmp(m.amount) != 0 {
		t.Fatalf("decoded fields mismatch: %+v", b)
	}

	good := burnMsg(testHash(0x55), 1, 2, 5)
	nonCanonical := znnAssetId()
	nonCanonical[0] = 1
	nonCanonicalMsg := good
	nonCanonicalMsg.asset = nonCanonical
	zeroAmount := good
	zeroAmount.amount = big.NewInt(0)
	payload := good
	payload.payloadLen = 1
	kind3 := good.encode()
	kind3[44] = 3
	for _, c := range []struct {
		name string
		raw  []byte
	}{
		{"112 bytes", good.encode()[:112]},
		{"114 bytes", append(good.encode(), 0)},
		{"44 bytes", good.encode()[:44]},
		{"payload length 1", payload.encode()},
		{"non-canonical asset", nonCanonicalMsg.encode()},
		{"zero amount", zeroAmount.encode()},
		{"kind 3", kind3},
	} {
		if _, err := decodeOutboxMessage(c.raw); err != constants.ErrForbiddenParam {
			t.Fatalf("%s: got %v want ErrForbiddenParam", c.name, err)
		}
	}
}

func TestRelayOutboxMessage_BurnAccepted(t *testing.T) {
	f := newRelayFixture(t, 1000, 500, burnMsg(testHash(0x77), 3, 0, 40))
	blocks, err := f.relay(t, relayFinalizeAt, 0)
	common.FailIfErr(t, err)
	if len(blocks) != 1 {
		t.Fatalf("expected one block, got %d", len(blocks))
	}
	want := burnBlock(types.ZnnTokenStandard, big.NewInt(40))
	got := blocks[0]
	if got.Address != want.Address || got.ToAddress != want.ToAddress || got.BlockType != want.BlockType ||
		got.TokenStandard != want.TokenStandard || got.Amount.Cmp(want.Amount) != 0 || !bytes.Equal(got.Data, want.Data) {
		t.Fatalf("burn block mismatch: %+v", got)
	}
	if deposited, reserve, released := countersOf(t, f.storage, relayDomain, znnAssetId()); deposited != 500 || reserve != 0 || released != 40 {
		t.Fatalf("counters: %d/%d/%d", deposited, reserve, released)
	}
	if contract, refund := f.totals(t); contract != 40 || refund != 0 {
		t.Fatalf("totals: %d/%d", contract, refund)
	}
	processed, err := definition.IsOutboxProcessed(f.storage, outboxId(relayDomain, relayBatch, 3, 0))
	common.FailIfErr(t, err)
	if !processed {
		t.Fatal("outboxId not recorded")
	}
	meta, err := definition.GetReleaseQueueMeta(f.storage, relayDomain)
	common.FailIfErr(t, err)
	if meta.Head != meta.Tail {
		t.Fatal("a burn joined the release queue")
	}

	before := f.relayState(t)
	blocks, err = f.relay(t, relayFinalizeAt, 0)
	expectErr(t, "second relay", err, constants.ErrSettlementOutboxProcessed)
	if blocks != nil || f.relayState(t) != before {
		t.Fatal("second relay changed state or returned blocks")
	}
}

func TestRelayOutboxMessage_BurnSharesContractCap(t *testing.T) {
	f := newRelayFixture(t, 100, 500,
		contractMsg(0, 0, relayRecipientA, 60), burnMsg(types.ZeroHash, 1, 0, 40), burnMsg(testHash(0x77), 2, 0, 1))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 1))
	if contract, refund := f.totals(t); contract != 100 || refund != 0 {
		t.Fatalf("totals: %d/%d", contract, refund)
	}
	f.expectRejected(t, "over the cap", relayFinalizeAt, 2, constants.ErrSettlementWithdrawalCapExceeded)
}

func TestRelayOutboxMessage_BurnRejections(t *testing.T) {
	f := newRelayFixture(t, 1000, 500, burnMsg(testHash(0x77), 0, 0, 40))
	f.expectRejected(t, "before finality", relayFinalizeAt-1, 0, constants.ErrForbiddenParam)

	common.FailIfErr(t, (&definition.PauseState{RelayPaused: true}).SaveDomain(f.storage, relayDomain))
	f.expectRejected(t, "domain relay pause", relayFinalizeAt, 0, constants.ErrSettlementRelayPaused)
	common.FailIfErr(t, (&definition.PauseState{RelayPaused: true}).SaveGlobal(f.storage))
	common.FailIfErr(t, (&definition.PauseState{}).SaveDomain(f.storage, relayDomain))
	f.expectRejected(t, "global relay pause", relayFinalizeAt, 0, constants.ErrSettlementRelayPaused)
	common.FailIfErr(t, (&definition.PauseState{SubmitPaused: true}).SaveGlobal(f.storage))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 0))

	short := newRelayFixture(t, 1000, 30, burnMsg(testHash(0x77), 0, 0, 40))
	short.expectRejected(t, "conservation", relayFinalizeAt, 0, constants.ErrSettlementConservationViolated)

	zero := newRelayFixture(t, 1000, 500, burnMsg(testHash(0x77), 0, 0, 0))
	zero.expectRejected(t, "zero amount", relayFinalizeAt, 0, constants.ErrForbiddenParam)

	qsr := burnMsg(testHash(0x77), 0, 0, 5)
	qsr.asset = qsrAssetId()
	noConfig := newRelayFixture(t, 1000, 500, qsr)
	seedCounters(t, noConfig.storage, relayDomain, qsrAssetId(), 500, 0, 0)
	noConfig.expectRejected(t, "no asset config", relayFinalizeAt, 0, constants.ErrForbiddenParam)
}

func TestSettlementTimeChallenge_Lifecycle(t *testing.T) {
	savedWindow := constants.ChallengeValidityWindow
	constants.ChallengeValidityWindow = 5
	t.Cleanup(func() { constants.ChallengeValidityWindow = savedWindow })
	storage := feeTestStorage()
	hash := types.NewHash([]byte("params"))
	other := types.NewHash([]byte("other"))
	const scope = "SetDomainConfig/1"
	const delay = 10

	call := func(height uint64, params types.Hash) (bool, error) {
		return settlementTimeChallenge(storage, height, scope, params, delay)
	}
	stored := func() *definition.SettlementChallenge {
		c, err := definition.GetSettlementChallenge(storage, scope)
		common.FailIfErr(t, err)
		return c
	}

	if done, err := call(100, hash); done || err != nil {
		t.Fatalf("a first call starts the challenge, got %v %v", done, err)
	}
	if c := stored(); c.StartHeight != 100 || c.Delay != delay || c.ParamsHash != hash {
		t.Fatalf("unexpected record %+v", c)
	}
	if pending, err := challengePending(storage, scope, 100+delay+5); err != nil || !pending {
		t.Fatalf("expected the record pending at the last completing height, got %v %v", pending, err)
	}
	if pending, err := challengePending(storage, scope, 100+delay+6); err != nil || pending {
		t.Fatalf("expected the record lapsed one height later, got %v %v", pending, err)
	}
	if _, err := call(100+delay-1, hash); err != constants.ErrTimeChallengeNotDue {
		t.Fatalf("expected ErrTimeChallengeNotDue, got %v", err)
	}
	if c := stored(); c.StartHeight != 100 {
		t.Fatalf("a rejected call must not change the record, got %+v", c)
	}

	// other params restart the challenge
	if done, err := call(105, other); done || err != nil || stored().StartHeight != 105 {
		t.Fatalf("other params restart, got %v %v %+v", done, err, stored())
	}
	// the last completing height completes and deletes the record
	if done, err := call(105+delay+5, other); !done || err != nil {
		t.Fatalf("expected completion, got %v %v", done, err)
	}
	if _, err := definition.GetSettlementChallenge(storage, scope); err != constants.ErrDataNonExistent {
		t.Fatalf("expected the record deleted, got %v", err)
	}
	if pending, err := challengePending(storage, scope, 200); err != nil || pending {
		t.Fatalf("expected no pending record, got %v %v", pending, err)
	}

	// a lapsed record restarts
	call(200, hash)
	if done, err := call(200+delay+6, hash); done || err != nil || stored().StartHeight != 200+delay+6 {
		t.Fatalf("expected a restart, got %v %v %+v", done, err, stored())
	}
}

func TestSettlementCollectReward_ReceiveHonoursOnlyAGlobalRelayPause(t *testing.T) {
	storage := feeTestStorage()
	caller := feeTestAddress(0xA1)
	deposit, err := definition.GetRewardDeposit(storage, &caller)
	common.FailIfErr(t, err)
	deposit.Znn = big.NewInt(70)
	common.FailIfErr(t, deposit.Save(storage))
	counters, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	counters.TotalFeesCollected = big.NewInt(100)
	counters.TotalFeesBurned = big.NewInt(30)
	counters.TotalFeesCredited = big.NewInt(70)
	common.FailIfErr(t, counters.Save(storage))

	method := &SettlementCollectRewardMethod{MethodName: definition.SettlementCollectRewardMethodName}
	context := &chunkedInputContext{storage: storage, height: 10}
	send := func() *nom.AccountBlock {
		return &nom.AccountBlock{
			Address:       caller,
			ToAddress:     types.SettlementContract,
			TokenStandard: types.ZnnTokenStandard,
			Amount:        big.NewInt(0),
			Data:          definition.ABISettlement.PackMethodPanic(definition.SettlementCollectRewardMethodName),
		}
	}

	// a global relay pause in force rejects the call and keeps the
	// deposit
	common.FailIfErr(t, (&definition.PauseState{RelayPaused: true}).SaveGlobal(storage))
	_, err = method.ReceiveBlock(context, send())
	common.ExpectError(t, err, constants.ErrSettlementRelayPaused)
	expectBig(t, "deposit while globally paused", depositOf(t, storage, caller), 70)

	// a lapsed global pause no longer blocks, nor does a domain pause
	common.FailIfErr(t, (&definition.PauseState{RelayPaused: true, RelayHeight: 5}).SaveDomain(storage, 6))
	context.height = constants.MaxPauseDuration
	blocks, err := method.ReceiveBlock(context, send())
	common.FailIfErr(t, err)
	if len(blocks) != 1 || blocks[0].Amount.Cmp(big.NewInt(70)) != 0 || blocks[0].ToAddress != caller {
		t.Fatalf("expected one send of 70 to the caller, got %+v", blocks)
	}
	expectBig(t, "deposit after the payout", depositOf(t, storage, caller), 0)
	after, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	expectBig(t, "rewards collected", after.TotalRewardsCollected, 70)
}

func TestRelayOutboxMessage_LeafBounds(t *testing.T) {
	msgs := []wmsg{
		contractMsg(1, 0, relayRecipientA, 1),
		contractMsg(2, 0, relayRecipientA, 1),
		contractMsg(4, 0, relayRecipientA, 1),
		contractMsg(5, 0, relayRecipientA, 1),
		contractMsg(2, relayPeak, relayRecipientA, 1),
		contractMsg(2, relayPeak+1, relayRecipientA, 1),
	}
	f := newRelayFixture(t, 1000, 500, msgs...)
	f.setInputRange(t, 2, 4)

	f.expectRejected(t, "input below the batch range", relayFinalizeAt, 0, constants.ErrForbiddenParam)
	f.expectRejected(t, "input above the batch range", relayFinalizeAt, 3, constants.ErrForbiddenParam)
	f.expectRejected(t, "outbox index above the peak", relayFinalizeAt, 5, constants.ErrForbiddenParam)
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 1))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 2))
	common.FailIfErr(t, f.relayErr(t, relayFinalizeAt, 4))
}

func TestRelayOutboxMessage_NoPeakIsDataNonExistent(t *testing.T) {
	f := newRelayFixture(t, 1000, 500, contractMsg(0, 0, relayRecipientA, 1))
	common.FailIfErr(t, (&definition.BatchEntry{
		BatchEntryKey: definition.BatchEntryKey{DomainId: 3, BatchId: relayBatch},
		OutboxRoot:    f.tree.root(), FinalizeAtHeight: 1,
	}).Save(f.storage))
	_, err := relayOutboxMessage(f.storage, relayFinalizeAt, 3, relayBatch, f.elements[0], f.tree.proof(0))
	expectErr(t, "domain without a peak", err, constants.ErrDataNonExistent)
}

func TestRelayOutboxMessage_ZeroOutboxRootRelaysNothing(t *testing.T) {
	f := newRelayFixture(t, 1000, 500, contractMsg(0, 0, relayRecipientA, 1))
	common.FailIfErr(t, (&definition.BatchEntry{
		BatchEntryKey: definition.BatchEntryKey{DomainId: relayDomain, BatchId: 1},
		OutboxRoot:    types.Hash{}, FinalizeAtHeight: 1,
	}).Save(f.storage))
	before := f.relayState(t)
	_, err := relayOutboxMessage(f.storage, relayFinalizeAt, relayDomain, 1, f.elements[0], proofOf(0))
	expectErr(t, "zero root, zero-step proof", err, constants.ErrForbiddenParam)
	processed, err := definition.IsOutboxProcessed(f.storage, outboxId(relayDomain, 1, 0, 0))
	common.FailIfErr(t, err)
	if processed || f.relayState(t) != before {
		t.Fatal("a relay against a zero outbox root wrote state")
	}
}

func TestSaveCustodyCounters_RejectsAWideCounter(t *testing.T) {
	storage := feeTestStorage()
	asset := znnAssetId()
	seedCounters(t, storage, 1, asset, 100, 40, 0)

	wide := new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(5))
	err := saveCustodyCounters(storage, &definition.ConservationCounters{
		DomainId: 1, AssetId: asset,
		TotalDeposited: wide, PendingWithdrawalReserve: new(big.Int), TotalReleased: big.NewInt(7),
	})
	expectErr(t, "TotalDeposited at 2^256 + 5", err, constants.ErrSettlementValueOutOfRange)
	deposited, reserve, released := countersOf(t, storage, 1, asset)
	if deposited != 100 || reserve != 40 || released != 0 {
		t.Fatalf("stored counters changed: %d/%d/%d", deposited, reserve, released)
	}
}

func TestValidateRuntimeConfig_ChunkedPayloadCeiling(t *testing.T) {
	config := definition.RuntimeConfig{
		MaxCallPayload:        constants.MaxCallPayload,
		MaxInputGas:           constants.MaxInputGas,
		MaxReturnData:         4096,
		MaxExecutionResult:    constants.MaxExecutionResult,
		MaxStateValueSize:     16384,
		MaxEventsPerExecution: 64,
		MaxEventDataSize:      1024,
		MaxTopicsPerEvent:     4,
		MaxOutboxPerExecution: 32,
		MaxChunkedPayload:     constants.MaxRuntimeValueCeiling,
		StorageFees:           definition.StorageFeesSettlementQuota,
	}
	if err := validateRuntimeConfig(config.Encode()); err != nil {
		t.Fatalf("max_chunked_payload at the ceiling: %v", err)
	}
	config.MaxChunkedPayload = constants.MaxRuntimeValueCeiling + 1
	expectErr(t, "max_chunked_payload above the ceiling", validateRuntimeConfig(config.Encode()), constants.ErrForbiddenParam)
}
