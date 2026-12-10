package definition

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"math/big"
	"strings"
	"testing"

	"github.com/zenon-network/go-zenon/common/crypto"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
)

func hashFromByte(b byte) types.Hash {
	var raw [types.HashSize]byte
	for i := range raw {
		raw[i] = b
	}
	h, err := types.BytesToHash(raw[:])
	if err != nil {
		panic(err)
	}
	return h
}

func addressFromByte(b byte) types.Address {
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

func TestDomainRecord_RoundTrip_FullFields(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	record := &DomainRecord{
		DomainRecordKey:  DomainRecordKey{DomainId: 7},
		DomainClass:      DomainClassExecution,
		RuntimeKind:      RuntimeKindWASM,
		StfSpecHash:      hashFromByte(1),
		GenesisStateRoot: hashFromByte(2),
		RuntimeConfig:    []byte("runtime-config-blob"),
		InputSource:      InputSourceL1Native,
		ExecProfile:      ExecProfileAttestation,
		ForeignProfile:   ForeignProfileNone,
		ProfileConfig:    []byte("attester-policy-config"),
		ChainBinding:     []byte("chain-binding-blob"),
		ProposerPolicy:   ProposerPolicySingle,
		FinalityModel:    FinalityModelDelay,
		Status:           DomainStatusActive,
	}
	if err := record.Save(memDb); err != nil {
		t.Fatal(err)
	}

	got, err := GetDomainRecord(memDb, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.DomainId != 7 {
		t.Fatalf("domainId mismatch: %v", got.DomainId)
	}
	if got.DomainClass != record.DomainClass || got.RuntimeKind != record.RuntimeKind ||
		got.StfSpecHash != record.StfSpecHash || got.GenesisStateRoot != record.GenesisStateRoot ||
		!bytes.Equal(got.RuntimeConfig, record.RuntimeConfig) || got.InputSource != record.InputSource ||
		got.ExecProfile != record.ExecProfile || got.ForeignProfile != record.ForeignProfile ||
		got.ProposerPolicy != record.ProposerPolicy ||
		got.FinalityModel != record.FinalityModel || got.Status != record.Status {
		t.Fatalf("scalar field mismatch: got %+v want %+v", got, record)
	}
	if string(got.ProfileConfig) != string(record.ProfileConfig) {
		t.Fatalf("profileConfig mismatch: got %q want %q", got.ProfileConfig, record.ProfileConfig)
	}
	if string(got.ChainBinding) != string(record.ChainBinding) {
		t.Fatalf("chainBinding mismatch: got %q want %q", got.ChainBinding, record.ChainBinding)
	}
}

func TestDomainRecord_RoundTrip_Defaults(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	record := &DomainRecord{
		DomainRecordKey: DomainRecordKey{DomainId: 1},
		DomainClass:     DomainClassExecution,
		RuntimeKind:     RuntimeKindWASM,
		StfSpecHash:     types.ZeroHash,
		RuntimeConfig:   []byte{},
		InputSource:     InputSourceL1Native,
		ExecProfile:     ExecProfileAttestation,
		ForeignProfile:  ForeignProfileNone,
		ProfileConfig:   []byte{},
		ChainBinding:    []byte{},
		ProposerPolicy:  ProposerPolicySingle,
		FinalityModel:   FinalityModelDelay,
		Status:          DomainStatusActive,
	}
	if err := record.Save(memDb); err != nil {
		t.Fatal(err)
	}

	got, err := GetDomainRecord(memDb, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ProfileConfig) != 0 || len(got.ChainBinding) != 0 {
		t.Fatalf("expected empty reserved blobs, got %+v", got)
	}
}

func TestDomainRecord_NotFound(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	_, err := GetDomainRecord(memDb, 42)
	if err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent, got %v", err)
	}
}

func TestBatchEntry_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	entry := &BatchEntry{
		BatchEntryKey:     BatchEntryKey{DomainId: 3, BatchId: 5},
		ProtocolVersion:   2,
		FirstInputSeq:     100,
		LastInputSeq:      163,
		PreStateRoot:      hashFromByte(0x10),
		PostStateRoot:     hashFromByte(0x11),
		ReceiptRoot:       hashFromByte(0x13),
		OutboxRoot:        hashFromByte(0x15),
		DaHash:            hashFromByte(0x16),
		DaMode:            1,
		ExecutorPillar:    "pillar-a",
		SubmittedAtHeight: 12345,
		FinalizeAtHeight:  12400,
		AssetFlowSummary:  []byte("asset-flow-summary-blob"),
		FeeTotal:          big.NewInt(300),
		ProofData:         []byte{},
		State:             BatchStateSubmitted,
	}
	if err := entry.Save(memDb); err != nil {
		t.Fatal(err)
	}

	got, err := GetBatchEntry(memDb, 3, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got.DomainId != 3 || got.BatchId != 5 {
		t.Fatalf("key mismatch: %+v", got.BatchEntryKey)
	}
	if got.ProtocolVersion != entry.ProtocolVersion || got.FirstInputSeq != entry.FirstInputSeq ||
		got.LastInputSeq != entry.LastInputSeq || got.PreStateRoot != entry.PreStateRoot ||
		got.PostStateRoot != entry.PostStateRoot ||
		got.ReceiptRoot != entry.ReceiptRoot ||
		got.OutboxRoot != entry.OutboxRoot || got.DaHash != entry.DaHash ||
		got.DaMode != entry.DaMode || got.ExecutorPillar != entry.ExecutorPillar ||
		got.SubmittedAtHeight != entry.SubmittedAtHeight || got.FinalizeAtHeight != entry.FinalizeAtHeight || got.State != entry.State {
		t.Fatalf("field mismatch: got %+v want %+v", got, entry)
	}
	if got.FeeTotal.Cmp(entry.FeeTotal) != 0 {
		t.Fatalf("feeTotal mismatch: got %v want %v", got.FeeTotal, entry.FeeTotal)
	}
	if string(got.AssetFlowSummary) != string(entry.AssetFlowSummary) {
		t.Fatalf("assetFlowSummary mismatch: got %q want %q", got.AssetFlowSummary, entry.AssetFlowSummary)
	}

	if _, err := GetBatchEntry(memDb, 3, 6); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent, got %v", err)
	}
}

func TestConservationCounters_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	domainId := uint32(1)
	assetId := hashFromByte(0x20)

	// zero-default on absence
	zero, err := GetConservationCounters(memDb, domainId, assetId)
	if err != nil {
		t.Fatal(err)
	}
	if zero.TotalDeposited.Sign() != 0 || zero.PendingWithdrawalReserve.Sign() != 0 || zero.TotalReleased.Sign() != 0 {
		t.Fatalf("expected zero-default counters, got %+v", zero)
	}

	counters := &ConservationCounters{
		DomainId:                 domainId,
		AssetId:                  assetId,
		TotalDeposited:           big.NewInt(1000),
		PendingWithdrawalReserve: big.NewInt(200),
		TotalReleased:            big.NewInt(300),
	}
	if err := counters.Save(memDb); err != nil {
		t.Fatal(err)
	}

	got, err := GetConservationCounters(memDb, domainId, assetId)
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalDeposited.Cmp(counters.TotalDeposited) != 0 ||
		got.PendingWithdrawalReserve.Cmp(counters.PendingWithdrawalReserve) != 0 ||
		got.TotalReleased.Cmp(counters.TotalReleased) != 0 {
		t.Fatalf("counters mismatch: got %+v want %+v", got, counters)
	}
}

func TestReceivedInputCounter_CumulativeDeposit_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	// received input counter: zero-default, then saved
	zeroCounter, err := GetReceivedInputCounter(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if zeroCounter.Count != 0 {
		t.Fatalf("expected zero-default counter, got %v", zeroCounter.Count)
	}
	counter := &ReceivedInputCounter{Count: 42}
	if err := counter.Save(memDb); err != nil {
		t.Fatal(err)
	}
	gotCounter, err := GetReceivedInputCounter(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if gotCounter.Count != 42 {
		t.Fatalf("counter mismatch: got %v want 42", gotCounter.Count)
	}

	domainId := uint32(2)
	assetId := hashFromByte(0x30)

	// cumulative deposit total: zero-default, then round-trip
	zeroTotal, err := GetCumulativeDepositTotal(memDb, domainId, assetId)
	if err != nil {
		t.Fatal(err)
	}
	if zeroTotal.CumulativeDeposited.Sign() != 0 || zeroTotal.CumulativeCredited.Sign() != 0 {
		t.Fatalf("expected zero-default total, got %v %v", zeroTotal.CumulativeDeposited, zeroTotal.CumulativeCredited)
	}
	total := &CumulativeDepositTotal{DomainId: domainId, AssetId: assetId, CumulativeDeposited: big.NewInt(999), CumulativeCredited: big.NewInt(400)}
	if err := total.Save(memDb); err != nil {
		t.Fatal(err)
	}
	gotTotal, err := GetCumulativeDepositTotal(memDb, domainId, assetId)
	if err != nil {
		t.Fatal(err)
	}
	if gotTotal.CumulativeDeposited.Cmp(big.NewInt(999)) != 0 || gotTotal.CumulativeCredited.Cmp(big.NewInt(400)) != 0 {
		t.Fatalf("total mismatch: got %v %v want 999 400", gotTotal.CumulativeDeposited, gotTotal.CumulativeCredited)
	}
}

func TestReleaseQueue_FIFOOrder(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	domainId := uint32(4)

	const n = 5
	for i := 0; i < n; i++ {
		entry := &ReleaseQueueEntry{
			Recipient: addressFromByte(byte(0x40 + i)),
			AssetId:   hashFromByte(byte(0x50 + i)),
			Amount:    big.NewInt(int64(1000 + i)),
			OutboxId:  hashFromByte(byte(0x60 + i)),
		}
		if err := EnqueueRelease(memDb, domainId, entry); err != nil {
			t.Fatal(err)
		}
	}

	meta, err := GetReleaseQueueMeta(memDb, domainId)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Head != 0 || meta.Tail != n {
		t.Fatalf("unexpected meta: %+v", meta)
	}

	for i := 0; i < n; i++ {
		entry, err := DequeueRelease(memDb, domainId)
		if err != nil {
			t.Fatal(err)
		}
		if entry.RegistrationIndex != uint64(i) {
			t.Fatalf("FIFO order broken: got index %d want %d", entry.RegistrationIndex, i)
		}
		if entry.Amount.Cmp(big.NewInt(int64(1000+i))) != 0 {
			t.Fatalf("FIFO amount mismatch at index %d: got %v", i, entry.Amount)
		}
	}

	if _, err := DequeueRelease(memDb, domainId); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent on empty queue, got %v", err)
	}
}

func TestChunkedInputRecord_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	domainId := uint32(9)
	payloadHash := hashFromByte(0x70)

	if _, err := GetChunkedInputRecord(memDb, domainId, addressFromByte(0x72), payloadHash); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent, got %v", err)
	}

	record := &ChunkedInputRecord{
		ChunkedInputRecordKey: ChunkedInputRecordKey{DomainId: domainId, Caller: addressFromByte(0x72), PayloadHash: payloadHash},
		TargetContract:        hashFromByte(0x71),
		PlasmaLimit:           5000,
		TotalSize:             123456,
		ChunkCount:            9,
		StartHeight:           555,
		ReceivedCount:         4,
	}
	if err := record.Save(memDb); err != nil {
		t.Fatal(err)
	}

	got, err := GetChunkedInputRecord(memDb, domainId, addressFromByte(0x72), payloadHash)
	if err != nil {
		t.Fatal(err)
	}
	if got.PayloadHash != payloadHash || got.TargetContract != record.TargetContract ||
		got.PlasmaLimit != record.PlasmaLimit ||
		got.TotalSize != record.TotalSize || got.ChunkCount != record.ChunkCount ||
		got.Caller != record.Caller || got.StartHeight != record.StartHeight ||
		got.ReceivedCount != record.ReceivedCount {
		t.Fatalf("chunked-input record mismatch: got %+v want %+v", got, record)
	}
}

func TestKeyPrefixes_NoCollisions(t *testing.T) {
	prefixes := map[string][]byte{
		"domainRecord":                domainRecordPrefix,
		"batchEntry":                  batchEntryPrefix,
		"inputSequenceCursor":         inputSequenceCursorPrefix,
		"receivedInputCounter":        receivedInputCounterKey,
		"cumulativeDepositTotal":      cumulativeDepositTotalPrefix,
		"conservationCounters":        conservationCountersPrefix,
		"releaseQueueEntry":           releaseQueueEntryPrefix,
		"releaseQueueMeta":            releaseQueueMetaPrefix,
		"chunkedInputRecord":          chunkedInputRecordPrefix,
		"processedOutbox":             processedOutboxPrefix,
		"executorSetMember":           executorSetMemberPrefix,
		"peripheryConfig":             peripheryConfigKey,
		"pendingFee":                  pendingFeePrefix,
		"feeEpoch":                    feeEpochPrefix,
		"feeCounters":                 feeCountersKey,
		"assetRegistry":               assetRegistryPrefix,
		"messageState":                messageStatePrefix,
		"validityKeyRegistry":         validityKeyRegistryPrefix,
		"globalPauseState":            globalPauseStateKey,
		"domainPauseState":            domainPauseStatePrefix,
		"domainConfig":                domainConfigPrefix,
		"assetConfig":                 assetConfigPrefix,
		"approvedDAModeSet":           approvedDAModeSetPrefix,
		"domainCounter":               domainCounterKey,
		"chunkedInputChunk":           chunkedInputChunkPrefix,
		"chunkedInputStartQueueEntry": chunkedInputStartQueueEntryPrefix,
		"chunkedInputStartQueueMeta":  chunkedInputStartQueueMetaKey,
		"domainInputCounter":          domainInputCounterPrefix,
		"domainInputOrdinal":          domainInputOrdinalPrefix,
		"releaseRateLimit":            releaseRateLimitPrefix,
		"batchWithdrawalTotal":        batchWithdrawalTotalPrefix,
		"inputChainHead":              inputChainHeadPrefix,
		"settlementChallenge":         settlementChallengePrefix,
		"peakMaxOutbox":               peakMaxOutboxPrefix,
		"lastInputMomentum":           lastInputMomentumPrefix,
	}

	seen := make(map[byte]string, len(prefixes))
	for name, prefix := range prefixes {
		if len(prefix) != 1 {
			t.Fatalf("%s: expected single-byte prefix, got %v", name, prefix)
		}
		b := prefix[0]
		if other, ok := seen[b]; ok {
			t.Fatalf("prefix collision: %s and %s both use 0x%02X", name, other, b)
		}
		seen[b] = name
	}
}

func TestInputSequenceCursor_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	domainId := uint32(6)

	zero, err := GetInputSequenceCursor(memDb, domainId)
	if err != nil {
		t.Fatal(err)
	}
	if *zero != (InputSequenceCursor{DomainId: domainId}) {
		t.Fatalf("expected zero-default cursor, got %+v", zero)
	}

	cursor := &InputSequenceCursor{DomainId: domainId, ConsumedInputCount: 77, NextBatchId: 5}
	if err := cursor.Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetInputSequenceCursor(memDb, domainId)
	if err != nil {
		t.Fatal(err)
	}
	if *got != *cursor {
		t.Fatalf("cursor mismatch: got %+v want %+v", got, cursor)
	}
}

func TestDomainInputCounter_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	zero, err := GetDomainInputCounter(memDb, 3)
	if err != nil {
		t.Fatal(err)
	}
	if zero.Count != 0 {
		t.Fatalf("expected zero-default counter, got %d", zero.Count)
	}

	if err := (&DomainInputCounter{DomainId: 3, Count: 9}).Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetDomainInputCounter(memDb, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got.Count != 9 {
		t.Fatalf("counter mismatch: got %d want 9", got.Count)
	}
	other, err := GetDomainInputCounter(memDb, 4)
	if err != nil {
		t.Fatal(err)
	}
	if other.Count != 0 {
		t.Fatalf("expected domain 4 untouched, got %d", other.Count)
	}
}

func TestDomainInputOrdinal_RoundTripAndDelete(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	if _, err := GetDomainInputOrdinal(memDb, 3, 0); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent, got %v", err)
	}

	ordinal := &DomainInputOrdinal{DomainId: 3, Ordinal: 2, GlobalInputIndex: 41, SourceAccountBlockHash: hashFromByte(0x5A), InputChainValueAfter: hashFromByte(0x5B)}
	if err := ordinal.Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetDomainInputOrdinal(memDb, 3, 2)
	if err != nil {
		t.Fatal(err)
	}
	if *got != *ordinal {
		t.Fatalf("ordinal mismatch: got %+v want %+v", got, ordinal)
	}
	if _, err := GetDomainInputOrdinal(memDb, 4, 2); err != constants.ErrDataNonExistent {
		t.Fatalf("expected other domain absent, got %v", err)
	}

	if err := ordinal.Delete(memDb); err != nil {
		t.Fatal(err)
	}
	if _, err := GetDomainInputOrdinal(memDb, 3, 2); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent after delete, got %v", err)
	}
}

func TestBatchEntry_IsFinalized(t *testing.T) {
	batch := &BatchEntry{FinalizeAtHeight: 100}
	if batch.IsFinalized(99) {
		t.Fatal("expected not finalized at FinalizeAtHeight-1")
	}
	if !batch.IsFinalized(100) || !batch.IsFinalized(101) {
		t.Fatal("expected finalized from FinalizeAtHeight")
	}
}

func TestDomainConfig_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	if _, err := GetDomainConfig(memDb, 1); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent, got %v", err)
	}

	first := &DomainConfig{DomainId: 1, WithdrawalDelay: 1234, RuntimeUpgradeDelay: 2345}
	second := &DomainConfig{DomainId: 2, WithdrawalDelay: 11, RuntimeUpgradeDelay: 22}
	if err := first.Save(memDb); err != nil {
		t.Fatal(err)
	}
	if err := second.Save(memDb); err != nil {
		t.Fatal(err)
	}

	for _, want := range []*DomainConfig{first, second} {
		got, err := GetDomainConfig(memDb, want.DomainId)
		if err != nil {
			t.Fatal(err)
		}
		if *got != *want {
			t.Fatalf("domain config mismatch: got %+v want %+v", got, want)
		}
	}
}

func TestAssetConfig_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	assetA, assetB := hashFromByte(0xA1), hashFromByte(0xB2)

	if _, err := GetAssetConfig(memDb, 1, assetA); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent, got %v", err)
	}

	config := &AssetConfig{DomainId: 1, AssetId: assetA, MaxBatchWithdrawal: big.NewInt(56789)}
	if err := config.Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetAssetConfig(memDb, 1, assetA)
	if err != nil {
		t.Fatal(err)
	}
	if got.DomainId != 1 || got.AssetId != assetA || got.MaxBatchWithdrawal.Cmp(big.NewInt(56789)) != 0 {
		t.Fatalf("asset config mismatch: got %+v", got)
	}

	if _, err := GetAssetConfig(memDb, 1, assetB); err != constants.ErrDataNonExistent {
		t.Fatalf("expected per-asset isolation, got %v", err)
	}
	if _, err := GetAssetConfig(memDb, 2, assetA); err != constants.ErrDataNonExistent {
		t.Fatalf("expected per-domain isolation, got %v", err)
	}
}

func TestApprovedDAModeSet_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	empty, err := GetApprovedDAModeSet(memDb, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Modes) != 0 {
		t.Fatalf("expected empty set, got %+v", empty)
	}

	set := &ApprovedDAModeSet{DomainId: 1, Modes: []byte{DAModeBestEffort}}
	if err := set.Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetApprovedDAModeSet(memDb, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.DomainId != 1 || string(got.Modes) != string(set.Modes) {
		t.Fatalf("mode set mismatch: got %+v", got)
	}

	other, err := GetApprovedDAModeSet(memDb, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(other.Modes) != 0 {
		t.Fatalf("expected per-domain isolation, got %+v", other)
	}
}

func TestLastDomainId(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	last, err := GetLastDomainId(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if last != 0 {
		t.Fatalf("expected 0 when absent, got %d", last)
	}

	if err := SetLastDomainId(memDb, 5); err != nil {
		t.Fatal(err)
	}
	last, err = GetLastDomainId(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if last != 5 {
		t.Fatalf("expected 5, got %d", last)
	}
}

func TestAssetRegistryEntry_RoundTrip_FullFields(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	assetId := hashFromByte(0xC3)

	entry := &AssetRegistryEntry{
		DomainId:                 3,
		AssetId:                  assetId,
		CustodyMode:              1,
		ForeignChainId:           []byte("chain"),
		ForeignAssetRef:          []byte("asset-ref"),
		DecimalsPolicy:           []byte("decimals"),
		ProvenForeignLocks:       big.NewInt(11),
		MintedSupply:             big.NewInt(22),
		BurnedSupply:             big.NewInt(33),
		AuthorizedForeignRelease: big.NewInt(44),
	}
	if err := entry.Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetAssetRegistryEntry(memDb, 3, assetId)
	if err != nil {
		t.Fatal(err)
	}
	if got.CustodyMode != 1 ||
		string(got.ForeignChainId) != "chain" || string(got.ForeignAssetRef) != "asset-ref" ||
		string(got.DecimalsPolicy) != "decimals" ||
		got.ProvenForeignLocks.Cmp(big.NewInt(11)) != 0 || got.MintedSupply.Cmp(big.NewInt(22)) != 0 ||
		got.BurnedSupply.Cmp(big.NewInt(33)) != 0 || got.AuthorizedForeignRelease.Cmp(big.NewInt(44)) != 0 {
		t.Fatalf("asset registry entry mismatch: got %+v want %+v", got, entry)
	}
}

func TestPauseState_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	// absent decodes to {false,false}, no error
	globalZero, err := GetGlobalPauseState(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if globalZero.SubmitPaused || globalZero.RelayPaused {
		t.Fatalf("expected zero-default global pause state, got %+v", globalZero)
	}
	domainZero, err := GetDomainPauseState(memDb, 7)
	if err != nil {
		t.Fatal(err)
	}
	if domainZero.SubmitPaused || domainZero.RelayPaused {
		t.Fatalf("expected zero-default domain pause state, got %+v", domainZero)
	}

	global := &PauseState{SubmitPaused: true, RelayPaused: false}
	if err := global.SaveGlobal(memDb); err != nil {
		t.Fatal(err)
	}
	gotGlobal, err := GetGlobalPauseState(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if !gotGlobal.SubmitPaused || gotGlobal.RelayPaused {
		t.Fatalf("global pause state mismatch: got %+v", gotGlobal)
	}

	domain := &PauseState{SubmitPaused: false, RelayPaused: true}
	if err := domain.SaveDomain(memDb, 7); err != nil {
		t.Fatal(err)
	}
	gotDomain, err := GetDomainPauseState(memDb, 7)
	if err != nil {
		t.Fatal(err)
	}
	if gotDomain.SubmitPaused || !gotDomain.RelayPaused {
		t.Fatalf("domain pause state mismatch: got %+v", gotDomain)
	}

	// another domain remains unaffected
	otherDomain, err := GetDomainPauseState(memDb, 8)
	if err != nil {
		t.Fatal(err)
	}
	if otherDomain.SubmitPaused || otherDomain.RelayPaused {
		t.Fatalf("expected domain 8 unaffected, got %+v", otherDomain)
	}
}

func TestIsSubmitPaused_IsRelayPaused(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	submitPaused, err := IsSubmitPaused(memDb, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if submitPaused {
		t.Fatal("expected SUBMIT not paused before any pause")
	}
	relayPaused, err := IsRelayPaused(memDb, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if relayPaused {
		t.Fatal("expected RELAY not paused before any pause")
	}

	// global SUBMIT pause affects any domain, RELAY stays independent
	global := &PauseState{SubmitPaused: true}
	if err := global.SaveGlobal(memDb); err != nil {
		t.Fatal(err)
	}
	if paused, err := IsSubmitPaused(memDb, 1, 10); err != nil || !paused {
		t.Fatalf("expected SUBMIT paused globally, got %v err %v", paused, err)
	}
	if paused, err := IsRelayPaused(memDb, 1, 10); err != nil || paused {
		t.Fatalf("expected RELAY unaffected by global SUBMIT pause, got %v err %v", paused, err)
	}

	// per-domain RELAY pause only affects that domain
	domain := &PauseState{RelayPaused: true}
	if err := domain.SaveDomain(memDb, 2); err != nil {
		t.Fatal(err)
	}
	if paused, err := IsRelayPaused(memDb, 2, 10); err != nil || !paused {
		t.Fatalf("expected RELAY paused for domain 2, got %v err %v", paused, err)
	}
	if paused, err := IsRelayPaused(memDb, 3, 10); err != nil || paused {
		t.Fatalf("expected RELAY unaffected for domain 3, got %v err %v", paused, err)
	}
	if paused, err := IsSubmitPaused(memDb, 3, 10); err != nil || !paused {
		t.Fatalf("expected SUBMIT still paused globally for domain 3, got %v err %v", paused, err)
	}
}

func TestProcessedOutbox_Membership(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	outboxId := hashFromByte(0x80)

	processed, err := IsOutboxProcessed(memDb, outboxId)
	if err != nil {
		t.Fatal(err)
	}
	if processed {
		t.Fatal("expected outbox to be unprocessed before it is set")
	}

	if err := SetProcessedOutbox(memDb, outboxId); err != nil {
		t.Fatal(err)
	}

	processed, err = IsOutboxProcessed(memDb, outboxId)
	if err != nil {
		t.Fatal(err)
	}
	if !processed {
		t.Fatal("expected outbox to be processed after it is set")
	}
}

func TestExecutorSet_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	set, err := GetExecutorSet(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if len(set) != 0 {
		t.Fatalf("expected empty set, got %d", len(set))
	}

	a := &ExecutorSetMember{PillarName: "pillar-a", ExecutorAddress: addressFromByte(0x01), RegistrationHeight: 10, Status: ExecutorStatusActive}
	b := &ExecutorSetMember{PillarName: "pillar-b", ExecutorAddress: addressFromByte(0x02), RegistrationHeight: 11, Status: ExecutorStatusActive}
	if err := a.Save(memDb); err != nil {
		t.Fatal(err)
	}
	if err := b.Save(memDb); err != nil {
		t.Fatal(err)
	}
	set, err = GetExecutorSet(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if len(set) != 2 {
		t.Fatalf("expected 2 members, got %d", len(set))
	}
	byName := map[string]*ExecutorSetMember{}
	for _, m := range set {
		byName[m.PillarName] = m
	}
	for _, want := range []*ExecutorSetMember{a, b} {
		got := byName[want.PillarName]
		if got == nil || *got != *want {
			t.Fatalf("member mismatch: got %+v want %+v", got, want)
		}
	}

	if err := a.Delete(memDb); err != nil {
		t.Fatal(err)
	}
	set, err = GetExecutorSet(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if len(set) != 1 || set[0].PillarName != "pillar-b" {
		t.Fatalf("expected only pillar-b after delete, got %+v", set)
	}
}

func TestExecutorSet_SkipsEmptyValues(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	a := &ExecutorSetMember{PillarName: "pillar-a", ExecutorAddress: addressFromByte(0x01), Status: ExecutorStatusActive}
	if err := a.Save(memDb); err != nil {
		t.Fatal(err)
	}
	if err := memDb.Put(ExecutorSetMemberKey("pillar-tombstone"), []byte{}); err != nil {
		t.Fatal(err)
	}
	set, err := GetExecutorSet(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if len(set) != 1 || set[0].PillarName != "pillar-a" {
		t.Fatalf("expected the tombstone to be skipped, got %+v", set)
	}
}

func TestPeripheryConfig_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	if _, err := GetPeripheryConfig(memDb); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent, got %v", err)
	}
	config := &PeripheryConfig{ZnnPerByteOfPayload: big.NewInt(5), ZnnPerByteOfState: big.NewInt(9)}
	if err := config.Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetPeripheryConfig(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if got.ZnnPerByteOfPayload.Cmp(big.NewInt(5)) != 0 || got.ZnnPerByteOfState.Cmp(big.NewInt(9)) != 0 {
		t.Fatalf("config mismatch: %+v", got)
	}
}

func TestPendingFee_RoundTrip_EpochIsolation(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	absent, err := GetPendingFee(memDb, 4, "pillar-a")
	if err != nil {
		t.Fatal(err)
	}
	if absent.Amount.Sign() != 0 || absent.Epoch != 4 || absent.PillarName != "pillar-a" {
		t.Fatalf("expected zero default, got %+v", absent)
	}

	for _, p := range []*PendingFee{
		{Epoch: 4, PillarName: "pillar-a", Amount: big.NewInt(100)},
		{Epoch: 4, PillarName: "pillar-b", Amount: big.NewInt(200)},
		{Epoch: 5, PillarName: "pillar-a", Amount: big.NewInt(300)},
	} {
		if err := p.Save(memDb); err != nil {
			t.Fatal(err)
		}
	}
	got, err := GetPendingFee(memDb, 4, "pillar-a")
	if err != nil {
		t.Fatal(err)
	}
	if got.Amount.Cmp(big.NewInt(100)) != 0 {
		t.Fatalf("amount mismatch: got %v want 100", got.Amount)
	}

	list, err := GetPendingFeesForEpoch(memDb, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 records for epoch 4, got %d", len(list))
	}
	total := new(big.Int)
	for _, p := range list {
		if p.Epoch != 4 {
			t.Fatalf("epoch 4 listing returned epoch %d", p.Epoch)
		}
		total.Add(total, p.Amount)
	}
	if total.Cmp(big.NewInt(300)) != 0 {
		t.Fatalf("expected epoch 4 total 300, got %v", total)
	}

	if err := list[0].Delete(memDb); err != nil {
		t.Fatal(err)
	}
	list, err = GetPendingFeesForEpoch(memDb, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 record after delete, got %d", len(list))
	}
}

func TestFeeEpochQueue_HeadAndRoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	if _, err := GetFeeEpochQueueHead(memDb); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent on empty queue, got %v", err)
	}
	if _, err := GetFeeEpoch(memDb, 9); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent, got %v", err)
	}

	for _, e := range []*FeeEpoch{
		{Epoch: 300, FinalityHeight: 1},
		{Epoch: 2, FinalityHeight: 22},
		{Epoch: 70000, FinalityHeight: 3},
	} {
		if err := e.Save(memDb); err != nil {
			t.Fatal(err)
		}
	}
	head, err := GetFeeEpochQueueHead(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if head.Epoch != 2 || head.FinalityHeight != 22 {
		t.Fatalf("expected head epoch 2 / finality 22, got %+v", head)
	}
	if err := head.Delete(memDb); err != nil {
		t.Fatal(err)
	}
	head, err = GetFeeEpochQueueHead(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if head.Epoch != 300 {
		t.Fatalf("expected head epoch 300 after delete, got %d", head.Epoch)
	}
}

func TestFeeEpochQueue_HeadSkipsEmptyValues(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	if err := memDb.Put(getFeeEpochKey(1), []byte{}); err != nil {
		t.Fatal(err)
	}
	if _, err := GetFeeEpochQueueHead(memDb); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent with only a tombstone, got %v", err)
	}
	if _, err := GetFeeEpoch(memDb, 1); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent for a tombstoned epoch, got %v", err)
	}
	if err := (&FeeEpoch{Epoch: 2, FinalityHeight: 5}).Save(memDb); err != nil {
		t.Fatal(err)
	}
	head, err := GetFeeEpochQueueHead(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if head.Epoch != 2 {
		t.Fatalf("expected head epoch 2 past the tombstone, got %d", head.Epoch)
	}
}

func TestPendingFees_SkipsEmptyValues(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	if err := memDb.Put(getPendingFeeKey(3, "pillar-gone"), []byte{}); err != nil {
		t.Fatal(err)
	}
	if err := (&PendingFee{Epoch: 3, PillarName: "pillar-a", Amount: big.NewInt(1)}).Save(memDb); err != nil {
		t.Fatal(err)
	}
	list, err := GetPendingFeesForEpoch(memDb, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].PillarName != "pillar-a" {
		t.Fatalf("expected the tombstone to be skipped, got %+v", list)
	}
}

func TestFeeCounters_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	zero, err := GetFeeCounters(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if zero.TotalFeesCollected.Sign() != 0 || zero.TotalFeesBurned.Sign() != 0 ||
		zero.TotalFeesCredited.Sign() != 0 || zero.TotalRewardsCollected.Sign() != 0 ||
		zero.TotalFeesAccrued.Sign() != 0 {
		t.Fatalf("expected zero counters, got %+v", zero)
	}
	counters := &FeeCounters{
		TotalFeesCollected:    big.NewInt(1),
		TotalFeesBurned:       big.NewInt(2),
		TotalFeesCredited:     big.NewInt(3),
		TotalRewardsCollected: big.NewInt(4),
		TotalFeesAccrued:      big.NewInt(5),
	}
	if err := counters.Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetFeeCounters(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalFeesCollected.Int64() != 1 || got.TotalFeesBurned.Int64() != 2 ||
		got.TotalFeesCredited.Int64() != 3 || got.TotalRewardsCollected.Int64() != 4 ||
		got.TotalFeesAccrued.Int64() != 5 {
		t.Fatalf("counters mismatch: %+v", got)
	}
}

func TestAssetId_CanonicalMapping(t *testing.T) {
	id := AssetIdFromZTS(types.ZnnTokenStandard)
	if id.String() != "0000000000000000000000000000000000000000000014e66318c6318c6318c6" {
		t.Fatalf("unexpected asset id %s", id.String())
	}
	zts, err := ZTSFromAssetId(id)
	if err != nil || zts != types.ZnnTokenStandard {
		t.Fatalf("expected ZNN, got %v, %v", zts, err)
	}
}

func TestAssetId_RejectsNonCanonical(t *testing.T) {
	for _, hexId := range []string{
		"0100000000000000000000000000000000000000000014e66318c6318c6318c6",
		"14e66318c6318c6318c600000000000000000000000000000000000000000000",
	} {
		id := types.HexToHashPanic(hexId)
		if _, err := ZTSFromAssetId(id); err != constants.ErrForbiddenParam {
			t.Fatalf("expected ErrForbiddenParam for %s, got %v", hexId, err)
		}
	}
}

func TestReleaseRateLimit_RoundTripAndDefault(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	absent, err := GetReleaseRateLimit(memDb, 3)
	if err != nil {
		t.Fatal(err)
	}
	if absent.DomainId != 3 || absent.Height != 0 {
		t.Fatalf("expected zero-default rate limit, got %+v", absent)
	}

	if err := (&ReleaseRateLimit{DomainId: 3, Height: 912}).Save(memDb); err != nil {
		t.Fatal(err)
	}
	if err := (&ReleaseRateLimit{DomainId: 4, Height: 77}).Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetReleaseRateLimit(memDb, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got.DomainId != 3 || got.Height != 912 {
		t.Fatalf("rate limit mismatch: %+v", got)
	}
	other, err := GetReleaseRateLimit(memDb, 4)
	if err != nil {
		t.Fatal(err)
	}
	if other.Height != 77 {
		t.Fatalf("domains must not share a rate limit record: %+v", other)
	}
}

func TestBatchWithdrawalTotal_RoundTripAndDefault(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	asset := hashFromByte(0x31)

	absent, err := GetBatchWithdrawalTotal(memDb, 1, 2, asset)
	if err != nil {
		t.Fatal(err)
	}
	if absent.ContractAmount.Sign() != 0 || absent.RefundAmount.Sign() != 0 ||
		absent.DomainId != 1 || absent.BatchId != 2 || absent.AssetId != asset {
		t.Fatalf("expected zero-default total, got %+v", absent)
	}

	big256 := new(big.Int).Lsh(big.NewInt(1), 200)
	total := &BatchWithdrawalTotal{
		DomainId: 1, BatchId: 2, AssetId: asset,
		ContractAmount: big256,
		RefundAmount:   big.NewInt(5),
	}
	if err := total.Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetBatchWithdrawalTotal(memDb, 1, 2, asset)
	if err != nil {
		t.Fatal(err)
	}
	if got.ContractAmount.Cmp(big256) != 0 || got.RefundAmount.Cmp(big.NewInt(5)) != 0 ||
		got.DomainId != 1 || got.BatchId != 2 || got.AssetId != asset {
		t.Fatalf("total mismatch: %+v", got)
	}
}

func TestBatchWithdrawalTotal_KeyedPerDomainBatchAndAsset(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	assetA, assetB := hashFromByte(0x41), hashFromByte(0x42)

	save := func(domain uint32, batch uint64, asset types.Hash, contract, refund int64) {
		t.Helper()
		total := &BatchWithdrawalTotal{
			DomainId: domain, BatchId: batch, AssetId: asset,
			ContractAmount: big.NewInt(contract), RefundAmount: big.NewInt(refund),
		}
		if err := total.Save(memDb); err != nil {
			t.Fatal(err)
		}
	}
	save(1, 0, assetA, 10, 1)
	save(1, 1, assetA, 20, 2)
	save(1, 0, assetB, 30, 3)
	save(2, 0, assetA, 40, 4)

	cases := []struct {
		domain   uint32
		batch    uint64
		asset    types.Hash
		contract int64
		refund   int64
	}{
		{1, 0, assetA, 10, 1},
		{1, 1, assetA, 20, 2},
		{1, 0, assetB, 30, 3},
		{2, 0, assetA, 40, 4},
		{2, 1, assetA, 0, 0},
	}
	for _, c := range cases {
		got, err := GetBatchWithdrawalTotal(memDb, c.domain, c.batch, c.asset)
		if err != nil {
			t.Fatal(err)
		}
		if got.ContractAmount.Cmp(big.NewInt(c.contract)) != 0 || got.RefundAmount.Cmp(big.NewInt(c.refund)) != 0 {
			t.Fatalf("(%d,%d,%x): got %v/%v want %d/%d", c.domain, c.batch, c.asset[:2], got.ContractAmount, got.RefundAmount, c.contract, c.refund)
		}
	}
}

func TestExportedKeyBuilders_MatchPrefixTable(t *testing.T) {
	h := hashFromByte(0xAA)
	hHex := strings.Repeat("aa", 32)
	a := addressFromByte(0x72)
	aHex := hex.EncodeToString(a.Bytes())
	pillarHex := hex.EncodeToString(types.NewHash([]byte("pillar-a")).Bytes())
	record := ChunkedInputRecordKey{DomainId: 7, Caller: a, PayloadHash: h}

	for _, row := range []struct {
		name    string
		got     []byte
		wantHex string
	}{
		{"InputSequenceCursorKey", InputSequenceCursorKey(7), "03" + "00000007"},
		{"DomainInputCounterKey", DomainInputCounterKey(7), "1f" + "00000007"},
		{"DomainInputOrdinalKey", DomainInputOrdinalKey(7, 9), "20" + "00000007" + "0000000000000009"},
		{"BatchEntryKey", (&BatchEntryKey{DomainId: 7, BatchId: 9}).Key(), "02" + "00000007" + "0000000000000009"},
		{"ReleaseQueueMetaKey", ReleaseQueueMetaKey(7), "09" + "00000007"},
		{"AssetConfigKey", AssetConfigKey(7, h), "16" + "00000007" + hHex},
		{"GlobalPauseStateKey", GlobalPauseStateKey(), "12"},
		{"DomainPauseStateKey", DomainPauseStateKey(7), "13" + "00000007"},
		{"ExecutorSetMemberKey", ExecutorSetMemberKey("pillar-a"), "0c" + pillarHex},
		{"ProcessedOutboxKey", ProcessedOutboxKey(h), "0b" + hHex},
		{"DomainRecordKey", (&DomainRecordKey{DomainId: 7}).Key(), "01" + "00000007"},
		{"InputChainHeadKey", InputChainHeadKey(7), "23" + "00000007"},
		{"peakMaxOutboxKey", getPeakMaxOutboxKey(7), "25" + "00000007"},
		{"LastInputMomentumKey", LastInputMomentumKey(7), "26" + "00000007"},
		{"ReleaseQueueEntryKey", (&ReleaseQueueEntryKey{DomainId: 7, RegistrationIndex: 9}).Key(), "08" + "00000007" + "0000000000000009"},
		{"ChunkedInputRecordKey", record.Key(), "0a" + "00000007" + aHex + hHex},
		{"ChunkedInputChunkKey", (&ChunkedInputChunkKey{ChunkedInputRecordKey: record, StartHeight: 11, ChunkIndex: 3}).Key(), "1c" + "00000007" + aHex + hHex + "000000000000000b" + "00000003"},
	} {
		if got := hex.EncodeToString(row.got); got != row.wantHex {
			t.Errorf("%s: got %s want %s", row.name, got, row.wantHex)
		}
	}
}

func TestExportedVariableNames_DecodeEntries(t *testing.T) {
	h := hashFromByte(0xAA)
	a := addressFromByte(0x72)
	newDb := func() db.DB { return db.DisableNotFound(db.NewMemDB()) }
	raw := func(t *testing.T, store db.DB, key []byte) []byte {
		t.Helper()
		data, err := store.Get(key)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) == 0 {
			t.Fatalf("no value stored under %x", key)
		}
		return data
	}

	t.Run("DomainRecord", func(t *testing.T) {
		store := newDb()
		in := &DomainRecord{DomainRecordKey: DomainRecordKey{DomainId: 7}, StfSpecHash: h, GenesisStateRoot: hashFromByte(2), RuntimeConfig: []byte{1, 2, 3}, Status: DomainStatusPaused, ProfileConfig: []byte{}, ChainBinding: []byte{}}
		if err := in.Save(store); err != nil {
			t.Fatal(err)
		}
		out := new(DomainRecord)
		if err := ABISettlement.UnpackVariable(out, DomainRecordVariableName, raw(t, store, in.Key())); err != nil {
			t.Fatal(err)
		}
		if out.StfSpecHash != h || out.GenesisStateRoot != hashFromByte(2) || !bytes.Equal(out.RuntimeConfig, []byte{1, 2, 3}) || out.Status != DomainStatusPaused {
			t.Fatalf("got %+v", out)
		}
	})
	t.Run("BatchEntry", func(t *testing.T) {
		store := newDb()
		in := &BatchEntry{BatchEntryKey: BatchEntryKey{DomainId: 7, BatchId: 9}, LastInputSeq: 12, PostStateRoot: h, ExecutorPillar: "pillar-a", FinalizeAtHeight: 30, AssetFlowSummary: []byte{}, FeeTotal: big.NewInt(7), ProofData: []byte{}}
		if err := in.Save(store); err != nil {
			t.Fatal(err)
		}
		out := new(BatchEntry)
		if err := ABISettlement.UnpackVariable(out, BatchEntryVariableName, raw(t, store, in.Key())); err != nil {
			t.Fatal(err)
		}
		if out.LastInputSeq != 12 || out.PostStateRoot != h || out.ExecutorPillar != "pillar-a" || out.FinalizeAtHeight != 30 || out.FeeTotal.Int64() != 7 {
			t.Fatalf("got %+v", out)
		}
	})
	t.Run("InputSequenceCursor", func(t *testing.T) {
		store := newDb()
		in := &InputSequenceCursor{DomainId: 7, ConsumedInputCount: 1, NextBatchId: 2}
		if err := in.Save(store); err != nil {
			t.Fatal(err)
		}
		out := new(InputSequenceCursor)
		if err := ABISettlement.UnpackVariable(out, InputSequenceCursorVariableName, raw(t, store, InputSequenceCursorKey(7))); err != nil {
			t.Fatal(err)
		}
		out.DomainId = 7
		if *out != *in {
			t.Fatalf("got %+v want %+v", out, in)
		}
	})
	t.Run("DomainInputCounter", func(t *testing.T) {
		store := newDb()
		in := &DomainInputCounter{DomainId: 7, Count: 5}
		if err := in.Save(store); err != nil {
			t.Fatal(err)
		}
		out := new(DomainInputCounter)
		if err := ABISettlement.UnpackVariable(out, DomainInputCounterVariableName, raw(t, store, DomainInputCounterKey(7))); err != nil {
			t.Fatal(err)
		}
		if out.Count != 5 {
			t.Fatalf("got %+v", out)
		}
	})
	t.Run("DomainInputOrdinal", func(t *testing.T) {
		store := newDb()
		in := &DomainInputOrdinal{DomainId: 7, Ordinal: 9, GlobalInputIndex: 41, SourceAccountBlockHash: h, InputChainValueAfter: hashFromByte(0x5C)}
		if err := in.Save(store); err != nil {
			t.Fatal(err)
		}
		out := new(DomainInputOrdinal)
		if err := ABISettlement.UnpackVariable(out, DomainInputOrdinalVariableName, raw(t, store, DomainInputOrdinalKey(7, 9))); err != nil {
			t.Fatal(err)
		}
		if out.GlobalInputIndex != 41 || out.SourceAccountBlockHash != h || out.InputChainValueAfter != hashFromByte(0x5C) {
			t.Fatalf("got %+v", out)
		}
	})
	t.Run("InputChainHead", func(t *testing.T) {
		store := newDb()
		in := &InputChainHead{DomainId: 7, Value: h}
		if err := in.Save(store); err != nil {
			t.Fatal(err)
		}
		out := new(InputChainHead)
		if err := ABISettlement.UnpackVariable(out, InputChainHeadVariableName, raw(t, store, InputChainHeadKey(7))); err != nil {
			t.Fatal(err)
		}
		if out.Value != h {
			t.Fatalf("got %+v", out)
		}
	})
	t.Run("ReleaseQueueMeta", func(t *testing.T) {
		store := newDb()
		in := &ReleaseQueueMeta{DomainId: 7, Head: 2, Tail: 5}
		if err := in.Save(store); err != nil {
			t.Fatal(err)
		}
		out := new(ReleaseQueueMeta)
		if err := ABISettlement.UnpackVariable(out, ReleaseQueueMetaVariableName, raw(t, store, ReleaseQueueMetaKey(7))); err != nil {
			t.Fatal(err)
		}
		if out.Head != 2 || out.Tail != 5 {
			t.Fatalf("got %+v", out)
		}
	})
	t.Run("ExecutorSetMember", func(t *testing.T) {
		store := newDb()
		in := &ExecutorSetMember{PillarName: "pillar-a", ExecutorAddress: a, RegistrationHeight: 12, Status: ExecutorStatusActive}
		if err := in.Save(store); err != nil {
			t.Fatal(err)
		}
		out := new(ExecutorSetMember)
		if err := ABISettlement.UnpackVariable(out, ExecutorSetMemberVariableName, raw(t, store, ExecutorSetMemberKey("pillar-a"))); err != nil {
			t.Fatal(err)
		}
		if *out != *in {
			t.Fatalf("got %+v want %+v", out, in)
		}
	})
	t.Run("AssetConfig", func(t *testing.T) {
		store := newDb()
		in := &AssetConfig{DomainId: 7, AssetId: h, MaxBatchWithdrawal: big.NewInt(1000)}
		if err := in.Save(store); err != nil {
			t.Fatal(err)
		}
		out := new(AssetConfig)
		if err := ABISettlement.UnpackVariable(out, AssetConfigVariableName, raw(t, store, AssetConfigKey(7, h))); err != nil {
			t.Fatal(err)
		}
		if out.MaxBatchWithdrawal.Cmp(big.NewInt(1000)) != 0 {
			t.Fatalf("got %+v", out)
		}
	})
	t.Run("PauseState", func(t *testing.T) {
		store := newDb()
		if err := (&PauseState{SubmitPaused: true}).SaveGlobal(store); err != nil {
			t.Fatal(err)
		}
		if err := (&PauseState{RelayPaused: true}).SaveDomain(store, 7); err != nil {
			t.Fatal(err)
		}
		global := new(PauseState)
		if err := ABISettlement.UnpackVariable(global, PauseStateVariableName, raw(t, store, GlobalPauseStateKey())); err != nil {
			t.Fatal(err)
		}
		domain := new(PauseState)
		if err := ABISettlement.UnpackVariable(domain, PauseStateVariableName, raw(t, store, DomainPauseStateKey(7))); err != nil {
			t.Fatal(err)
		}
		if !global.SubmitPaused || global.RelayPaused || domain.SubmitPaused || !domain.RelayPaused {
			t.Fatalf("got global %+v domain %+v", global, domain)
		}
	})
}

func testRuntimeConfig() *RuntimeConfig {
	return &RuntimeConfig{
		MaxCallPayload:        8192,
		MaxInputGas:           100_000_000,
		MaxReturnData:         4096,
		MaxExecutionResult:    32768,
		MaxStateValueSize:     16384,
		MaxEventsPerExecution: 64,
		MaxEventDataSize:      1024,
		MaxTopicsPerEvent:     4,
		MaxOutboxPerExecution: 32,
		MaxChunkedPayload:     262144,
		StorageFees:           StorageFeesRuntime,
	}
}

func TestRuntimeConfig_RoundTrip(t *testing.T) {
	in := testRuntimeConfig()
	encoded := in.Encode()
	if len(encoded) != 40 {
		t.Fatalf("expected 40 bytes, got %d", len(encoded))
	}
	out, err := DecodeRuntimeConfig(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if *out != *in {
		t.Fatalf("got %+v want %+v", out, in)
	}
}

func TestDecodeRuntimeConfig_Rejects(t *testing.T) {
	good := testRuntimeConfig().Encode()
	withVersion := func(v byte) []byte {
		b := append([]byte{}, good...)
		b[1] = v
		return b
	}
	for name, b := range map[string][]byte{
		"empty":     {},
		"39 bytes":  good[:39],
		"41 bytes":  append(append([]byte{}, good...), 0),
		"version 0": withVersion(0),
		"version 2": withVersion(2),
	} {
		if _, err := DecodeRuntimeConfig(b); err != constants.ErrForbiddenParam {
			t.Fatalf("%s: expected ErrForbiddenParam, got %v", name, err)
		}
	}
}

func TestComputeStfSpecHash_FoldsFields(t *testing.T) {
	base := func() *DomainRecord {
		return &DomainRecord{
			DomainClass: 1, RuntimeKind: 1, GenesisStateRoot: hashFromByte(3),
			RuntimeConfig: testRuntimeConfig().Encode(), InputSource: 1, ExecProfile: 1, ForeignProfile: 1,
			ProfileConfig: []byte{1, 2}, ChainBinding: []byte{3, 4},
			ProposerPolicy: 1, FinalityModel: 1, Status: 1,
		}
	}
	want := base().ComputeStfSpecHash()
	if got := want.String(); got != "0615f16651bbdd742d54342e3658552aba9518e34354be732046446f91c546c1" {
		t.Fatalf("unexpected derived hash %s", got)
	}

	folded := map[string]func(*DomainRecord){
		"DomainClass":      func(d *DomainRecord) { d.DomainClass++ },
		"RuntimeKind":      func(d *DomainRecord) { d.RuntimeKind++ },
		"GenesisStateRoot": func(d *DomainRecord) { d.GenesisStateRoot = hashFromByte(4) },
		"RuntimeConfig":    func(d *DomainRecord) { d.RuntimeConfig = d.RuntimeConfig[:39] },
		"InputSource":      func(d *DomainRecord) { d.InputSource++ },
		"ExecProfile":      func(d *DomainRecord) { d.ExecProfile++ },
		"ForeignProfile":   func(d *DomainRecord) { d.ForeignProfile++ },
		"ProfileConfig":    func(d *DomainRecord) { d.ProfileConfig = []byte{1, 9} },
		"ChainBinding":     func(d *DomainRecord) { d.ChainBinding = []byte{3, 9} },
	}
	for name, mutate := range folded {
		d := base()
		mutate(d)
		if d.ComputeStfSpecHash() == want {
			t.Fatalf("%s must change the hash", name)
		}
	}

	unfolded := map[string]func(*DomainRecord){
		"ProposerPolicy":     func(d *DomainRecord) { d.ProposerPolicy++ },
		"FinalityModel":      func(d *DomainRecord) { d.FinalityModel++ },
		"Status":             func(d *DomainRecord) { d.Status++ },
		"BacklogSinceHeight": func(d *DomainRecord) { d.BacklogSinceHeight++ },
		"ActivationHeight":   func(d *DomainRecord) { d.ActivationHeight++ },
	}
	for name, mutate := range unfolded {
		d := base()
		mutate(d)
		if d.ComputeStfSpecHash() != want {
			t.Fatalf("%s must not change the hash", name)
		}
	}

	// moving one byte between ProfileConfig and ChainBinding changes the
	// hash because each is length-prefixed
	d := base()
	d.ProfileConfig, d.ChainBinding = []byte{1}, []byte{2, 3, 4}
	if d.ComputeStfSpecHash() == want {
		t.Fatal("moving a byte between ProfileConfig and ChainBinding must change the hash")
	}
}

func TestRuntimeConfig_EncodeWireLayout(t *testing.T) {
	c := &RuntimeConfig{
		MaxCallPayload:        0x01020304,
		MaxInputGas:           0x0506070809101112,
		MaxReturnData:         0x13141516,
		MaxExecutionResult:    0x17181920,
		MaxStateValueSize:     0x21222324,
		MaxEventsPerExecution: 0x2526,
		MaxEventDataSize:      0x27282930,
		MaxTopicsPerEvent:     0x31,
		MaxOutboxPerExecution: 0x3233,
		MaxChunkedPayload:     0x34353637,
		StorageFees:           StorageFeesRuntime,
	}
	want := []byte{
		0x00, 0x01,
		0x01, 0x02, 0x03, 0x04,
		0x05, 0x06, 0x07, 0x08, 0x09, 0x10, 0x11, 0x12,
		0x13, 0x14, 0x15, 0x16,
		0x17, 0x18, 0x19, 0x20,
		0x21, 0x22, 0x23, 0x24,
		0x25, 0x26,
		0x27, 0x28, 0x29, 0x30,
		0x31,
		0x32, 0x33,
		0x34, 0x35, 0x36, 0x37,
		0x01,
	}
	if got := c.Encode(); !bytes.Equal(got, want) {
		t.Fatalf("got %x want %x", got, want)
	}
	out, err := DecodeRuntimeConfig(want)
	if err != nil || *out != *c {
		t.Fatalf("decode got %+v err %v want %+v", out, err, c)
	}
}

func TestComputeStfSpecHash_FoldsEveryRuntimeConfigByte(t *testing.T) {
	record := func(cfg []byte) *DomainRecord {
		return &DomainRecord{RuntimeConfig: cfg, GenesisStateRoot: hashFromByte(3)}
	}
	good := testRuntimeConfig().Encode()
	want := record(good).ComputeStfSpecHash()
	for i := range good {
		b := append([]byte{}, good...)
		b[i] ^= 0x01
		if record(b).ComputeStfSpecHash() == want {
			t.Fatalf("runtimeConfig byte %d must change the hash", i)
		}
	}
}

func TestChunkedInputRecord_InputEncoding(t *testing.T) {
	record := &ChunkedInputRecord{
		ChunkedInputRecordKey: ChunkedInputRecordKey{DomainId: 1, Caller: addressFromByte(0x27), PayloadHash: hashFromByte(0x26)},
		TargetContract:        hashFromByte(0x25),
		PlasmaLimit:           100,
		TotalSize:             4096,
		ChunkCount:            1,
		StartHeight:           9,
		ReceivedCount:         1,
	}
	source := hashFromByte(0x24)

	want, err := hex.DecodeString("08" +
		strings.Repeat("24", 32) + // source_account_block_hash
		strings.Repeat("25", 32) + // target_contract
		"0000000000000064" + // plasma_limit
		strings.Repeat("26", 32) + // payload_hash
		"0000000000001000" + // total_size
		strings.Repeat("27", 32)) // chunks_hash
	if err != nil {
		t.Fatal(err)
	}
	got := record.InputEncoding(source, hashFromByte(0x27))
	if len(got) != 145 {
		t.Fatalf("encoding length: got %d want 145", len(got))
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("encoding mismatch:\n got %x\nwant %x", got, want)
	}

	other := *record
	other.Caller = addressFromByte(0x28)
	other.ChunkCount = 7
	other.StartHeight = 99
	other.ReceivedCount = 7
	if !bytes.Equal(other.InputEncoding(source, hashFromByte(0x27)), want) {
		t.Fatal("encoding depends on Caller, ChunkCount, StartHeight or ReceivedCount")
	}
	if bytes.Equal(record.InputEncoding(source, hashFromByte(0x28)), want) {
		t.Fatal("encoding ignores the chunks hash")
	}
}

func TestChunkedInputRecord_ChunksHash(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	key := ChunkedInputRecordKey{DomainId: 1, Caller: addressFromByte(0x27), PayloadHash: hashFromByte(0x26)}
	record := &ChunkedInputRecord{ChunkedInputRecordKey: key, ChunkCount: 3, StartHeight: 9, ReceivedCount: 3}
	for _, i := range []uint32{2, 0, 1} {
		chunk := &ChunkedInputChunk{
			ChunkedInputChunkKey: ChunkedInputChunkKey{ChunkedInputRecordKey: key, StartHeight: 9, ChunkIndex: i},
			ChunkHash:            hashFromByte(0x40 + byte(i)),
		}
		if err := chunk.Save(memDb); err != nil {
			t.Fatal(err)
		}
	}
	stray := []ChunkedInputChunkKey{
		{ChunkedInputRecordKey: key, StartHeight: 8, ChunkIndex: 0},
		{ChunkedInputRecordKey: ChunkedInputRecordKey{DomainId: 1, Caller: addressFromByte(0x28), PayloadHash: hashFromByte(0x26)}, StartHeight: 9, ChunkIndex: 3},
	}
	for _, k := range stray {
		if err := (&ChunkedInputChunk{ChunkedInputChunkKey: k, ChunkHash: hashFromByte(0x77)}).Save(memDb); err != nil {
			t.Fatal(err)
		}
	}

	want := types.BytesToHashPanic(crypto.Hash(mustDecodeHex(t, strings.Repeat("40", 32)+strings.Repeat("41", 32)+strings.Repeat("42", 32))))
	got, err := record.ChunksHash(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("chunks hash: got %s want %s", got, want)
	}

	record.ChunkCount = 4
	if _, err := record.ChunksHash(memDb); err != constants.ErrDataNonExistent {
		t.Fatalf("missing chunk: got %v want ErrDataNonExistent", err)
	}
}

func TestLastInputMomentum(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	if _, _, err := GetLastInputMomentum(memDb, 1); err != constants.ErrDataNonExistent {
		t.Fatalf("absent: got %v want ErrDataNonExistent", err)
	}
	if err := SetLastInputMomentum(memDb, 1, 8, 3); err != nil {
		t.Fatal(err)
	}
	height, ordinal, err := GetLastInputMomentum(memDb, 1)
	if err != nil || height != 8 || ordinal != 3 {
		t.Fatalf("got (%d, %d, %v) want (8, 3, nil)", height, ordinal, err)
	}
	raw, err := memDb.Get(LastInputMomentumKey(1))
	if err != nil {
		t.Fatal(err)
	}
	if want := mustDecodeHex(t, "0000000000000008"+"00000003"); !bytes.Equal(raw, want) {
		t.Fatalf("raw value: got %x want %x", raw, want)
	}
	for _, size := range []int{11, 13} {
		if err := memDb.Put(LastInputMomentumKey(1), make([]byte, size)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := GetLastInputMomentum(memDb, 1); err == nil || err == constants.ErrDataNonExistent {
			t.Fatalf("%d bytes: got %v want a length error", size, err)
		}
	}
	if _, _, err := GetLastInputMomentum(memDb, 2); err != constants.ErrDataNonExistent {
		t.Fatalf("domain 2: got %v want ErrDataNonExistent", err)
	}
}

func TestInputChainHead_RoundTrip(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())

	zero, err := GetInputChainHead(memDb, 3)
	if err != nil {
		t.Fatal(err)
	}
	if zero.Value != types.ZeroHash {
		t.Fatalf("expected zero-default head, got %s", zero.Value)
	}

	if err := (&InputChainHead{DomainId: 3, Value: hashFromByte(0x61)}).Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetInputChainHead(memDb, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got.Value != hashFromByte(0x61) {
		t.Fatalf("head mismatch: got %s", got.Value)
	}
	other, err := GetInputChainHead(memDb, 4)
	if err != nil {
		t.Fatal(err)
	}
	if other.Value != types.ZeroHash {
		t.Fatalf("expected domain 4 untouched, got %s", other.Value)
	}
}

func TestInputRecord_EncodeAndChain(t *testing.T) {
	kind8 := "08" +
		strings.Repeat("24", 32) + // source_account_block_hash
		strings.Repeat("25", 32) + // target_contract
		"0000000000000064" + // plasma_limit
		strings.Repeat("26", 32) + // payload_hash
		"0000000000001000" + // total_size
		strings.Repeat("27", 32) // chunks_hash
	kind8Bytes, err := hex.DecodeString(kind8)
	if err != nil {
		t.Fatal(err)
	}
	bEncoding, err := hex.DecodeString("01" + strings.Repeat("41", 32))
	if err != nil {
		t.Fatal(err)
	}

	a := &InputRecord{
		InputEncoding:        kind8Bytes,
		GlobalInputIndex:     5,
		MomentumInputOrdinal: 2,
		MomentumHeight:       100,
		MomentumTime:         1700000000,
		MomentumHash:         hashFromByte(0x31),
		L1Sender:             repeatedAddress(0x32),
		UsedPlasma:           21000,
		Fee:                  big.NewInt(300),
		RuntimeConfigHash:    hashFromByte(0x35),
	}
	b := &InputRecord{
		InputEncoding:        bEncoding,
		GlobalInputIndex:     9,
		MomentumInputOrdinal: 0,
		MomentumHeight:       101,
		MomentumTime:         1700000010,
		MomentumHash:         hashFromByte(0x33),
		L1Sender:             repeatedAddress(0x34),
		RuntimeConfigHash:    hashFromByte(0x36),
	}

	wantA := mustDecodeHex(t, "00000091"+ // len(canonical_input_encoding) = 145
		kind8+
		"0000000000000005"+ // global_input_index
		"00000002"+ // momentum_input_ordinal
		"0000000000000064"+ // momentum_height
		"000000006553f100"+ // momentum_time
		strings.Repeat("31", 32)+ // momentum_hash
		strings.Repeat("32", 20)+ // l1_sender
		"0000000000005208"+ // used_plasma
		strings.Repeat("00", 30)+"012c"+ // fee
		strings.Repeat("35", 32)) // runtime_config_hash
	wantB := mustDecodeHex(t, "00000021"+"01"+strings.Repeat("41", 32)+
		"0000000000000009"+"00000000"+
		"0000000000000065"+"000000006553f10a"+
		strings.Repeat("33", 32)+strings.Repeat("34", 20)+
		"0000000000000000"+strings.Repeat("00", 32)+
		strings.Repeat("36", 32))

	if got := a.Encode(); len(got) != 301 || !bytes.Equal(got, wantA) {
		t.Fatalf("record A: length %d\n got %x\nwant %x", len(got), got, wantA)
	}
	if got := b.Encode(); len(got) != 189 || !bytes.Equal(got, wantB) {
		t.Fatalf("record B: length %d\n got %x\nwant %x", len(got), got, wantB)
	}

	v1 := NextInputChainValue(types.ZeroHash, a)
	if !bytes.Equal(v1.Bytes(), crypto.Hash(make([]byte, 32), wantA)) {
		t.Fatalf("first chain value mismatch: %s", v1)
	}
	v2 := NextInputChainValue(v1, b)
	if !bytes.Equal(v2.Bytes(), crypto.Hash(v1.Bytes(), wantB)) {
		t.Fatalf("second chain value mismatch: %s", v2)
	}
}

func mustDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	out, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// repeatedAddress returns an address whose 20 bytes all equal b.
func repeatedAddress(b byte) types.Address {
	var a types.Address
	for i := range a {
		a[i] = b
	}
	return a
}

func TestPauseState_InForceAndEndHeight(t *testing.T) {
	max := constants.MaxPauseDuration
	p := &PauseState{SubmitPaused: true, SubmitHeight: 100}
	if !p.InForce(PauseScopeSubmit, 100) || !p.InForce(PauseScopeSubmit, 100+max-1) {
		t.Fatal("expected the pause in force from its set height to set + MaxPauseDuration - 1")
	}
	if p.InForce(PauseScopeSubmit, 100+max) {
		t.Fatal("expected the pause to lapse at set + MaxPauseDuration")
	}
	if p.InForce(PauseScopeRelay, 100) {
		t.Fatal("expected the relay scope independent of the submit scope")
	}
	if got := p.EndHeight(PauseScopeSubmit); got != 100+max {
		t.Fatalf("EndHeight while set: got %d want %d", got, 100+max)
	}
	if got := p.EndHeight(PauseScopeRelay); got != 0 {
		t.Fatalf("EndHeight of a never-set scope: got %d want 0", got)
	}

	lifted := &PauseState{RelayHeight: 150}
	if lifted.InForce(PauseScopeRelay, 150) {
		t.Fatal("expected a lifted pause not in force")
	}
	if got := lifted.EndHeight(PauseScopeRelay); got != 150 {
		t.Fatalf("EndHeight once lifted: got %d want 150", got)
	}
}

func TestPauseState_RoundTripHeights(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	in := &PauseState{SubmitPaused: true, RelayPaused: false, SubmitHeight: 11, RelayHeight: 22}
	if err := in.SaveDomain(memDb, 4); err != nil {
		t.Fatal(err)
	}
	got, err := GetDomainPauseState(memDb, 4)
	if err != nil {
		t.Fatal(err)
	}
	if *got != *in {
		t.Fatalf("got %+v want %+v", got, in)
	}
	if err := in.SaveGlobal(memDb); err != nil {
		t.Fatal(err)
	}
	gotGlobal, err := GetGlobalPauseState(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if *gotGlobal != *in {
		t.Fatalf("got %+v want %+v", gotGlobal, in)
	}
}

func TestIsPaused_LapseWithoutCall(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	max := constants.MaxPauseDuration
	if err := (&PauseState{SubmitPaused: true, SubmitHeight: 5}).SaveDomain(memDb, 1); err != nil {
		t.Fatal(err)
	}
	if err := (&PauseState{RelayPaused: true, RelayHeight: 5}).SaveGlobal(memDb); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		height                     uint64
		submit, relay, relayGlobal bool
	}{
		{5 + max - 1, true, true, true},
		{5 + max, false, false, false},
	} {
		if got, err := IsSubmitPaused(memDb, 1, tc.height); err != nil || got != tc.submit {
			t.Fatalf("IsSubmitPaused at %d: got %v err %v", tc.height, got, err)
		}
		if got, err := IsRelayPaused(memDb, 1, tc.height); err != nil || got != tc.relay {
			t.Fatalf("IsRelayPaused at %d: got %v err %v", tc.height, got, err)
		}
		if got, err := IsRelayPausedGlobally(memDb, tc.height); err != nil || got != tc.relayGlobal {
			t.Fatalf("IsRelayPausedGlobally at %d: got %v err %v", tc.height, got, err)
		}
	}
	if got, err := IsRelayPausedGlobally(memDb, 5); err != nil || !got {
		t.Fatalf("expected the global relay pause in force, got %v err %v", got, err)
	}
	// a domain relay pause never counts as global
	if err := (&PauseState{}).SaveGlobal(memDb); err != nil {
		t.Fatal(err)
	}
	if err := (&PauseState{RelayPaused: true, RelayHeight: 5}).SaveDomain(memDb, 1); err != nil {
		t.Fatal(err)
	}
	if got, err := IsRelayPausedGlobally(memDb, 6); err != nil || got {
		t.Fatalf("expected a domain relay pause not to count as global, got %v err %v", got, err)
	}
}

func TestBacklogSince(t *testing.T) {
	max := constants.MaxPauseDuration
	record := &DomainRecord{BacklogSinceHeight: 10}
	none := &PauseState{}

	if got := BacklogSince(&DomainRecord{}, &PauseState{SubmitHeight: 3}, none, 1000); got != 0 {
		t.Fatalf("no backlog: got %d want 0", got)
	}
	if got := BacklogSince(record, none, none, 1000); got != 10 {
		t.Fatalf("no pause: got %d want 10", got)
	}

	inForce := &PauseState{SubmitPaused: true, SubmitHeight: 20}
	if got := BacklogSince(record, inForce, none, 20+max-1); got != 10 {
		t.Fatalf("pause in force is ignored: got %d want 10", got)
	}
	if got := BacklogSince(record, inForce, none, 20+max); got != 20+max {
		t.Fatalf("lapsed global pause: got %d want %d", got, 20+max)
	}
	lifted := &PauseState{SubmitHeight: 30}
	if got := BacklogSince(record, none, lifted, 30); got != 30 {
		t.Fatalf("lifted domain pause: got %d want 30", got)
	}
	if got := BacklogSince(record, lifted, inForce, 20+max); got != 20+max {
		t.Fatalf("latest end height wins: got %d want %d", got, 20+max)
	}
	relayOnly := &PauseState{RelayHeight: 40}
	if got := BacklogSince(record, relayOnly, relayOnly, 1000); got != 10 {
		t.Fatalf("relay scope is ignored: got %d want 10", got)
	}
	late := &DomainRecord{BacklogSinceHeight: 500}
	if got := BacklogSince(late, lifted, none, 1000); got != 500 {
		t.Fatalf("a backlog that starts after the pause ended keeps its height: got %d want 500", got)
	}
}

func TestSettlementChallenge_RoundTripAndWindow(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	if _, err := GetSettlementChallenge(memDb, "SetDomainConfig/1"); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent, got %v", err)
	}
	in := &SettlementChallenge{Scope: "SetDomainConfig/1", ParamsHash: hashFromByte(7), StartHeight: 100, Delay: 30}
	other := &SettlementChallenge{Scope: "SetDomainConfig/2", ParamsHash: hashFromByte(8), StartHeight: 5, Delay: 6}
	for _, c := range []*SettlementChallenge{in, other} {
		if err := c.Save(memDb); err != nil {
			t.Fatal(err)
		}
	}
	got, err := GetSettlementChallenge(memDb, in.Scope)
	if err != nil {
		t.Fatal(err)
	}
	if *got != *in {
		t.Fatalf("got %+v want %+v", got, in)
	}
	all, err := GetSettlementChallenges(memDb)
	if err != nil || len(all) != 2 {
		t.Fatalf("expected two challenges, got %d err %v", len(all), err)
	}

	timing := ComputeChallengeTiming(got, &PauseState{}, nil, 0)
	if timing.DueHeight != 130 {
		t.Fatalf("DueHeight: got %d want 130", timing.DueHeight)
	}
	if want := 130 + constants.ChallengeValidityWindow + 1; timing.ExpiresAtHeight != want {
		t.Fatalf("ExpiresAtHeight: got %d want %d", timing.ExpiresAtHeight, want)
	}
	if !timing.IsPending(timing.ExpiresAtHeight-1) || timing.IsPending(timing.ExpiresAtHeight) {
		t.Fatal("expected the challenge pending below ExpiresAtHeight only")
	}

	if err := in.Delete(memDb); err != nil {
		t.Fatal(err)
	}
	if _, err := GetSettlementChallenge(memDb, in.Scope); err != constants.ErrDataNonExistent {
		t.Fatalf("expected ErrDataNonExistent after delete, got %v", err)
	}
	if all, err := GetSettlementChallenges(memDb); err != nil || len(all) != 1 || all[0].Scope != other.Scope {
		t.Fatalf("expected only the other challenge, got %v err %v", all, err)
	}
}

func TestSettlementABI_NoRemovedEntries(t *testing.T) {
	removed := func(name string) bool {
		name = strings.ToLower(name)
		return strings.Contains(name, "escapehatch") || strings.Contains(name, "minexecutors")
	}
	for name, method := range ABISettlement.Methods {
		if removed(name) {
			t.Fatalf("method %s must not exist", name)
		}
		for _, in := range method.Inputs {
			if removed(in.Name) {
				t.Fatalf("method %s must not take %s", name, in.Name)
			}
		}
	}
	for name, variable := range ABISettlement.Variables {
		if removed(name) {
			t.Fatalf("variable %s must not exist", name)
		}
		for _, in := range variable.Inputs {
			if removed(in.Name) {
				t.Fatalf("variable %s must not hold %s", name, in.Name)
			}
		}
	}
}

func TestComputeChallengeTiming(t *testing.T) {
	saved := constants.MaxPauseDuration
	constants.MaxPauseDuration = 30
	t.Cleanup(func() { constants.MaxPauseDuration = saved })
	W := constants.ChallengeValidityWindow
	c := &SettlementChallenge{Scope: "SetDomainConfig/1", StartHeight: 100, Delay: 10}

	cases := []struct {
		name   string
		global PauseState
		domain *PauseState
		height uint64
		due    uint64
		paused bool
	}{
		{"no pause", PauseState{}, &PauseState{}, 100, 110, false},
		{"submit pause in force", PauseState{}, &PauseState{SubmitPaused: true, SubmitHeight: 102}, 110, 142, true},
		{"submit pause lapsed", PauseState{}, &PauseState{SubmitPaused: true, SubmitHeight: 102}, 132, 142, false},
		{"submit pause lifted", PauseState{}, &PauseState{SubmitHeight: 106}, 106, 116, false},
		{"relay pause", PauseState{}, &PauseState{RelayPaused: true, RelayHeight: 102}, 110, 142, true},
		{"global pause", PauseState{SubmitPaused: true, SubmitHeight: 102}, &PauseState{}, 110, 142, true},
		{"latest end wins", PauseState{SubmitPaused: true, SubmitHeight: 107}, &PauseState{SubmitPaused: true, SubmitHeight: 102}, 110, 147, true},
		{"later end on the domain record wins", PauseState{SubmitPaused: true, SubmitHeight: 90}, &PauseState{RelayPaused: true, RelayHeight: 105}, 110, 145, true},
		{"pause ended at the start", PauseState{}, &PauseState{SubmitHeight: 100}, 100, 110, false},
		{"pause ended before the start", PauseState{}, &PauseState{SubmitHeight: 90}, 100, 110, false},
		{"no domain record", PauseState{}, nil, 110, 110, false},
	}
	for _, tc := range cases {
		got := ComputeChallengeTiming(c, &tc.global, tc.domain, tc.height)
		if got.DueHeight != tc.due || got.Paused != tc.paused || got.ExpiresAtHeight != tc.due+W+1 {
			t.Errorf("%s: got %+v want due %d paused %v", tc.name, got, tc.due, tc.paused)
		}
	}

	network := &SettlementChallenge{Scope: "SetPeripheryConfig", StartHeight: 100, Delay: 10}
	if got := ComputeChallengeTiming(network, &PauseState{}, nil, 110); got.DueHeight != 110 {
		t.Errorf("network-wide: got %+v", got)
	}
	if id, ok := ChallengeDomainId("SetAssetConfig/7/abc"); !ok || id != 7 {
		t.Errorf("asset scope: got %d %v", id, ok)
	}
	if _, ok := ChallengeDomainId("SetPeripheryConfig"); ok {
		t.Error("network scope must have no domain")
	}
}

func TestPeakMaxOutboxPerExecution(t *testing.T) {
	store := db.DisableNotFound(db.NewMemDB())
	if _, err := GetPeakMaxOutboxPerExecution(store, 1); err != constants.ErrDataNonExistent {
		t.Fatalf("unset peak: got %v want ErrDataNonExistent", err)
	}
	for _, c := range []struct{ raise, want uint16 }{{8, 8}, {5, 8}, {8, 8}, {40, 40}, {0, 40}} {
		if err := RaisePeakMaxOutboxPerExecution(store, 1, c.raise); err != nil {
			t.Fatal(err)
		}
		if got, err := GetPeakMaxOutboxPerExecution(store, 1); err != nil || got != c.want {
			t.Fatalf("after raising to %d: got %d, %v want %d", c.raise, got, err, c.want)
		}
	}
	if _, err := GetPeakMaxOutboxPerExecution(store, 2); err != constants.ErrDataNonExistent {
		t.Fatalf("other domain: got %v want ErrDataNonExistent", err)
	}
	raw, err := store.Get(getPeakMaxOutboxKey(1))
	if err != nil || hex.EncodeToString(raw) != "0028" {
		t.Fatalf("stored bytes %x, %v want 0028", raw, err)
	}
	for _, bad := range [][]byte{{1}, {0, 0, 1}} {
		if err := store.Put(getPeakMaxOutboxKey(3), bad); err != nil {
			t.Fatal(err)
		}
		if _, err := GetPeakMaxOutboxPerExecution(store, 3); err == nil || err == constants.ErrDataNonExistent {
			t.Fatalf("%d stored bytes: got %v want a length error", len(bad), err)
		}
	}
}

func TestCheckU256(t *testing.T) {
	limit := new(big.Int).Lsh(big.NewInt(1), 256)
	max := new(big.Int).Sub(limit, big.NewInt(1))
	for _, c := range []struct {
		name   string
		values []*big.Int
		ok     bool
	}{
		{"none", nil, true},
		{"zero", []*big.Int{big.NewInt(0)}, true},
		{"2^256 - 1", []*big.Int{max}, true},
		{"2^256", []*big.Int{limit}, false},
		{"negative", []*big.Int{big.NewInt(-1)}, false},
		{"nil", []*big.Int{nil}, false},
		{"valid then wide", []*big.Int{big.NewInt(1), limit}, false},
	} {
		err := checkU256(c.values...)
		if c.ok && err != nil || !c.ok && err != constants.ErrSettlementValueOutOfRange {
			t.Errorf("%s: got %v", c.name, err)
		}
	}
}

// snapshotOf lists every stored key and value of store.
func snapshotOf(t *testing.T, store db.DB) string {
	t.Helper()
	iterator := store.NewIterator(nil)
	defer iterator.Release()
	var out strings.Builder
	for iterator.Next() {
		out.WriteString(hex.EncodeToString(iterator.Key()) + "=" + hex.EncodeToString(iterator.Value()) + "\n")
	}
	if iterator.Error() != nil {
		t.Fatal(iterator.Error())
	}
	return out.String()
}

func TestSave_BigIntegersStayBelow2To256(t *testing.T) {
	limit := new(big.Int).Lsh(big.NewInt(1), 256)
	max := new(big.Int).Sub(limit, big.NewInt(1))
	h := hashFromByte(0x11)
	a := addressFromByte(0x22)

	for _, c := range []struct {
		name string
		save func(store db.DB, v *big.Int) error
		read func(store db.DB) error
		// nilSaves is true for a Save that turns a nil value into zero.
		nilSaves bool
	}{
		{"ConservationCounters",
			func(s db.DB, v *big.Int) error {
				return (&ConservationCounters{DomainId: 1, AssetId: h, TotalDeposited: v, PendingWithdrawalReserve: big.NewInt(1), TotalReleased: big.NewInt(1)}).Save(s)
			},
			func(s db.DB) error { _, err := GetConservationCounters(s, 1, h); return err }, false},
		{"CumulativeDepositTotal",
			func(s db.DB, v *big.Int) error {
				return (&CumulativeDepositTotal{DomainId: 1, AssetId: h, CumulativeDeposited: big.NewInt(1), CumulativeCredited: v}).Save(s)
			},
			func(s db.DB) error { _, err := GetCumulativeDepositTotal(s, 1, h); return err }, false},
		{"ReleaseQueueEntry",
			func(s db.DB, v *big.Int) error {
				return (&ReleaseQueueEntry{ReleaseQueueEntryKey: ReleaseQueueEntryKey{DomainId: 1, RegistrationIndex: 2}, Recipient: a, AssetId: h, Amount: v, OutboxId: h}).Save(s)
			},
			func(s db.DB) error { _, err := GetReleaseQueueEntry(s, 1, 2); return err }, false},
		{"BatchWithdrawalTotal",
			func(s db.DB, v *big.Int) error {
				return (&BatchWithdrawalTotal{DomainId: 1, BatchId: 2, AssetId: h, ContractAmount: big.NewInt(1), RefundAmount: v}).Save(s)
			},
			func(s db.DB) error { _, err := GetBatchWithdrawalTotal(s, 1, 2, h); return err }, false},
		{"PeripheryConfig",
			func(s db.DB, v *big.Int) error {
				return (&PeripheryConfig{ZnnPerByteOfPayload: big.NewInt(1), ZnnPerByteOfState: v, FallbackDelay: 60}).Save(s)
			},
			func(s db.DB) error { _, err := GetPeripheryConfig(s); return err }, false},
		{"PendingFee",
			func(s db.DB, v *big.Int) error {
				return (&PendingFee{Epoch: 3, PillarName: "pillar", Amount: v}).Save(s)
			},
			func(s db.DB) error { _, err := GetPendingFee(s, 3, "pillar"); return err }, false},
		{"FeeCounters",
			func(s db.DB, v *big.Int) error {
				one := big.NewInt(1)
				return (&FeeCounters{TotalFeesCollected: one, TotalFeesBurned: one, TotalFeesCredited: one, TotalRewardsCollected: one, TotalFeesAccrued: v}).Save(s)
			},
			func(s db.DB) error { _, err := GetFeeCounters(s); return err }, false},
		{"AssetConfig",
			func(s db.DB, v *big.Int) error {
				return (&AssetConfig{DomainId: 1, AssetId: h, MaxBatchWithdrawal: v}).Save(s)
			},
			func(s db.DB) error { _, err := GetAssetConfig(s, 1, h); return err }, false},
		{"AssetRegistryEntry",
			func(s db.DB, v *big.Int) error {
				one := big.NewInt(1)
				return (&AssetRegistryEntry{DomainId: 1, AssetId: h, ProvenForeignLocks: one, MintedSupply: one, BurnedSupply: one, AuthorizedForeignRelease: v}).Save(s)
			},
			func(s db.DB) error { _, err := GetAssetRegistryEntry(s, 1, h); return err }, false},
		{"BatchEntry",
			func(s db.DB, v *big.Int) error {
				return (&BatchEntry{BatchEntryKey: BatchEntryKey{DomainId: 1, BatchId: 2}, FeeTotal: v}).Save(s)
			},
			func(s db.DB) error { _, err := GetBatchEntry(s, 1, 2); return err }, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := db.DisableNotFound(db.NewMemDB())
			if err := c.save(store, big.NewInt(5)); err != nil {
				t.Fatal(err)
			}
			before := snapshotOf(t, store)
			if err := c.save(store, limit); err != constants.ErrSettlementValueOutOfRange {
				t.Fatalf("2^256: got %v", err)
			}
			if !c.nilSaves {
				if err := c.save(store, nil); err != constants.ErrSettlementValueOutOfRange {
					t.Fatalf("nil: got %v", err)
				}
			}
			if snapshotOf(t, store) != before {
				t.Fatal("a rejected save changed storage")
			}
			if err := c.read(store); err != nil {
				t.Fatalf("earlier value unreadable: %v", err)
			}
			if err := c.save(store, max); err != nil {
				t.Fatalf("2^256 - 1: %v", err)
			}
			if err := c.read(store); err != nil {
				t.Fatalf("2^256 - 1 unreadable: %v", err)
			}
		})
	}
}

// wordAt returns the 32-byte word i of data.
func wordAt(data []byte, i int) []byte { return data[i*32 : (i+1)*32] }

// paddingIndex returns the index of the first padding byte after the
// dynamic value whose offset sits in word i of data.
func paddingIndex(data []byte, i int) int {
	offset := int(binary.BigEndian.Uint64(wordAt(data, i)[24:]))
	length := int(binary.BigEndian.Uint64(data[offset+24 : offset+32]))
	return offset + 32 + length
}

func TestUnpackVariable_RejectsNonCanonicalValues(t *testing.T) {
	h := hashFromByte(0x11)
	a := addressFromByte(0x22)
	type mutation struct {
		name string
		edit func(data []byte) []byte
	}
	trailing := mutation{"trailing byte", func(d []byte) []byte { return append(d, 0) }}
	highByte := func(word int) mutation {
		return mutation{"non-zero high byte of word " + string(rune('0'+word)), func(d []byte) []byte { d[word*32] = 1; return d }}
	}
	padding := func(word int) mutation {
		return mutation{"non-zero padding of word " + string(rune('0'+word)), func(d []byte) []byte { d[paddingIndex(d, word)] = 1; return d }}
	}
	offset := func(word int) mutation {
		return mutation{"shifted offset of word " + string(rune('0'+word)), func(d []byte) []byte {
			// Move the dynamic section 32 bytes further and point at it.
			start := int(binary.BigEndian.Uint64(wordAt(d, word)[24:]))
			out := append(append(append([]byte{}, d[:start]...), make([]byte, 32)...), d[start:]...)
			binary.BigEndian.PutUint64(wordAt(out, word)[24:], uint64(start+32))
			return out
		}}
	}

	for _, c := range []struct {
		name      string
		save      func(store db.DB) error
		key       []byte
		read      func(store db.DB) error
		mutations []mutation
	}{
		{"DomainRecord",
			func(s db.DB) error {
				return (&DomainRecord{DomainRecordKey: DomainRecordKey{DomainId: 1}, StfSpecHash: h, GenesisStateRoot: h, RuntimeConfig: []byte{1, 2, 3}, ProfileConfig: []byte{}, ChainBinding: []byte{}, BacklogSinceHeight: 4}).Save(s)
			},
			(&DomainRecordKey{DomainId: 1}).Key(),
			func(s db.DB) error { _, err := GetDomainRecord(s, 1); return err },
			[]mutation{trailing, highByte(0), highByte(13), padding(4), offset(4)}},
		{"PauseState",
			func(s db.DB) error {
				return (&PauseState{SubmitPaused: true, SubmitHeight: 5}).SaveGlobal(s)
			},
			GlobalPauseStateKey(),
			func(s db.DB) error { _, err := GetGlobalPauseState(s); return err },
			[]mutation{trailing, highByte(2)}},
		{"ConservationCounters",
			func(s db.DB) error {
				return (&ConservationCounters{DomainId: 1, AssetId: h, TotalDeposited: big.NewInt(3), PendingWithdrawalReserve: big.NewInt(1), TotalReleased: big.NewInt(1)}).Save(s)
			},
			getConservationCountersKey(1, h),
			func(s db.DB) error { _, err := GetConservationCounters(s, 1, h); return err },
			[]mutation{trailing}},
		{"SettlementChallenge",
			func(s db.DB) error {
				return (&SettlementChallenge{Scope: "scope", ParamsHash: h, StartHeight: 9, Delay: 3}).Save(s)
			},
			settlementChallengeKey("scope"),
			func(s db.DB) error { _, err := GetSettlementChallenge(s, "scope"); return err },
			[]mutation{trailing, highByte(2), highByte(3), padding(0), offset(0)}},
		{"ChunkedInputRecord",
			func(s db.DB) error {
				return (&ChunkedInputRecord{ChunkedInputRecordKey: ChunkedInputRecordKey{DomainId: 1, Caller: a, PayloadHash: h}, TargetContract: h, PlasmaLimit: 1, TotalSize: 2, ChunkCount: 3, StartHeight: 4, ReceivedCount: 5}).Save(s)
			},
			(&ChunkedInputRecordKey{DomainId: 1, Caller: a, PayloadHash: h}).Key(),
			func(s db.DB) error { _, err := GetChunkedInputRecord(s, 1, a, h); return err },
			[]mutation{trailing, highByte(1), highByte(3), highByte(5)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := db.DisableNotFound(db.NewMemDB())
			if err := c.save(store); err != nil {
				t.Fatal(err)
			}
			valid, err := store.Get(c.key)
			if err != nil || len(valid) == 0 {
				t.Fatalf("stored value: %x, %v", valid, err)
			}
			if err := c.read(store); err != nil {
				t.Fatalf("valid value: %v", err)
			}
			for _, m := range c.mutations {
				altered := m.edit(append([]byte{}, valid...))
				if err := store.Put(c.key, altered); err != nil {
					t.Fatal(err)
				}
				if err := c.read(store); err == nil {
					t.Errorf("%s: read succeeded", m.name)
				}
			}
		})
	}
}

func TestKeyDecoders_RejectShortKeys(t *testing.T) {
	h := hashFromByte(0x11)
	a := addressFromByte(0x22)
	store := db.DisableNotFound(db.NewMemDB())
	if err := (&DomainRecord{DomainRecordKey: DomainRecordKey{DomainId: 1}, StfSpecHash: h, GenesisStateRoot: h, RuntimeConfig: []byte{}, ProfileConfig: []byte{}, ChainBinding: []byte{}}).Save(store); err != nil {
		t.Fatal(err)
	}
	record, err := store.Get((&DomainRecordKey{DomainId: 1}).Key())
	if err != nil {
		t.Fatal(err)
	}
	if err := (&BatchEntry{BatchEntryKey: BatchEntryKey{DomainId: 1, BatchId: 2}}).Save(store); err != nil {
		t.Fatal(err)
	}
	batch, err := store.Get((&BatchEntryKey{DomainId: 1, BatchId: 2}).Key())
	if err != nil {
		t.Fatal(err)
	}
	chunked := &ChunkedInputRecord{ChunkedInputRecordKey: ChunkedInputRecordKey{DomainId: 1, Caller: a, PayloadHash: h}, TargetContract: h}
	if err := chunked.Save(store); err != nil {
		t.Fatal(err)
	}
	chunkedData, err := store.Get(chunked.Key())
	if err != nil {
		t.Fatal(err)
	}
	if err := (&PendingFee{Epoch: 1, PillarName: "p", Amount: big.NewInt(1)}).Save(store); err != nil {
		t.Fatal(err)
	}
	fee, err := store.Get(getPendingFeeKey(1, "p"))
	if err != nil {
		t.Fatal(err)
	}
	if err := (&FeeEpoch{Epoch: 1, FinalityHeight: 2}).Save(store); err != nil {
		t.Fatal(err)
	}
	epoch, err := store.Get(getFeeEpochKey(1))
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name string
		err  func() error
	}{
		{"domain record", func() error {
			_, err := parseDomainRecord((&DomainRecordKey{DomainId: 1}).Key()[:4], record)
			return err
		}},
		{"batch entry", func() error {
			_, err := parseBatchEntry((&BatchEntryKey{DomainId: 1, BatchId: 2}).Key()[:12], batch)
			return err
		}},
		{"chunked-input record", func() error { _, err := parseChunkedInputRecord(chunked.Key()[:56], chunkedData); return err }},
		{"pending fee", func() error { _, err := parsePendingFee(getPendingFeeKey(1, "p")[:40], fee); return err }},
		{"fee epoch", func() error { _, err := parseFeeEpoch(getFeeEpochKey(1)[:8], epoch); return err }},
		{"domain pause state", func() error {
			short := db.DisableNotFound(db.NewMemDB())
			if err := (&PauseState{}).SaveDomain(short, 1); err != nil {
				t.Fatal(err)
			}
			data, err := short.Get(DomainPauseStateKey(1))
			if err != nil {
				t.Fatal(err)
			}
			if err := short.Put(DomainPauseStateKey(1)[:4], data); err != nil {
				t.Fatal(err)
			}
			if err := short.Delete(DomainPauseStateKey(1)); err != nil {
				t.Fatal(err)
			}
			_, err = GetDomainPauseStates(short)
			return err
		}},
	} {
		if err := c.err(); err == nil {
			t.Errorf("%s: a short key was accepted", c.name)
		}
	}
	if _, err := parseDomainRecord((&DomainRecordKey{DomainId: 1}).Key(), record); err != nil {
		t.Fatalf("a full key: %v", err)
	}
}

func TestGetRotationChangedHeight_StrictLength(t *testing.T) {
	store := db.DisableNotFound(db.NewMemDB())
	if height, err := GetRotationChangedHeight(store); err != nil || height != 0 {
		t.Fatalf("unset: %d, %v", height, err)
	}
	if err := SetRotationChangedHeight(store, 77); err != nil {
		t.Fatal(err)
	}
	if height, err := GetRotationChangedHeight(store); err != nil || height != 77 {
		t.Fatalf("set: %d, %v", height, err)
	}
	if err := store.Put(rotationChangedHeightKey, make([]byte, 7)); err != nil {
		t.Fatal(err)
	}
	if _, err := GetRotationChangedHeight(store); err == nil {
		t.Fatal("a 7-byte value was accepted")
	}
}

func TestGetChunkedInputRecordsByCallerPage(t *testing.T) {
	a := addressFromByte(0x22)
	other := addressFromByte(0x23)
	store := db.DisableNotFound(db.NewMemDB())
	for i := byte(1); i <= 3; i++ {
		for _, caller := range []types.Address{a, other} {
			record := &ChunkedInputRecord{ChunkedInputRecordKey: ChunkedInputRecordKey{DomainId: 1, Caller: caller, PayloadHash: hashFromByte(i)}, TargetContract: hashFromByte(9), ChunkCount: uint32(i)}
			if err := record.Save(store); err != nil {
				t.Fatal(err)
			}
		}
	}
	page := func(first, limit uint64) ([]*ChunkedInputRecord, uint64, error) {
		return GetChunkedInputRecordsByCallerPage(store, 1, a, first, limit)
	}
	list, count, err := page(0, 2)
	if err != nil || count != 3 || len(list) != 2 || list[0].PayloadHash != hashFromByte(1) || list[1].PayloadHash != hashFromByte(2) {
		t.Fatalf("page (0, 2): %v, %d, %v", list, count, err)
	}
	list, count, err = page(2, 5)
	if err != nil || count != 3 || len(list) != 1 || list[0].PayloadHash != hashFromByte(3) {
		t.Fatalf("page (2, 5): %v, %d, %v", list, count, err)
	}
	list, count, err = page(3, 2)
	if err != nil || count != 3 || len(list) != 0 {
		t.Fatalf("page past the end: %v, %d, %v", list, count, err)
	}
	list, count, err = page(0, 0)
	if err != nil || count != 3 || len(list) != 0 {
		t.Fatalf("page of no records: %v, %d, %v", list, count, err)
	}

	garbage := &ChunkedInputRecordKey{DomainId: 1, Caller: a, PayloadHash: hashFromByte(3)}
	if err := store.Put(garbage.Key(), []byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	list, count, err = page(0, 2)
	if err != nil || count != 3 || len(list) != 2 {
		t.Fatalf("a corrupt value outside the page: %v, %d, %v", list, count, err)
	}
	if _, _, err = page(2, 1); err == nil {
		t.Fatal("a corrupt value inside the page decoded")
	}
}
