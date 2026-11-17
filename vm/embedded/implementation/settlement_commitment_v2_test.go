package implementation

import (
	"bytes"
	"encoding/binary"
	"math/big"
	"testing"

	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
)

// encodeV2ByOffset assembles a commitment by writing each field at its
// fixed byte offset, independently of encodeCommitment.
func encodeV2ByOffset(summary []byte, fee *big.Int) []byte {
	b := make([]byte, 227+len(summary)-4+32+4)
	binary.BigEndian.PutUint16(b[0:], 2)
	binary.BigEndian.PutUint16(b[2:], 1)
	binary.BigEndian.PutUint16(b[4:], 1)
	binary.BigEndian.PutUint32(b[6:], 1)
	binary.BigEndian.PutUint64(b[10:], 100)
	binary.BigEndian.PutUint64(b[18:], 0)
	binary.BigEndian.PutUint64(b[26:], 5)
	for i, v := range []byte{1, 2, 4, 6, 7} {
		copy(b[34+32*i:], bytes.Repeat([]byte{v}, 32))
	}
	b[194] = 0
	b[195], b[196] = 0xee, 0xee
	binary.BigEndian.PutUint64(b[215:], 12345)
	copy(b[223:], summary)
	fee.FillBytes(b[len(b)-36 : len(b)-4])
	return b
}

func TestDecodeBatchCommitment_V2VectorMatchesFixedOffsetLayout(t *testing.T) {
	vector := mustHex(t, conformanceCommitmentV2Hex)
	summary := mustHex(t, conformanceAssetFlowHex)
	if want := encodeV2ByOffset(summary, big.NewInt(300)); !bytes.Equal(vector, want) {
		t.Fatalf("vector differs from the fixed-offset layout:\n got %x\nwant %x", vector, want)
	}
	if len(vector) != 227+96*int(binary.BigEndian.Uint32(vector[223:]))+36 {
		t.Fatalf("length %d does not match 227 + 96n + 36", len(vector))
	}
}

func TestDecodeBatchCommitment_VersionCheckPrecedesEveryOtherField(t *testing.T) {
	valid := mustHex(t, conformanceCommitmentV2Hex)
	for _, c := range []struct {
		name   string
		mutate func(b []byte)
	}{
		{"protocol_version 1 with an oversized summary count", func(b []byte) { b[1] = 1; b[226] = 17 }},
		{"protocol_version 3 with a non-empty proofData", func(b []byte) { b[1] = 3; b[454] = 1 }},
		{"outbox_version 2 with an oversized summary count", func(b []byte) { b[3] = 2; b[226] = 17 }},
		{"damode_version 2 with an oversized summary count", func(b []byte) { b[5] = 2; b[226] = 17 }},
		{"damode_version 0 with a non-empty proofData", func(b []byte) { b[5] = 0; b[454] = 1 }},
	} {
		b := append([]byte{}, valid...)
		c.mutate(b)
		_, _, _, err := decodeBatchCommitment(b)
		expectErr(t, c.name, err, constants.ErrForbiddenParam)
	}
}

func TestSubmitBatchValidateSendBlock_RejectsEachVersionField(t *testing.T) {
	method := &SettlementSubmitBatchMethod{MethodName: definition.SettlementSubmitBatchMethodName}
	executor := feeTestAddress(0xE1)
	for _, c := range []struct {
		name   string
		offset int
		value  uint16
	}{
		{"protocol_version 0", 0, 0}, {"protocol_version 1", 0, 1}, {"protocol_version 3", 0, 3},
		{"outbox_version 0", 2, 0}, {"outbox_version 2", 2, 2},
		{"damode_version 0", 4, 0}, {"damode_version 2", 4, 2},
	} {
		b := encodeCommitment(batchSpec{domain: 1, executor: executor})
		binary.BigEndian.PutUint16(b[c.offset:], c.value)
		expectErr(t, c.name, method.ValidateSendBlock(submitBlock(t, method, executor, b)), constants.ErrForbiddenParam)
	}
}

func TestAcceptBatch_StoresEveryEntryField(t *testing.T) {
	storage := batchStorage(t)
	admitN(t, storage, batchDomain, 3, 0)
	seedCollected(t, storage, 5)
	summary := flowSummary()
	spec := batchSpec{
		domain: batchDomain, batchId: 0, first: 0, last: 2, pre: types.ZeroHash, post: rootOf(0x51),
		outbox: rootOf(0x61), summary: summary, feeTotal: big.NewInt(9),
	}
	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, spec))

	entry, err := definition.GetBatchEntry(storage, batchDomain, 0)
	common.FailIfErr(t, err)
	if entry.DomainId != batchDomain || entry.BatchId != 0 || entry.ProtocolVersion != 2 {
		t.Fatalf("unexpected key or version %+v", entry)
	}
	if entry.FirstInputSeq != 0 || entry.LastInputSeq != 2 {
		t.Fatalf("unexpected bounds %d..%d", entry.FirstInputSeq, entry.LastInputSeq)
	}
	for i, got := range []types.Hash{entry.PreStateRoot, entry.PostStateRoot, entry.ReceiptRoot, entry.OutboxRoot, entry.DaHash} {
		if want := []types.Hash{types.ZeroHash, rootOf(0x51), testHash(0x31), rootOf(0x61), testHash(0x34)}[i]; got != want {
			t.Fatalf("root %d: got %v want %v", i, got, want)
		}
	}
	if entry.DaMode != 0 || entry.ExecutorPillar != "pillar-a" {
		t.Fatalf("unexpected DA mode %d or executor %q", entry.DaMode, entry.ExecutorPillar)
	}
	if entry.SubmittedAtHeight != submitHeight0 || entry.FinalizeAtHeight != submitHeight0+batchDelay {
		t.Fatalf("unexpected heights %d, %d", entry.SubmittedAtHeight, entry.FinalizeAtHeight)
	}
	if !bytes.Equal(entry.AssetFlowSummary, summary) {
		t.Fatalf("unexpected summary %x", entry.AssetFlowSummary)
	}
	expectBig(t, "feeTotal", entry.FeeTotal, 9)
	if len(entry.ProofData) != 0 || entry.State != definition.BatchStateSubmitted {
		t.Fatalf("unexpected proofData %x or state %d", entry.ProofData, entry.State)
	}
}

func TestAcceptBatch_StoresWireFeeTotalWithZeroHeadroom(t *testing.T) {
	storage := batchStorage(t)
	admitN(t, storage, batchDomain, 1, 0)
	huge := new(big.Int).Set(common.BigP256m1)
	common.FailIfErr(t, submitBatch(t, storage, submitHeight0, batchSpec{
		domain: batchDomain, batchId: 0, first: 0, last: 0, pre: types.ZeroHash, post: rootOf(0x51), feeTotal: huge,
	}))
	entry, err := definition.GetBatchEntry(storage, batchDomain, 0)
	common.FailIfErr(t, err)
	if entry.FeeTotal.Cmp(huge) != 0 {
		t.Fatalf("stored feeTotal %v want %v", entry.FeeTotal, huge)
	}
	pending, err := definition.GetPendingFeesForEpoch(storage, feeEpochOf(submitHeight0))
	common.FailIfErr(t, err)
	if len(pending) != 0 {
		t.Fatalf("expected no pending record, got %d", len(pending))
	}
	expectAccrued(t, storage, 0)
}

func TestAccrueBatchFees_CapBoundary(t *testing.T) {
	for _, c := range []struct {
		name      string
		collected int64
		fee       int64
		want      int64
	}{
		{"fee one below headroom", 100, 99, 99},
		{"fee equal to headroom", 100, 100, 100},
		{"fee one above headroom", 100, 101, 100},
		{"zero headroom", 0, 7, 0},
	} {
		storage := feeTestStorage()
		seedCollected(t, storage, c.collected)
		entry := &definition.BatchEntry{ExecutorPillar: "pillar-a", SubmittedAtHeight: 2*feeEpochLen + 1, FinalizeAtHeight: 2*feeEpochLen + 9}
		common.FailIfErr(t, accrueBatchFees(storage, entry, big.NewInt(c.fee)))

		pending, err := definition.GetPendingFeesForEpoch(storage, 2)
		common.FailIfErr(t, err)
		var sum int64
		for _, p := range pending {
			sum += p.Amount.Int64()
		}
		if sum != c.want {
			t.Fatalf("%s: pending %d want %d", c.name, sum, c.want)
		}
		expectAccrued(t, storage, c.want)
		if _, err := definition.GetFeeEpoch(storage, 2); err != nil {
			t.Fatalf("%s: expected the epoch queued: %v", c.name, err)
		}
	}
}

func TestAccrueBatchFees_ExactHeadroomThenNothing(t *testing.T) {
	storage := feeTestStorage()
	seedCollected(t, storage, 100)
	entry := &definition.BatchEntry{ExecutorPillar: "pillar-a", SubmittedAtHeight: 2*feeEpochLen + 1, FinalizeAtHeight: 2*feeEpochLen + 9}
	common.FailIfErr(t, accrueBatchFees(storage, entry, big.NewInt(100)))
	common.FailIfErr(t, accrueBatchFees(storage, entry, big.NewInt(1)))
	common.FailIfErr(t, accrueBatchFees(storage, entry, common.BigP256m1))

	p, err := definition.GetPendingFee(storage, 2, "pillar-a")
	common.FailIfErr(t, err)
	expectBig(t, "pending", p.Amount, 100)
	expectAccrued(t, storage, 100)
}

func TestAccrueBatchFees_ShortfallCarriesForward(t *testing.T) {
	storage := feeTestStorage()
	seedCollected(t, storage, 10)
	first := &definition.BatchEntry{ExecutorPillar: "pillar-a", SubmittedAtHeight: 2*feeEpochLen + 1, FinalizeAtHeight: 2*feeEpochLen + 9}
	second := &definition.BatchEntry{ExecutorPillar: "pillar-b", SubmittedAtHeight: 3*feeEpochLen + 1, FinalizeAtHeight: 3*feeEpochLen + 9}
	common.FailIfErr(t, accrueBatchFees(storage, first, big.NewInt(1000)))

	seedCollected(t, storage, 25)
	common.FailIfErr(t, accrueBatchFees(storage, second, big.NewInt(1000)))
	b, err := definition.GetPendingFee(storage, 3, "pillar-b")
	common.FailIfErr(t, err)
	expectBig(t, "pillar-b takes only the newly collected 15", b.Amount, 15)
	expectAccrued(t, storage, 25)
}

func TestAccrueBatchFees_OverClaimKeepsSettlementGuard(t *testing.T) {
	storage := feeTestStorage()
	seedCollected(t, storage, 100)
	base := 2 * feeEpochLen
	common.FailIfErr(t, accrueBatchFees(storage, &definition.BatchEntry{ExecutorPillar: "pillar-a", SubmittedAtHeight: base + 1, FinalizeAtHeight: base + 9}, common.BigP256m1))
	common.FailIfErr(t, accrueBatchFees(storage, &definition.BatchEntry{ExecutorPillar: "pillar-b", SubmittedAtHeight: base + 2, FinalizeAtHeight: base + 9}, big.NewInt(50)))

	burn, err := settleNextFeeEpoch(storage, 3*feeEpochLen, feeTestPillars())
	common.FailIfErr(t, err)
	if burn == nil {
		t.Fatal("expected the epoch to settle despite the over-claim")
	}
	counters, err := definition.GetFeeCounters(storage)
	common.FailIfErr(t, err)
	spent := new(big.Int).Add(counters.TotalFeesBurned, counters.TotalFeesCredited)
	if spent.Cmp(counters.TotalFeesCollected) > 0 {
		t.Fatalf("burned plus credited %v exceeds collected %v", spent, counters.TotalFeesCollected)
	}
	expectBig(t, "burned plus credited", spent, 100)
}
