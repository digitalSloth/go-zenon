package implementation

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
)

func TestAcceptBatch_InputsCarryingFeesAccrueNoBatchFee(t *testing.T) {
	storage := batchStorage(t)
	admitN(t, storage, batchDomain, 3, 50)
	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 0, last: 2, post: rootOf(0x50)}))

	epoch := feeEpochOf(submitHeight0)
	pending, err := definition.GetPendingFeesForEpoch(storage, epoch)
	common.FailIfErr(t, err)
	if len(pending) != 0 {
		t.Fatalf("expected no pending fee, got %d records", len(pending))
	}
	if _, err := definition.GetFeeEpoch(storage, epoch); err != nil {
		t.Fatalf("expected the batch's fee epoch queued: %v", err)
	}
}

func TestAcceptBatch_CreditRejectionKeepsEarlierAssetUncredited(t *testing.T) {
	storage := batchStorage(t)
	znn, qsr := znnAssetId(), qsrAssetId()
	lowAsset, highAsset := ascendingAssets(znn, qsr)
	common.FailIfErr(t, admitInput(storage, testMomentum(7), batchDomain, testSend(1), nil, znn, big.NewInt(5), nil))
	common.FailIfErr(t, admitInput(storage, testMomentum(7), batchDomain, testSend(2), nil, qsr, big.NewInt(2), nil))

	err := submitBatch(t, storage, submitHeight0, batchSpec{
		domain: batchDomain, first: 0, last: 1,
		summary: flowSummary(flowEntry(lowAsset, creditFor(lowAsset, znn, 5, 2), 0), flowEntry(highAsset, creditFor(highAsset, znn, 6, 3), 0)),
	})
	expectErr(t, "second asset over", err, constants.ErrSettlementInvalidAssetFlow)
	if got := creditedOf(t, storage, batchDomain, lowAsset); got != 0 {
		t.Fatalf("first asset credited %d want 0", got)
	}
	if !hasInput(t, storage, batchDomain, 0) || !hasInput(t, storage, batchDomain, 1) {
		t.Fatal("a rejected batch deleted records")
	}
}

func TestAcceptBatch_CreditsEveryAssetAtItsOwnBoundary(t *testing.T) {
	storage := batchStorage(t)
	znn, qsr := znnAssetId(), qsrAssetId()
	lowAsset, highAsset := ascendingAssets(znn, qsr)
	common.FailIfErr(t, admitInput(storage, testMomentum(7), batchDomain, testSend(1), nil, znn, big.NewInt(5), nil))
	common.FailIfErr(t, admitInput(storage, testMomentum(7), batchDomain, testSend(2), nil, qsr, big.NewInt(2), nil))

	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{
		domain: batchDomain, first: 0, last: 1, post: rootOf(0x50),
		summary: flowSummary(flowEntry(lowAsset, creditFor(lowAsset, znn, 5, 2), 0), flowEntry(highAsset, creditFor(highAsset, znn, 5, 2), 0)),
	}))
	if got := creditedOf(t, storage, batchDomain, znn); got != 5 {
		t.Fatalf("ZNN credited %d want 5", got)
	}
	if got := creditedOf(t, storage, batchDomain, qsr); got != 2 {
		t.Fatalf("QSR credited %d want 2", got)
	}
}

func TestAcceptBatch_OtherDomainDepositsDoNotFundCredit(t *testing.T) {
	storage := batchStorage(t)
	znn := znnAssetId()
	common.FailIfErr(t, admitInput(storage, testMomentum(7), otherDomain, testSend(1), nil, znn, big.NewInt(100), nil))
	admitN(t, storage, batchDomain, 1, 0)

	err := submitBatch(t, storage, submitHeight0, batchSpec{domain: batchDomain, first: 1, last: 1, summary: flowSummary(flowEntry(znn, 1, 0))})
	expectErr(t, "credit funded by another domain", err, constants.ErrSettlementInvalidAssetFlow)
}

func TestAcceptBatch_DebitDoesNotCountAgainstDepositBound(t *testing.T) {
	storage := batchStorage(t)
	znn := znnAssetId()
	admitN(t, storage, batchDomain, 1, 0)

	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{
		domain: batchDomain, first: 0, last: 0, post: rootOf(0x50),
		summary: flowSummary(flowEntry(znn, 0, 1000)),
	}))
	if got := creditedOf(t, storage, batchDomain, znn); got != 0 {
		t.Fatalf("credited %d want 0", got)
	}
}

func TestAdmitInput_NilAndZeroFeeFoldToSameChainValue(t *testing.T) {
	a, b := feeTestStorage(), feeTestStorage()
	saveTestDomains(t, a, 1)
	saveTestDomains(t, b, 1)
	common.FailIfErr(t, admitInput(a, testMomentum(7), 1, testSend(1), []byte{0xA1}, types.ZeroHash, nil, nil))
	common.FailIfErr(t, admitInput(b, testMomentum(7), 1, testSend(1), []byte{0xA1}, types.ZeroHash, nil, new(big.Int)))

	headA, err := definition.GetInputChainHead(a, 1)
	common.FailIfErr(t, err)
	headB, err := definition.GetInputChainHead(b, 1)
	common.FailIfErr(t, err)
	if headA.Value != headB.Value || headA.Value == types.ZeroHash {
		t.Fatalf("heads %s and %s", headA.Value, headB.Value)
	}
}

func TestAdmitInput_ChainTakesMomentumFieldsFromTheGivenMomentum(t *testing.T) {
	storage := feeTestStorage()
	saveTestDomains(t, storage, 1)
	momentum := testMomentum(42)
	send := testSend(9)
	common.FailIfErr(t, admitInput(storage, momentum, 1, send, []byte{0xB1}, types.ZeroHash, nil, nil))

	want := definition.NextInputChainValue(types.ZeroHash, &definition.InputRecord{
		InputEncoding: []byte{0xB1}, GlobalInputIndex: 0, MomentumHeight: momentum.Height, MomentumTime: momentum.TimestampUnix,
		MomentumHash: momentum.Hash, L1Sender: send.Address, UsedPlasma: send.TotalPlasma,
		RuntimeConfigHash: types.NewHash(nil),
	})
	o, err := definition.GetDomainInputOrdinal(storage, 1, 0)
	common.FailIfErr(t, err)
	if o.InputChainValueAfter != want {
		t.Fatalf("chain value %s want %s", o.InputChainValueAfter, want)
	}
	if o.SourceAccountBlockHash != send.Hash {
		t.Fatalf("source hash %s want %s", o.SourceAccountBlockHash, send.Hash)
	}
}

// ascendingAssets returns a and b in the ascending byte order the asset
// flow summary requires.
func ascendingAssets(a, b types.Hash) (types.Hash, types.Hash) {
	if bytes.Compare(a[:], b[:]) < 0 {
		return a, b
	}
	return b, a
}

// creditFor returns forAsset's credit: znnCredit when forAsset is znn,
// otherwise otherCredit.
func creditFor(forAsset, znn types.Hash, znnCredit, otherCredit int64) int64 {
	if forAsset == znn {
		return znnCredit
	}
	return otherCredit
}
