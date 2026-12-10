package tests

import (
	"math/big"
	"testing"

	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
)

func TestSettlement_SubmitBatch_RejectsEachVersionFieldAndStoresFeeTotal(t *testing.T) {
	z := newSettlementZenon(t)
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
	configureAsset(t, z, 1, assetIdFor(types.ZnnTokenStandard))
	registerExecutorFully(t, z, g.Pillar1.Address, g.User1.Address)
	settlementCall(t, z, depositStep(g.User1.Address, types.ZnnTokenStandard, 5, 1, types.Hash{0x07}, 5000), nil)

	post := hashFromByteForTest(0x51)
	good := batchCommitment(1, 0, 0, 0, types.ZeroHash, post, g.User1.Address, znnDepositSummary(5))
	for _, c := range []struct {
		name   string
		offset int
		value  byte
	}{
		{"protocol_version 0", 1, 0}, {"protocol_version 1", 1, 1}, {"protocol_version 3", 1, 3},
		{"outbox_version 0", 3, 0}, {"outbox_version 2", 3, 2},
		{"damode_version 0", 5, 0}, {"damode_version 2", 5, 2},
	} {
		b := append([]byte{}, good...)
		b[c.offset] = c.value
		settlementRejectedAtSend(z, submitBatchStep(g.User1.Address, b))
		cursor, err := definition.GetInputSequenceCursor(settlementStorage(t, z), 1)
		if err != nil || cursor.NextBatchId != 0 {
			t.Fatalf("%s: expected NextBatchId 0, got %+v (%v)", c.name, cursor, err)
		}
	}

	// feeTotal is the 32 bytes before the 4-byte proofData length.
	withFee := append([]byte{}, good...)
	fee := big.NewInt(123456)
	fee.FillBytes(withFee[len(withFee)-36 : len(withFee)-4])
	settlementCall(t, z, submitBatchStep(g.User1.Address, withFee), nil)

	entry, err := definition.GetBatchEntry(settlementStorage(t, z), 1, 0)
	common.FailIfErr(t, err)
	if entry.ProtocolVersion != 2 || entry.FeeTotal.Cmp(fee) != 0 || entry.PostStateRoot != post || len(entry.ProofData) != 0 {
		t.Fatalf("unexpected stored entry %+v", entry)
	}
	counters, err := definition.GetFeeCounters(settlementStorage(t, z))
	common.FailIfErr(t, err)
	if counters.TotalFeesAccrued.Cmp(counters.TotalFeesCollected) > 0 {
		t.Fatalf("accrued %v exceeds collected %v", counters.TotalFeesAccrued, counters.TotalFeesCollected)
	}
}
