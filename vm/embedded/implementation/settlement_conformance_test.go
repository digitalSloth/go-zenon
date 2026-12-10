package implementation

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"testing"

	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
)

// skippedConformanceStructures lists the structures of the suite that
// Settlement neither builds nor decodes, each with the reason.
var skippedConformanceStructures = map[string]string{
	"ExecutionResult":   "the executor's runtime produces execution results; Settlement never decodes one",
	"BundleInputRecord": "bundles are DA payloads the executor builds and the gateway replays; Settlement holds only their DAHash",
	"ContractMetadata":  "the executor's deployer decodes contract metadata; Settlement carries it as opaque payload bytes",
	"DeployerCall":      "the executor's deployer decodes deployer calls; Settlement carries them as opaque payload bytes",
	"PublicOutputs":     "no go-zenon code builds or reads public outputs",
}

type conformanceRuntimeConfig struct {
	MaxCallPayload        uint32 `json:"max_call_payload"`
	MaxChunkedPayload     uint32 `json:"max_chunked_payload"`
	MaxEventDataSize      uint32 `json:"max_event_data_size"`
	MaxEventsPerExecution uint16 `json:"max_events_per_execution"`
	MaxExecutionResult    uint32 `json:"max_execution_result"`
	MaxInputGas           uint64 `json:"max_input_gas"`
	MaxOutboxPerExecution uint16 `json:"max_outbox_per_execution"`
	MaxReturnData         uint32 `json:"max_return_data"`
	MaxStateValueSize     uint32 `json:"max_state_value_size"`
	MaxTopicsPerEvent     uint8  `json:"max_topics_per_event"`
	StorageFees           uint8  `json:"storage_fees"`
}

func (c conformanceRuntimeConfig) definition() *definition.RuntimeConfig {
	return &definition.RuntimeConfig{
		MaxCallPayload:        c.MaxCallPayload,
		MaxInputGas:           c.MaxInputGas,
		MaxReturnData:         c.MaxReturnData,
		MaxExecutionResult:    c.MaxExecutionResult,
		MaxStateValueSize:     c.MaxStateValueSize,
		MaxEventsPerExecution: c.MaxEventsPerExecution,
		MaxEventDataSize:      c.MaxEventDataSize,
		MaxTopicsPerEvent:     c.MaxTopicsPerEvent,
		MaxOutboxPerExecution: c.MaxOutboxPerExecution,
		MaxChunkedPayload:     c.MaxChunkedPayload,
		StorageFees:           c.StorageFees,
	}
}

type conformanceEnvelope struct {
	Id           string `json:"id"`
	Structure    string `json:"structure"`
	Expect       string `json:"expect"`
	RejectReason string `json:"reject_reason"`
}

type conformanceSuite struct {
	RuntimeConfigs map[string]conformanceRuntimeConfig `json:"runtime_configs"`
	Vectors        []json.RawMessage                   `json:"vectors"`
}

// conformanceHash decodes a 32-byte hex string.
func conformanceHash(t *testing.T, s string) types.Hash {
	t.Helper()
	b := mustHex(t, s)
	if len(b) != types.HashSize {
		t.Fatalf("expected 32 bytes, got %d in %q", len(b), s)
	}
	return types.BytesToHashPanic(b)
}

// conformanceAddress decodes a 20-byte hex string without the address
// prefix rules of types.BytesToAddress.
func conformanceAddress(t *testing.T, s string) types.Address {
	t.Helper()
	b := mustHex(t, s)
	if len(b) != types.AddressSize {
		t.Fatalf("expected 20 bytes, got %d in %q", len(b), s)
	}
	var a types.Address
	copy(a[:], b)
	return a
}

func conformanceAmount(t *testing.T, s string) *big.Int {
	t.Helper()
	v, ok := new(big.Int).SetString(s, 10)
	if !ok {
		t.Fatalf("invalid decimal amount %q", s)
	}
	return v
}

func expectConformanceEqual(t *testing.T, label string, got, want interface{}) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%s: got %v want %v", label, got, want)
	}
}

func TestSerializationConformance(t *testing.T) {
	raw, err := os.ReadFile("../definition/testdata/serialization-conformance-v1.json")
	common.FailIfErr(t, err)
	var suite conformanceSuite
	common.FailIfErr(t, json.Unmarshal(raw, &suite))
	if len(suite.Vectors) == 0 {
		t.Fatal("the suite holds no vectors")
	}

	for _, rawVector := range suite.Vectors {
		var env conformanceEnvelope
		common.FailIfErr(t, json.Unmarshal(rawVector, &env))
		t.Run(env.Id, func(t *testing.T) {
			if env.Expect != "accept" && env.Expect != "reject" {
				t.Fatalf("%s: unknown expect %q", env.Id, env.Expect)
			}
			if reason, ok := skippedConformanceStructures[env.Structure]; ok {
				t.Skip(reason)
			}
			c := &conformanceVector{env: env, raw: rawVector, configs: suite.RuntimeConfigs}
			switch env.Structure {
			case "BatchCommitment":
				c.batchCommitment(t)
			case "OutboxMessage":
				c.outboxMessage(t)
			case "RuntimeConfig":
				c.runtimeConfig(t)
			case "MerkleProof":
				c.merkleProof(t)
			case "AssetID":
				c.assetId(t)
			case "Input":
				c.input(t)
			case "InputRecord", "InputChain":
				c.inputRecords(t)
			default:
				t.Fatalf("%s: unknown structure %q", env.Id, env.Structure)
			}
		})
	}
}

type conformanceVector struct {
	env     conformanceEnvelope
	raw     json.RawMessage
	configs map[string]conformanceRuntimeConfig
}

func (c *conformanceVector) decode(t *testing.T, shape interface{}) {
	t.Helper()
	common.FailIfErr(t, json.Unmarshal(c.raw, shape))
}

func (c *conformanceVector) unknownReason(t *testing.T, caseName, reason string) {
	t.Helper()
	t.Fatalf("%s: case %q has unknown reject_reason %q", c.env.Id, caseName, reason)
}

// conformanceRejectCase is one rejected encoding. A reject vector
// carries it either as a `rejected` list entry or in its own fields.
type conformanceRejectCase struct {
	Case         string `json:"case"`
	EncodedHex   string `json:"encoded_hex"`
	ElementHex   string `json:"element_hex"`
	ProofHex     string `json:"proof_hex"`
	Root         string `json:"root"`
	RejectReason string `json:"reject_reason"`
}

// rejectCases returns the vector's `rejected` entries, each named by
// its case or its index, or the one case the vector itself carries
// with the vector's reject_reason.
func (c *conformanceVector) rejectCases(t *testing.T) []conformanceRejectCase {
	t.Helper()
	var v struct {
		conformanceRejectCase
		Rejected []conformanceRejectCase `json:"rejected"`
	}
	c.decode(t, &v)
	if len(v.Rejected) == 0 {
		single := v.conformanceRejectCase
		single.Case, single.RejectReason = c.env.RejectReason, c.env.RejectReason
		return []conformanceRejectCase{single}
	}
	for i := range v.Rejected {
		if v.Rejected[i].Case == "" {
			v.Rejected[i].Case = fmt.Sprint(i)
		}
	}
	return v.Rejected
}

// requireEntries fails a vector whose list of entries is empty, so a
// vector in an unknown shape cannot pass without a check.
func (c *conformanceVector) requireEntries(t *testing.T, name string, n int) {
	t.Helper()
	if n == 0 {
		t.Fatalf("%s: the vector has no %s to check", c.env.Id, name)
	}
}

func (c *conformanceVector) runtimeConfigNamed(t *testing.T, name string) conformanceRuntimeConfig {
	t.Helper()
	cfg, ok := c.configs[name]
	if !ok {
		t.Fatalf("%s: runtime_config %q is absent from the header", c.env.Id, name)
	}
	return cfg
}

// ============================================================================
// BatchCommitment
// ============================================================================

type conformanceFlowEntry struct {
	AssetIdHex      string `json:"asset_id_hex"`
	DepositCredit   string `json:"deposit_credit"`
	WithdrawalDebit string `json:"withdrawal_debit"`
}

type conformanceCommitment struct {
	EncodedHex       string `json:"encoded_hex"`
	TrailingBytesHex string `json:"trailing_bytes_hex"`
	Fields           *struct {
		DomainId      uint32 `json:"domain_id"`
		BatchId       uint64 `json:"batch_id"`
		ExecutorIdHex string `json:"executor_id_hex"`
	} `json:"fields"`
	AssetFlowSummary []conformanceFlowEntry `json:"asset_flow_summary"`
}

func (c *conformanceVector) batchCommitment(t *testing.T) {
	var v conformanceCommitment
	c.decode(t, &v)
	method := &SettlementSubmitBatchMethod{MethodName: definition.SettlementSubmitBatchMethodName}

	if c.env.Expect == "accept" {
		b := mustHex(t, v.EncodedHex)
		entry, executor, height, err := decodeBatchCommitment(b)
		common.FailIfErr(t, err)
		if height != 0 {
			t.Fatalf("expected wire height 0, got %d", height)
		}
		if v.Fields != nil {
			expectConformanceEqual(t, "domain_id", entry.DomainId, v.Fields.DomainId)
			expectConformanceEqual(t, "batch_id", entry.BatchId, v.Fields.BatchId)
			expectConformanceEqual(t, "executor_id_hex", executor, conformanceAddress(t, v.Fields.ExecutorIdHex))
		}
		if v.AssetFlowSummary != nil {
			entries, err := decodeAssetFlowSummary(entry.AssetFlowSummary)
			common.FailIfErr(t, err)
			expectConformanceEqual(t, "asset flow entries", len(entries), len(v.AssetFlowSummary))
			for i, want := range v.AssetFlowSummary {
				expectConformanceEqual(t, "asset id", entries[i].AssetId, conformanceHash(t, want.AssetIdHex))
				expectConformanceEqual(t, "deposit credit", entries[i].DepositCredit, conformanceAmount(t, want.DepositCredit))
				expectConformanceEqual(t, "withdrawal debit", entries[i].WithdrawalDebit, conformanceAmount(t, want.WithdrawalDebit))
			}
		}
		if v.TrailingBytesHex != "" {
			_, _, _, err := decodeBatchCommitment(mustHex(t, v.TrailingBytesHex))
			expectErr(t, "trailing bytes", err, constants.ErrForbiddenParam)
		}
		common.FailIfErr(t, method.ValidateSendBlock(submitBlock(t, method, executor, b)))
		return
	}

	cases := c.rejectCases(t)
	for _, rc := range cases {
		t.Run(rc.Case, func(t *testing.T) {
			b := mustHex(t, rc.EncodedHex)
			entry, executor, height, err := decodeBatchCommitment(b)
			switch rc.RejectReason {
			case "unknown_version", "non_empty_proof_data":
				expectErr(t, rc.RejectReason, err, constants.ErrForbiddenParam)
			case "not_sorted", "duplicate_key", "empty_asset_flow_entry", "limit_exceeded":
				expectErr(t, rc.RejectReason, err, constants.ErrSettlementInvalidAssetFlow)
			case "non_zero_submitted_at_height":
				common.FailIfErr(t, err)
				if height == 0 {
					t.Fatal("expected a non-zero wire height")
				}
				expectErr(t, rc.RejectReason, method.ValidateSendBlock(submitBlock(t, method, executor, b)), constants.ErrForbiddenParam)
			case "invalid_da_mode":
				common.FailIfErr(t, err)
				if entry.DaMode == 0 {
					t.Fatal("expected a non-zero DA mode")
				}
				rejectUnapprovedDaMode(t, entry)
			default:
				c.unknownReason(t, rc.Case, rc.RejectReason)
			}
		})
	}
}

// rejectUnapprovedDaMode rebases the decoded entry onto a domain with
// one admitted input, so every acceptBatch check before and after the
// approved-mode check passes. The call fails while the domain approves
// only mode 0 and succeeds once it also approves the entry's mode.
func rejectUnapprovedDaMode(t *testing.T, decoded *definition.BatchEntry) {
	t.Helper()
	rebased := func() *definition.BatchEntry {
		e := *decoded
		e.BatchId, e.FirstInputSeq, e.LastInputSeq = 0, 0, 0
		e.PreStateRoot = types.ZeroHash
		e.AssetFlowSummary = flowSummary()
		e.FeeTotal = new(big.Int)
		return &e
	}

	storage := batchStorage(t)
	admitN(t, storage, batchDomain, 1, 0)
	expectErr(t, "unapproved DA mode", acceptBatch(storage, submitHeight0, feeTestPillars(), batchExecutor, rebased()), constants.ErrForbiddenParam)

	approved := batchStorage(t)
	common.FailIfErr(t, (&definition.ApprovedDAModeSet{DomainId: batchDomain, Modes: []byte{0, decoded.DaMode}}).Save(approved))
	admitN(t, approved, batchDomain, 1, 0)
	common.FailIfErr(t, acceptBatch(approved, submitHeight0, feeTestPillars(), batchExecutor, rebased()))
}

// ============================================================================
// OutboxMessage
// ============================================================================

type conformanceOutboxFields struct {
	Kind              uint8  `json:"kind"`
	SourceContractHex string `json:"source_contract_hex"`
	InputIndex        uint64 `json:"input_index"`
	OutboxIndex       uint32 `json:"outbox_index"`
	AssetIdHex        string `json:"asset_id_hex"`
	Amount            string `json:"amount"`
	RecipientL1Hex    string `json:"recipient_l1_hex"`
	PayloadHex        string `json:"payload_hex"`
}

type conformanceOutbox struct {
	EncodedHex string                   `json:"encoded_hex"`
	Fields     *conformanceOutboxFields `json:"fields"`
}

func (c *conformanceVector) outboxMessage(t *testing.T) {
	var v conformanceOutbox
	c.decode(t, &v)

	if c.env.Expect == "accept" {
		m, err := decodeOutboxMessage(mustHex(t, v.EncodedHex))
		common.FailIfErr(t, err)
		f := v.Fields
		if f == nil {
			t.Fatalf("%s: an accept vector needs fields", c.env.Id)
		}
		expectConformanceEqual(t, "kind", m.Kind, f.Kind)
		expectConformanceEqual(t, "source_contract_hex", m.SourceContract, conformanceHash(t, f.SourceContractHex))
		expectConformanceEqual(t, "input_index", m.InputIndex, f.InputIndex)
		expectConformanceEqual(t, "outbox_index", m.OutboxIndex, f.OutboxIndex)
		expectConformanceEqual(t, "asset_id_hex", m.AssetId, conformanceHash(t, f.AssetIdHex))
		expectConformanceEqual(t, "amount", m.Amount, conformanceAmount(t, f.Amount))
		if f.RecipientL1Hex != "" {
			expectConformanceEqual(t, "recipient_l1_hex", m.Recipient, conformanceAddress(t, f.RecipientL1Hex))
		}
		if f.PayloadHex != "" {
			t.Fatalf("expected an empty payload, got %s", f.PayloadHex)
		}
		return
	}

	for _, r := range c.rejectCases(t) {
		name := r.Case
		t.Run(name, func(t *testing.T) {
			_, err := decodeOutboxMessage(mustHex(t, r.EncodedHex))
			switch r.RejectReason {
			case "non_empty_withdrawal_payload", "non_empty_burn_payload":
				expectErr(t, r.RejectReason, err, constants.ErrForbiddenParam)
			default:
				c.unknownReason(t, name, r.RejectReason)
			}
		})
	}
}

// ============================================================================
// RuntimeConfig
// ============================================================================

type conformanceRuntimeConfigVector struct {
	Configs []struct {
		EncodedHex           string `json:"encoded_hex"`
		RuntimeConfig        string `json:"runtime_config"`
		RuntimeConfigHashHex string `json:"runtime_config_hash_hex"`
	} `json:"configs"`
}

func (c *conformanceVector) runtimeConfig(t *testing.T) {
	var v conformanceRuntimeConfigVector
	c.decode(t, &v)

	if c.env.Expect == "accept" {
		c.requireEntries(t, "configs", len(v.Configs))
	}
	for _, cfg := range v.Configs {
		t.Run(cfg.RuntimeConfig, func(t *testing.T) {
			b := mustHex(t, cfg.EncodedHex)
			got, err := definition.DecodeRuntimeConfig(b)
			common.FailIfErr(t, err)
			expectConformanceEqual(t, "fields", *got, *c.runtimeConfigNamed(t, cfg.RuntimeConfig).definition())
			if !bytes.Equal(got.Encode(), b) {
				t.Fatalf("expected Encode to return %x, got %x", b, got.Encode())
			}
			common.FailIfErr(t, validateRuntimeConfig(b))
			expectConformanceEqual(t, "runtime_config_hash_hex", types.NewHash(b), conformanceHash(t, cfg.RuntimeConfigHashHex))
		})
	}
	if c.env.Expect == "accept" {
		return
	}
	for _, r := range c.rejectCases(t) {
		name := r.Case
		t.Run(name, func(t *testing.T) {
			b := mustHex(t, r.EncodedHex)
			switch r.RejectReason {
			case "unknown_version", "truncated", "trailing_bytes":
				_, err := definition.DecodeRuntimeConfig(b)
				expectErr(t, r.RejectReason, err, constants.ErrForbiddenParam)
			case "runtime_config_out_of_bounds":
				_, err := definition.DecodeRuntimeConfig(b)
				common.FailIfErr(t, err)
				expectErr(t, r.RejectReason, validateRuntimeConfig(b), constants.ErrForbiddenParam)
			default:
				c.unknownReason(t, name, r.RejectReason)
			}
		})
	}
}

// ============================================================================
// MerkleProof
// ============================================================================

type conformanceMerkle struct {
	ElementsHex     []string `json:"elements_hex"`
	ProofsHex       []string `json:"proofs_hex"`
	Root            string   `json:"root"`
	PrefixLength    int      `json:"prefix_length"`
	PrefixProofsHex []string `json:"prefix_proofs_hex"`
	PrefixRoot      string   `json:"prefix_root"`
}

func (c *conformanceVector) merkleProof(t *testing.T) {
	var v conformanceMerkle
	c.decode(t, &v)

	if c.env.Expect == "accept" {
		c.requireEntries(t, "elements_hex", len(v.ElementsHex))
		if len(v.ElementsHex) != len(v.ProofsHex) || v.PrefixLength > len(v.PrefixProofsHex) {
			t.Fatalf("%s: elements, proofs and prefix proofs differ in length", c.env.Id)
		}
		root := conformanceHash(t, v.Root)
		for i, e := range v.ElementsHex {
			got, err := outboxProofRoot(mustHex(t, e), mustHex(t, v.ProofsHex[i]))
			common.FailIfErr(t, err)
			expectConformanceEqual(t, fmt.Sprintf("root of element %d", i), got, root)
		}
		prefixRoot := conformanceHash(t, v.PrefixRoot)
		for i := 0; i < v.PrefixLength; i++ {
			got, err := outboxProofRoot(mustHex(t, v.ElementsHex[i]), mustHex(t, v.PrefixProofsHex[i]))
			common.FailIfErr(t, err)
			expectConformanceEqual(t, fmt.Sprintf("prefix root of element %d", i), got, prefixRoot)
		}
		return
	}

	for _, r := range c.rejectCases(t) {
		name := r.Case
		t.Run(name, func(t *testing.T) {
			got, err := outboxProofRoot(mustHex(t, r.ElementHex), mustHex(t, r.ProofHex))
			switch r.RejectReason {
			case "invalid_proof_side", "limit_exceeded", "trailing_bytes":
				expectErr(t, r.RejectReason, err, constants.ErrForbiddenParam)
			case "proof_mismatch":
				common.FailIfErr(t, err)
				if got == conformanceHash(t, r.Root) {
					t.Fatalf("expected a root other than %s", r.Root)
				}
			default:
				c.unknownReason(t, name, r.RejectReason)
			}
		})
	}
}

// ============================================================================
// AssetID
// ============================================================================

type conformanceAssetId struct {
	AssetIdHex         string   `json:"asset_id_hex"`
	ZtsBech32          string   `json:"zts_bech32"`
	ZtsHex             string   `json:"zts_hex"`
	RejectedAssetIdHex []string `json:"rejected_asset_ids_hex"`
}

func (c *conformanceVector) assetId(t *testing.T) {
	var v conformanceAssetId
	c.decode(t, &v)

	if c.env.Expect == "accept" {
		id := conformanceHash(t, v.AssetIdHex)
		zts, err := definition.ZTSFromAssetId(id)
		common.FailIfErr(t, err)
		expectConformanceEqual(t, "zts_bech32", zts, types.ParseZTSPanic(v.ZtsBech32))
		if !bytes.Equal(zts.Bytes(), mustHex(t, v.ZtsHex)) {
			t.Fatalf("expected ZTS bytes %s, got %x", v.ZtsHex, zts.Bytes())
		}
		expectConformanceEqual(t, "asset id", definition.AssetIdFromZTS(zts), id)
		return
	}

	if c.env.RejectReason != "invalid_asset_id" {
		c.unknownReason(t, "", c.env.RejectReason)
	}
	c.requireEntries(t, "rejected_asset_ids_hex", len(v.RejectedAssetIdHex))
	for i, h := range v.RejectedAssetIdHex {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			_, err := definition.ZTSFromAssetId(conformanceHash(t, h))
			expectErr(t, "asset id", err, constants.ErrForbiddenParam)
		})
	}
}

// ============================================================================
// Input
// ============================================================================

type conformanceInput struct {
	EncodedHex    string `json:"encoded_hex"`
	RuntimeConfig string `json:"runtime_config"`
	Inputs        []struct {
		EncodedHex string `json:"encoded_hex"`
		Kind       string `json:"kind"`
	} `json:"inputs"`
}

func (c *conformanceVector) input(t *testing.T) {
	var v conformanceInput
	c.decode(t, &v)

	if c.env.Expect == "accept" {
		c.requireEntries(t, "inputs", len(v.Inputs))
		for i, in := range v.Inputs {
			t.Run(fmt.Sprintf("%d_%s", i, in.Kind), func(t *testing.T) {
				if in.Kind == "Retired" {
					t.Skip("Settlement admits no retired input kind")
				}
				b := mustHex(t, in.EncodedHex)
				if got := reencodeInput(t, b); !bytes.Equal(got, b) {
					t.Fatalf("expected re-encoding %x, got %x", b, got)
				}
			})
		}
		return
	}

	if c.env.RejectReason != "limit_exceeded" {
		c.unknownReason(t, "", c.env.RejectReason)
	}
	b := mustHex(t, v.EncodedHex)
	if len(b) != 145 || b[0] != definition.InputKindChunkedInputFinalize {
		t.Fatalf("expected a 145-byte kind-8 input, got %d bytes of kind %d", len(b), b[0])
	}
	target := types.BytesToHashPanic(b[33:65])
	plasmaLimit := binary.BigEndian.Uint64(b[65:73])
	payloadHash := types.BytesToHashPanic(b[73:105])
	totalSize := binary.BigEndian.Uint64(b[105:113])
	max := uint64(c.runtimeConfigNamed(t, v.RuntimeConfig).MaxChunkedPayload)

	start := &SettlementChunkedInputStartMethod{MethodName: definition.SettlementChunkedInputStartMethodName}
	base, _ := chunkedInputBase(t, constants.MaxInputGas, uint32(max))
	receive := func(size uint64) error {
		chunkCount := uint32((size + constants.MaxChunkData - 1) / constants.MaxChunkData)
		data, err := definition.ABISettlement.PackMethod(definition.SettlementChunkedInputStartMethodName,
			uint32(1), target, plasmaLimit, payloadHash, size, chunkCount)
		common.FailIfErr(t, err)
		send := &nom.AccountBlock{Address: feeTestAddress(0x0E), Amount: big.NewInt(0), Data: data}
		_, err = start.ReceiveBlock(&chunkedInputContext{storage: db.DisableNotFound(base.Snapshot()), height: 11}, send)
		return err
	}
	if totalSize <= max {
		t.Fatalf("expected total_size above %d, got %d", max, totalSize)
	}
	expectErr(t, "total_size above max_chunked_payload", receive(totalSize), constants.ErrForbiddenParam)
	common.FailIfErr(t, receive(max))
}

// reencodeInput splits an input encoding at the fixed offsets of its
// kind and returns what Settlement's encoder produces for the parts.
func reencodeInput(t *testing.T, b []byte) []byte {
	t.Helper()
	if len(b) == 0 {
		t.Fatal("empty input")
	}
	hashAt := func(off int) types.Hash { return types.BytesToHashPanic(b[off : off+32]) }
	u64At := func(off int) uint64 { return binary.BigEndian.Uint64(b[off : off+8]) }
	need := func(n int) {
		t.Helper()
		if len(b) != n {
			t.Fatalf("expected a %d-byte kind-%d input, got %d bytes", n, b[0], len(b))
		}
	}
	valueOf := func() (types.Hash, *big.Int) {
		asset, amount := hashAt(73), new(big.Int).SetBytes(b[105:137])
		if asset == types.ZeroHash && amount.Sign() == 0 {
			return types.ZeroHash, nil
		}
		return asset, amount
	}

	switch b[0] {
	case definition.InputKindCallL2:
		if len(b) < 141 {
			t.Fatalf("expected at least 141 bytes, got %d", len(b))
		}
		payloadLen := int(binary.BigEndian.Uint32(b[137:141]))
		need(141 + payloadLen)
		asset, amount := valueOf()
		param := &SettlementCallL2Param{TargetContract: hashAt(33), PlasmaLimit: u64At(65), Payload: b[141:]}
		return callL2InputEncoding(hashAt(1), param, asset, amount)
	case definition.InputKindDeposit:
		need(137)
		asset, amount := valueOf()
		param := &SettlementDepositParam{TargetContract: hashAt(33), PlasmaLimit: u64At(65)}
		return depositInputEncoding(hashAt(1), param, asset, amount)
	case definition.InputKindBuyStorage:
		need(73)
		return buyStorageInputEncoding(hashAt(1), &SettlementBuyStorageParam{ContractId: hashAt(33), Bytes: u64At(65)})
	case definition.InputKindChunkedInputFinalize:
		need(145)
		record := &definition.ChunkedInputRecord{
			ChunkedInputRecordKey: definition.ChunkedInputRecordKey{PayloadHash: hashAt(73)},
			TargetContract:        hashAt(33),
			PlasmaLimit:           u64At(65),
			TotalSize:             u64At(105),
		}
		return record.InputEncoding(hashAt(1), hashAt(113))
	}
	t.Fatalf("unknown input kind %d", b[0])
	return nil
}

// ============================================================================
// InputRecord and InputChain
// ============================================================================

type conformanceRecord struct {
	EncodedHex             string   `json:"encoded_hex"`
	ChainValueHex          string   `json:"chain_value_hex"`
	GlobalInputIndex       uint64   `json:"global_input_index"`
	MomentumInputOrdinal   uint32   `json:"momentum_input_ordinal"`
	MomentumHeight         uint64   `json:"momentum_height"`
	MomentumTime           uint64   `json:"momentum_time"`
	MomentumHashHex        string   `json:"momentum_hash_hex"`
	L1SenderHex            string   `json:"l1_sender_hex"`
	UsedPlasma             uint64   `json:"used_plasma"`
	Fee                    string   `json:"fee"`
	InputHex               string   `json:"input_hex"`
	RuntimeConfigHashHex   string   `json:"runtime_config_hash_hex"`
	RuntimeConfig          string   `json:"runtime_config"`
	AcceptedChunkHashesHex []string `json:"accepted_chunk_hashes_hex"`
	SuppliedChunksHashHex  string   `json:"supplied_chunks_hash_hex"`
}

func (c *conformanceVector) inputRecords(t *testing.T) {
	var v struct {
		Records []conformanceRecord `json:"records"`
	}
	c.decode(t, &v)
	if len(v.Records) == 0 {
		t.Fatalf("%s: no records", c.env.Id)
	}

	prev := types.ZeroHash
	for i, r := range v.Records {
		label := fmt.Sprintf("record %d", i)
		input := mustHex(t, r.InputHex)
		record := &definition.InputRecord{
			InputEncoding:        input,
			GlobalInputIndex:     r.GlobalInputIndex,
			MomentumInputOrdinal: r.MomentumInputOrdinal,
			MomentumHeight:       r.MomentumHeight,
			MomentumTime:         r.MomentumTime,
			MomentumHash:         conformanceHash(t, r.MomentumHashHex),
			L1Sender:             conformanceAddress(t, r.L1SenderHex),
			UsedPlasma:           r.UsedPlasma,
			Fee:                  conformanceAmount(t, r.Fee),
			RuntimeConfigHash:    conformanceHash(t, r.RuntimeConfigHashHex),
		}
		if !bytes.Equal(record.Encode(), mustHex(t, r.EncodedHex)) {
			t.Fatalf("%s: expected encoding %s, got %x", label, r.EncodedHex, record.Encode())
		}

		// An InputRecord vector checks each record on its own; an
		// InputChain vector folds each record onto the one before.
		if c.env.Structure == "InputRecord" {
			prev = types.ZeroHash
		}
		prev = definition.NextInputChainValue(prev, record)
		expectConformanceEqual(t, label+" chain value", prev, conformanceHash(t, r.ChainValueHex))

		if r.RuntimeConfig != "" {
			cfg := c.runtimeConfigNamed(t, r.RuntimeConfig).definition()
			expectConformanceEqual(t, label+" runtime_config_hash_hex", types.NewHash(cfg.Encode()), record.RuntimeConfigHash)
			if got := reencodeInput(t, input); !bytes.Equal(got, input) {
				t.Fatalf("%s: expected input re-encoding %x, got %x", label, input, got)
			}
		}
		if r.AcceptedChunkHashesHex != nil {
			checkChunksHash(t, label, r, input)
		}
	}
}

// checkChunksHash stores one chunk entry per accepted hash and checks
// that the chunks hash Settlement derives is the one inside the input
// and not the supplied one.
func checkChunksHash(t *testing.T, label string, r conformanceRecord, input []byte) {
	t.Helper()
	if len(input) != 145 || input[0] != definition.InputKindChunkedInputFinalize {
		t.Fatalf("%s: accepted chunk hashes need a 145-byte kind-8 input", label)
	}
	storage := feeTestStorage()
	key := definition.ChunkedInputRecordKey{DomainId: 1, Caller: feeTestAddress(0x0D), PayloadHash: testHash(0xC0)}
	const startHeight = 10
	for i, h := range r.AcceptedChunkHashesHex {
		chunk := &definition.ChunkedInputChunk{
			ChunkedInputChunkKey: definition.ChunkedInputChunkKey{ChunkedInputRecordKey: key, StartHeight: startHeight, ChunkIndex: uint32(i)},
			ChunkHash:            conformanceHash(t, h),
		}
		common.FailIfErr(t, chunk.Save(storage))
	}
	chunked := &definition.ChunkedInputRecord{
		ChunkedInputRecordKey: key,
		StartHeight:           startHeight,
		ChunkCount:            uint32(len(r.AcceptedChunkHashesHex)),
	}
	got, err := chunked.ChunksHash(storage)
	common.FailIfErr(t, err)
	expectConformanceEqual(t, label+" chunks hash", got, types.BytesToHashPanic(input[113:145]))
	if got == conformanceHash(t, r.SuppliedChunksHashHex) {
		t.Fatalf("%s: expected a chunks hash other than the supplied %s", label, r.SuppliedChunksHashHex)
	}
}
