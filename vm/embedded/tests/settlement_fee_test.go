package tests

import (
	"math/big"
	"testing"

	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/rpc/api/embedded"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
	"github.com/zenon-network/go-zenon/zenon/mock"
)

// TestSettlement_FeeEpoch_SettlesAndPaysTheReward runs one fee through
// its whole life: BuyStorage collects it, an accepted batch accrues it
// to the executor's pillar, Update settles the epoch (burning the burn
// share and crediting the pillar's reward address) and CollectReward
// pays the credit once.
func TestSettlement_FeeEpoch_SettlesAndPaysTheReward(t *testing.T) {
	// The run is long enough for the pillars to crank the other embedded
	// contracts, whose update logs newSettlementZenon would reject.
	z := mock.NewMockZenon(t)
	t.Cleanup(z.StopPanic)
	activateOffchainExecution(t, z)
	saveBridgeConstants(t)
	saveSettlementConstants(t)
	savedAdmin := types.NetworkAdmin
	types.NetworkAdmin = g.User5.Address
	t.Cleanup(func() { types.NetworkAdmin = savedAdmin })
	savedEpoch := constants.FeeEpochMomentums
	savedWithdrawalMin := constants.WithdrawalDelayMin
	t.Cleanup(func() {
		constants.FeeEpochMomentums = savedEpoch
		constants.WithdrawalDelayMin = savedWithdrawalMin
	})
	constants.FeeEpochMomentums = 100
	constants.MinSoftDelay = 10
	constants.MinAdministratorDelay = 10
	constants.WithdrawalDelayMin = 10
	constants.MinRuntimeUpgradeDelay = 10
	a := embedded.NewSettlementApi(z)
	znn := types.ZnnTokenStandard
	fee := int64(100)
	burn, credit := fee*constants.FeeBurnShare/100, fee-fee*constants.FeeBurnShare/100

	// 1. Periphery config with a state price of 1, a domain and an executor.
	setPayloadPrice(t, z, 3)
	registerDomains(t, z, 1)
	registerExecutorFully(t, z, g.Pillar1.Address, g.User1.Address)

	// 2. BuyStorage collects the fee.
	settlementCall(t, z, buyStorageStep(g.User2.Address, 1, types.Hash{0x77}, uint64(fee), znn, fee), nil)
	info, err := a.GetFeeInfo()
	common.FailIfErr(t, err)
	if info.TotalFeesCollected != "100" {
		t.Fatalf("expected totalFeesCollected 100, got %s", info.TotalFeesCollected)
	}

	// 3. Batch 0 over that input claims the fee; acceptance deletes the
	// input's ordinal record.
	commitment := batchCommitmentWithFee(1, 0, 0, 0, types.ZeroHash, hashFromByteForTest(0x51), g.User1.Address, []byte{0, 0, 0, 0}, big.NewInt(fee))
	settlementCall(t, z, submitBatchStep(g.User1.Address, commitment), nil)
	if _, err := definition.GetDomainInputOrdinal(settlementStorage(t, z), 1, 0); err != constants.ErrDataNonExistent {
		t.Fatalf("expected the input's ordinal record deleted at acceptance, got %v", err)
	}
	entry, err := definition.GetBatchEntry(settlementStorage(t, z), 1, 0)
	common.FailIfErr(t, err)

	// 4. Past the epoch end and the batch's finality, the pillars'
	// automatic crank settles the epoch. The update rate limit is the
	// later of the two.
	target := max(constants.FeeEpochMomentums, entry.FinalizeAtHeight, constants.UpdateMinNumMomentums) + 1
	settlementBefore := balanceOf(t, z, types.SettlementContract, znn)
	z.InsertMomentumsTo(target + 5)
	if last, err := definition.GetLastUpdate(settlementStorage(t, z)); err != nil || last.Height == 0 {
		t.Fatalf("expected the automatic crank to have updated Settlement, got height %d, err %v", last.Height, err)
	}

	// 5. The burn share leaves, the rest becomes the pillar's reward.
	counters, err := definition.GetFeeCounters(settlementStorage(t, z))
	common.FailIfErr(t, err)
	for _, c := range []struct {
		name string
		got  *big.Int
		want int64
	}{
		{"TotalFeesBurned", counters.TotalFeesBurned, burn},
		{"TotalFeesCredited", counters.TotalFeesCredited, credit},
		{"TotalFeesAccrued", counters.TotalFeesAccrued, fee},
		{"TotalFeesCollected", counters.TotalFeesCollected, fee},
		{"TotalRewardsCollected", counters.TotalRewardsCollected, 0},
	} {
		if c.got.Cmp(big.NewInt(c.want)) != 0 {
			t.Fatalf("%s: expected %d, got %v", c.name, c.want, c.got)
		}
	}
	if _, err := definition.GetFeeEpochQueueHead(settlementStorage(t, z)); err != constants.ErrDataNonExistent {
		t.Fatalf("expected the epoch queue empty, got %v", err)
	}
	reward := g.Pillar1.Address
	deposit, err := definition.GetRewardDeposit(settlementStorage(t, z), &reward)
	common.FailIfErr(t, err)
	if deposit.Znn.Cmp(big.NewInt(credit)) != 0 {
		t.Fatalf("expected a reward deposit of %d, got %v", credit, deposit.Znn)
	}
	if got := balanceOf(t, z, types.SettlementContract, znn); got != settlementBefore-burn {
		t.Fatalf("expected the Settlement balance to fall by the burn %d from %d, got %d", burn, settlementBefore, got)
	}

	// 6. CollectReward pays the credit once.
	before := balanceOf(t, z, reward, znn)
	settlementCall(t, z, settlementStep(reward, definition.SettlementCollectRewardMethodName), nil)
	autoreceive(t, z, reward)
	z.InsertNewMomentum()
	if got := balanceOf(t, z, reward, znn); got != before+credit {
		t.Fatalf("expected the reward address to gain %d from %d, got %d", credit, before, got)
	}
	counters, err = definition.GetFeeCounters(settlementStorage(t, z))
	common.FailIfErr(t, err)
	if counters.TotalRewardsCollected.Cmp(big.NewInt(credit)) != 0 {
		t.Fatalf("expected TotalRewardsCollected %d, got %v", credit, counters.TotalRewardsCollected)
	}
	settlementCall(t, z, settlementStep(reward, definition.SettlementCollectRewardMethodName), constants.ErrNothingToWithdraw)
}
