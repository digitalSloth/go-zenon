package definition

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"strings"
	"testing"

	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/trie"
	"github.com/zenon-network/go-zenon/common/types"
)

type sdkVariable struct {
	Name   string        `json:"name"`
	Args   []interface{} `json:"args"`
	Inputs []string      `json:"types"`
	Data   string        `json:"data"`
}

type sdkProofEntry struct {
	Label  string `json:"label"`
	Key    string `json:"key"`
	Value  string `json:"value"`
	Proof  string `json:"proof"`
	Absent bool   `json:"absent"`
}

// TestDumpSettlementSdkStateFixture writes every Settlement variable packed
// with deterministic values, and a small state tree with inclusion and
// absence proofs over Settlement storage keys. It runs only when
// SETTLEMENT_SDK_STATE_FIXTURE_OUT names an output file.
func TestDumpSettlementSdkStateFixture(t *testing.T) {
	out := os.Getenv("SETTLEMENT_SDK_STATE_FIXTURE_OUT")
	if out == "" {
		t.Skip("SETTLEMENT_SDK_STATE_FIXTURE_OUT not set")
	}

	var entries []struct {
		Type   string `json:"type"`
		Name   string `json:"name"`
		Inputs []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"inputs"`
	}
	if err := json.NewDecoder(strings.NewReader(jsonSettlement)).Decode(&entries); err != nil {
		t.Fatal(err)
	}

	sample := func(typ string, i int) (interface{}, interface{}) {
		n := uint8(i + 3)
		switch typ {
		case "uint8":
			return n, uint64(n)
		case "uint16":
			return uint16(n), uint64(n)
		case "uint32":
			return uint32(n) + 1000, uint64(n) + 1000
		case "uint64":
			return uint64(n) + 1_000_000, uint64(n) + 1_000_000
		case "uint256":
			v := new(big.Int).Mul(big.NewInt(int64(n)), big.NewInt(1_000_000_000_000_000))
			return v, v.String()
		case "bool":
			return true, true
		case "string":
			return "pillar-" + string(rune('a'+i)), "pillar-" + string(rune('a'+i))
		case "hash":
			h := types.NewHash([]byte{n})
			return h, h.String()
		case "address":
			return types.ParseAddressPanic("z1qxemdeddedxplasmaxxxxxxxxxxxxxxxxsctrp"), "z1qxemdeddedxplasmaxxxxxxxxxxxxxxxxsctrp"
		case "bytes":
			b := []byte{n, n + 1, n + 2}
			return b, hex.EncodeToString(b)
		}
		t.Fatalf("unsupported type %s", typ)
		return nil, nil
	}

	var variables []sdkVariable
	packed := map[string][]byte{}
	for _, e := range entries {
		if e.Type != "variable" {
			continue
		}
		var args, expect []interface{}
		var typs []string
		for i, in := range e.Inputs {
			a, x := sample(in.Type, i)
			args = append(args, a)
			expect = append(expect, x)
			typs = append(typs, in.Name+":"+in.Type)
		}
		data, err := ABISettlement.PackVariable(e.Name, args...)
		if err != nil {
			t.Fatalf("%s: %v", e.Name, err)
		}
		packed[e.Name] = data
		variables = append(variables, sdkVariable{Name: e.Name, Args: expect, Inputs: typs, Data: hex.EncodeToString(data)})
	}

	treeKey := func(k []byte) []byte {
		return common.JoinBytes([]byte{0x03}, types.SettlementContract.Bytes(), []byte{0x04}, k)
	}
	challengeData, err := ABISettlement.PackVariable(settlementChallengeVariableName, "SetDomainConfig/3", types.NewHash([]byte("p")), uint64(77), uint64(6))
	if err != nil {
		t.Fatal(err)
	}
	type kv struct {
		label string
		key   []byte
		value []byte
	}
	state := []kv{
		{"domainRecord/3", treeKey(common.JoinBytes(domainRecordPrefix, uint32ToBytesBE(3))), packed[DomainRecordVariableName]},
		{"domainConfig/3", treeKey(common.JoinBytes(domainConfigPrefix, uint32ToBytesBE(3))), packed[domainConfigVariableName]},
		{"batchEntry/3/0", treeKey(common.JoinBytes(batchEntryPrefix, uint32ToBytesBE(3), uint64ToBytesBE(0))), packed[BatchEntryVariableName]},
		{"processedOutbox", treeKey(common.JoinBytes(processedOutboxPrefix, types.NewHash([]byte("o")).Bytes())), []byte{0x01}},
		{"settlementChallenge/SetDomainConfig/3", treeKey(settlementChallengeKey("SetDomainConfig/3")), challengeData},
		{"other", common.JoinBytes([]byte{0x03}, types.PlasmaContract.Bytes(), []byte{0x04}, []byte("x")), []byte("unrelated")},
	}
	var paths []trie.Path
	var values [][]byte
	for _, s := range state {
		paths = append(paths, trie.Path(types.NewHash(s.key)))
		values = append(values, s.value)
	}
	root, err := trie.RootOfLeaves(paths, values)
	if err != nil {
		t.Fatal(err)
	}

	var proofs []sdkProofEntry
	for i, s := range state {
		present, value, proof, err := trie.ProveByPath(paths, values, paths[i])
		if err != nil || !present {
			t.Fatalf("%s: present=%v err=%v", s.label, present, err)
		}
		proofs = append(proofs, sdkProofEntry{Label: s.label, Key: hex.EncodeToString(s.key), Value: hex.EncodeToString(value), Proof: hex.EncodeToString(proof)})
	}
	absentKey := treeKey(common.JoinBytes(domainRecordPrefix, uint32ToBytesBE(99)))
	present, _, proof, err := trie.ProveByPath(paths, values, trie.Path(types.NewHash(absentKey)))
	if err != nil || present {
		t.Fatalf("absent: present=%v err=%v", present, err)
	}
	proofs = append(proofs, sdkProofEntry{Label: "domainRecord/99", Key: hex.EncodeToString(absentKey), Proof: hex.EncodeToString(proof), Absent: true})

	const (
		domain       = uint32(3)
		u64Base      = uint64(1) << 32
		chunkIndex   = uint32(2)
		pillarName   = "pillar-a"
		challengeKey = "SetDomainConfig/3"
	)
	var (
		assetId        = types.NewHash([]byte("asset"))
		payloadHash    = types.NewHash([]byte("payload"))
		outboxId       = types.NewHash([]byte("outbox"))
		verifyingKeyId = types.NewHash([]byte("verifying-key"))
		caller         = types.ParseAddressPanic("z1qxemdeddedxplasmaxxxxxxxxxxxxxxxxsctrp")
		batchId        = u64Base + 5
		registration   = u64Base + 6
		epoch          = u64Base + 7
		startHeight    = u64Base + 8
		queueIndex     = u64Base + 9
		ordinal        = u64Base + 10
	)
	recordKey := ChunkedInputRecordKey{DomainId: domain, Caller: caller, PayloadHash: payloadHash}
	type sdkKey struct {
		Name string        `json:"name"`
		Args []interface{} `json:"args"`
		Key  string        `json:"key"`
	}
	mk := func(name string, key []byte, args ...interface{}) sdkKey {
		if args == nil {
			args = []interface{}{}
		}
		return sdkKey{Name: name, Args: args, Key: hex.EncodeToString(key)}
	}
	keys := []sdkKey{
		mk("domainRecord", (&DomainRecordKey{DomainId: domain}).Key(), domain),
		mk("batchEntry", (&BatchEntryKey{DomainId: domain, BatchId: batchId}).Key(), domain, batchId),
		mk("inputSequenceCursor", InputSequenceCursorKey(domain), domain),
		mk("receivedInputCounter", receivedInputCounterKey),
		mk("rotationChangedHeight", rotationChangedHeightKey),
		mk("cumulativeDepositTotal", getCumulativeDepositTotalKey(domain, assetId), domain, assetId.String()),
		mk("conservationCounters", getConservationCountersKey(domain, assetId), domain, assetId.String()),
		mk("releaseQueueEntry", (&ReleaseQueueEntryKey{DomainId: domain, RegistrationIndex: registration}).Key(), domain, registration),
		mk("releaseQueueMeta", ReleaseQueueMetaKey(domain), domain),
		mk("chunkedInputRecord", recordKey.Key(), domain, caller.String(), payloadHash.String()),
		mk("processedOutbox", ProcessedOutboxKey(outboxId), outboxId.String()),
		mk("executorSetMember", ExecutorSetMemberKey(pillarName), pillarName),
		mk("peripheryConfig", peripheryConfigKey),
		mk("assetRegistry", getAssetRegistryKey(domain, assetId), domain, assetId.String()),
		mk("messageState", getMessageStateKey(outboxId), outboxId.String()),
		mk("validityKeyRegistry", getValidityKeyRegistryKey(verifyingKeyId), verifyingKeyId.String()),
		mk("globalPauseState", GlobalPauseStateKey()),
		mk("domainPauseState", DomainPauseStateKey(domain), domain),
		mk("domainConfig", getDomainConfigKey(domain), domain),
		mk("assetConfig", AssetConfigKey(domain, assetId), domain, assetId.String()),
		mk("approvedDAModeSet", getApprovedDAModeSetKey(domain), domain),
		mk("domainCounter", domainCounterKey),
		mk("pendingFee", getPendingFeeKey(epoch, pillarName), epoch, pillarName),
		mk("feeEpoch", getFeeEpochKey(epoch), epoch),
		mk("feeCounters", feeCountersKey),
		mk("chunkedInputChunk", (&ChunkedInputChunkKey{ChunkedInputRecordKey: recordKey, StartHeight: startHeight, ChunkIndex: chunkIndex}).Key(),
			domain, caller.String(), payloadHash.String(), startHeight, chunkIndex),
		mk("chunkedInputStartQueueEntry", (&ChunkedInputStartQueueEntry{Index: queueIndex}).key(), queueIndex),
		mk("chunkedInputStartQueueMeta", chunkedInputStartQueueMetaKey),
		mk("domainInputCounter", DomainInputCounterKey(domain), domain),
		mk("domainInputOrdinal", DomainInputOrdinalKey(domain, ordinal), domain, ordinal),
		mk("releaseRateLimit", getReleaseRateLimitKey(domain), domain),
		mk("batchWithdrawalTotal", getBatchWithdrawalTotalKey(domain, batchId, assetId), domain, batchId, assetId.String()),
		mk("inputChainHead", InputChainHeadKey(domain), domain),
		mk("settlementChallenge", settlementChallengeKey(challengeKey), challengeKey),
		mk("peakMaxOutbox", getPeakMaxOutboxKey(domain), domain),
		mk("lastInputMomentum", LastInputMomentumKey(domain), domain),
	}

	raw, err := json.MarshalIndent(map[string]interface{}{
		"variables": variables,
		"root":      root.String(),
		"proofs":    proofs,
		"keys":      keys,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
