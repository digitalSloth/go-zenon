package tests

import (
	"math/big"
	"testing"

	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
	"github.com/zenon-network/go-zenon/zenon/mock"

	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/rpc/api/embedded"
)

// A relayed L1_BURN of a token that is not burnable and not owned by
// Settlement is recorded and counted as released whatever the Token
// contract does. The refused amount returns to Settlement as a deposit
// no method releases.

// newRefusedBurnZenon runs the newOutboxZenon setup over a token that
// User1 issues as not burnable. The batch holds a refund of 100 to
// User2, a burn of 10 and a refund of 30 to User3.
func newRefusedBurnZenon(t *testing.T) (*withdrawalSetup, types.ZenonTokenStandard) {
	z := newSettlementZenon(t)
	z.SaveLogs(common.EmbeddedLogger)

	// The call is confirmed by the momentums inserted below, and its
	// result is checked when this function returns.
	defer z.CallContract(&nom.AccountBlock{
		Address:       g.User1.Address,
		ToAddress:     types.TokenContract,
		TokenStandard: types.ZnnTokenStandard,
		Amount:        constants.TokenIssueAmount,
		Data: definition.ABIToken.PackMethodPanic(definition.IssueMethodName,
			"unburnable",     // TokenName
			"UNBURN",         // TokenSymbol
			"",               // TokenDomain
			big.NewInt(1000), // TotalSupply
			big.NewInt(1000), // MaxSupply
			uint8(1),         // Decimals
			false,            // IsMintable
			false,            // IsBurnable
			false,            // IsUtility
		),
	}).Error(t, nil)
	insertMomentums(z, 2)

	tokenList, err := embedded.NewTokenApi(z).GetByOwner(g.User1.Address, 0, 10)
	common.FailIfErr(t, err)
	if len(tokenList.List) != 1 {
		t.Fatalf("expected one token owned by User1, got %d", len(tokenList.List))
	}
	zts := tokenList.List[0].ZenonTokenStandard
	autoreceive(t, z, g.User1.Address)
	insertMomentums(z, 2)
	z.ExpectBalance(g.User1.Address, zts, 1000)

	for _, transfer := range []struct {
		to     types.Address
		amount int64
	}{{g.User2.Address, 100}, {g.User3.Address, 50}} {
		z.InsertSendBlock(&nom.AccountBlock{
			Address:       g.User1.Address,
			ToAddress:     transfer.to,
			TokenStandard: zts,
			Amount:        big.NewInt(transfer.amount),
		}, nil, mock.SkipVmChanges)
	}
	z.InsertNewMomentum()
	autoreceive(t, z, g.User2.Address)
	autoreceive(t, z, g.User3.Address)
	insertMomentums(z, 2)
	z.ExpectBalance(g.User2.Address, zts, 100)
	z.ExpectBalance(g.User3.Address, zts, 50)

	constants.MinSoftDelay = 10
	constants.MinAdministratorDelay = 10
	savedMin := constants.WithdrawalDelayMin
	constants.WithdrawalDelayMin = 10
	constants.MinRuntimeUpgradeDelay = 10
	t.Cleanup(func() { constants.WithdrawalDelayMin = savedMin })

	registerDomains(t, z, 1)
	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), nil)
	advanceMomentums(t, z, constants.MinSoftDelay)
	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), nil)
	registerExecutorFully(t, z, g.Pillar1.Address, g.User1.Address)

	// SetAssetConfig refuses a token Settlement does not own, and the
	// first deposit writes the asset's uncapped config.
	asset := assetIdFor(zts)
	target := types.Hash{0x07}
	settlementCall(t, z, depositStep(g.User2.Address, zts, 100, 1, target, 5000), nil)
	settlementCall(t, z, depositStep(g.User3.Address, zts, 50, 1, target, 5000), nil)

	leaves := [][]byte{
		outboxMessageOf(asset, types.ZeroHash, 0, 0, g.User2.Address, 100),
		outboxBurnOf(asset, hashFromByteForTest(0x77), 1, 0, 10),
		outboxMessageOf(asset, types.ZeroHash, 1, 1, g.User3.Address, 30),
	}
	root, proofs := outboxTree(leaves)
	commitment := batchCommitment(1, 0, 0, 1, types.ZeroHash, hashFromByteForTest(0x51), g.User1.Address, withdrawalFlowSummaryOf(asset, 150, 140))
	copy(commitment[130:162], root.Bytes())
	settlementCall(t, z, submitBatchStep(g.User1.Address, commitment), nil)
	return &withdrawalSetup{z: z, leaves: leaves, proofs: proofs}, zts
}

func TestSettlement_RelayMessage_RefusedBurn(t *testing.T) {
	w, zts := newRefusedBurnZenon(t)
	z := w.z
	asset := assetIdFor(zts)
	counters := func() *definition.ConservationCounters {
		c, err := definition.GetConservationCounters(settlementStorage(t, z), 1, asset)
		common.FailIfErr(t, err)
		return c
	}
	expectCounters := func(deposited, released, reserve int64) {
		t.Helper()
		c := counters()
		if c.TotalDeposited.Int64() != deposited || c.TotalReleased.Int64() != released || c.PendingWithdrawalReserve.Int64() != reserve {
			t.Fatalf("counters: deposited %v released %v reserve %v, want %d %d %d",
				c.TotalDeposited, c.TotalReleased, c.PendingWithdrawalReserve, deposited, released, reserve)
		}
	}

	w.finalize(t)
	w.relay(t, 1, nil)
	advanceMomentums(t, z, 6)

	processed, err := definition.IsOutboxProcessed(settlementStorage(t, z), executorOutboxId(1, 0, 1, 0))
	common.FailIfErr(t, err)
	if !processed {
		t.Fatal("the burn's outbox id is not recorded as processed")
	}
	expectCounters(150, 10, 0)
	if w.queued(t) != 0 {
		t.Fatal("a burn joined the release queue")
	}
	expectTotalSupply(t, z, zts, 1000)
	z.ExpectBalance(types.TokenContract, zts, 0)
	burn := lastSend(t, z, types.SettlementContract, types.TokenContract)
	if burn == nil || burn.TokenStandard != zts || burn.Amount.Int64() != 10 {
		t.Fatalf("expected a Burn of 10 of %v from Settlement to the Token contract, got %v", zts, burn)
	}
	w.relay(t, 1, constants.ErrSettlementOutboxProcessed)

	expectReceived(t, z, types.TokenContract, burn, true)
	refund := lastSend(t, z, types.TokenContract, types.SettlementContract)
	if refund == nil || refund.TokenStandard != zts || refund.Amount.Int64() != 10 || len(refund.Data) != 0 {
		t.Fatalf("expected an empty-data refund of 10 of %v to Settlement, got %v", zts, refund)
	}
	expectReceived(t, z, types.SettlementContract, refund, true)
	surplus := int64(10)
	expectCounters(150, 10, 0)

	w.relay(t, 0, nil)
	w.relay(t, 2, nil)
	settlementCall(t, z, releaseWithdrawalsStep(g.User1.Address, 1), nil)
	settlementCall(t, z, releaseWithdrawalsStep(g.User1.Address, 1), constants.ErrNothingToWithdraw)
	for i := range w.leaves {
		w.relay(t, i, constants.ErrSettlementOutboxProcessed)
	}

	expectCounters(150, 140, 0)
	c := counters()
	if new(big.Int).Add(c.TotalReleased, c.PendingWithdrawalReserve).Cmp(c.TotalDeposited) > 0 {
		t.Fatalf("released plus reserve exceeds deposited: %+v", c)
	}
	want := c.TotalDeposited.Int64() - c.TotalReleased.Int64() - c.PendingWithdrawalReserve.Int64() + surplus
	if got := balanceOf(t, z, types.SettlementContract, zts); got != want {
		t.Fatalf("Settlement balance of %v = %d, want %d", zts, got, want)
	}
}
