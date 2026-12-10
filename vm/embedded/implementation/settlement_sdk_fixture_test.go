package implementation

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"strconv"
	"testing"

	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
)

type sdkOutboxId struct {
	DomainId    uint32 `json:"domainId"`
	BatchId     string `json:"batchId"`
	InputIndex  string `json:"inputIndex"`
	OutboxIndex uint32 `json:"outboxIndex"`
	OutboxId    string `json:"outboxId"`
}

type sdkProof struct {
	Name    string `json:"name"`
	Message string `json:"message"`
	Proof   string `json:"proof"`
	Valid   bool   `json:"valid"`
	Root    string `json:"root,omitempty"`
}

type sdkWithdrawal struct {
	Name           string `json:"name"`
	Message        string `json:"message"`
	Valid          bool   `json:"valid"`
	SourceContract string `json:"sourceContract,omitempty"`
	InputIndex     string `json:"inputIndex,omitempty"`
	OutboxIndex    uint32 `json:"outboxIndex"`
	Recipient      string `json:"recipient,omitempty"`
	AssetId        string `json:"assetId,omitempty"`
	Amount         string `json:"amount,omitempty"`
}

// TestDumpSettlementSdkWithdrawalFixture writes the outbox ids, proof
// roots and withdrawal decodings the TypeScript SDK asserts against. It
// runs only when SETTLEMENT_SDK_WITHDRAWAL_FIXTURE_OUT names an output
// file.
func TestDumpSettlementSdkWithdrawalFixture(t *testing.T) {
	out := os.Getenv("SETTLEMENT_SDK_WITHDRAWAL_FIXTURE_OUT")
	if out == "" {
		t.Skip("SETTLEMENT_SDK_WITHDRAWAL_FIXTURE_OUT not set")
	}

	source := types.Hash{}
	sourceBytes, err := hex.DecodeString("406cd7a6a77afa6230ecfa7cbcdd251a7c2777f1b7144f94e33f42297f94cdb1")
	if err != nil {
		t.Fatal(err)
	}
	copy(source[:], sourceBytes)
	embeddedBytes, err := hex.DecodeString("01b3b6e5adcb4c1ff61be98c6318c6318c6318c6")
	if err != nil {
		t.Fatal(err)
	}
	var embeddedRecipient types.Address
	copy(embeddedRecipient[:], embeddedBytes)

	maxUint64 := uint64(1<<64 - 1)
	outboxIdTuples := []struct {
		domainId    uint32
		batchId     uint64
		inputIndex  uint64
		outboxIndex uint32
	}{
		{0, 0, 0, 0},
		{1, 2, 3, 4},
		{7, 9, 1 << 40, 255},
		{1<<32 - 1, maxUint64, maxUint64, 1<<32 - 1},
	}
	ids := make([]sdkOutboxId, 0, len(outboxIdTuples))
	for _, tuple := range outboxIdTuples {
		ids = append(ids, sdkOutboxId{
			DomainId:    tuple.domainId,
			BatchId:     strconv.FormatUint(tuple.batchId, 10),
			InputIndex:  strconv.FormatUint(tuple.inputIndex, 10),
			OutboxIndex: tuple.outboxIndex,
			OutboxId:    hex.EncodeToString(outboxId(tuple.domainId, tuple.batchId, tuple.inputIndex, tuple.outboxIndex).Bytes()),
		})
	}

	// Seven leaves: leaf i is input i, outbox i and amount i+1 of ZNN.
	msgs := make([]wmsg, 7)
	for i := range msgs {
		msgs[i] = wmsg{source: source, input: uint64(i), outbox: uint32(i), amount: big.NewInt(int64(i + 1))}
	}
	elements := encodeAll(msgs...)
	tree := buildTestTree(elements)

	var proofs []sdkProof
	addProof := func(name string, message, proof []byte) {
		entry := sdkProof{Name: name, Message: hex.EncodeToString(message), Proof: hex.EncodeToString(proof)}
		if root, err := outboxProofRoot(message, proof); err == nil {
			entry.Valid = true
			entry.Root = hex.EncodeToString(root.Bytes())
		}
		proofs = append(proofs, entry)
	}
	for i := range elements {
		proof := tree.proof(i)
		root, err := outboxProofRoot(elements[i], proof)
		if err != nil || root != tree.root() {
			t.Fatalf("leaf %d: the proof does not rebuild the root: %v", i, err)
		}
		addProof("leaf "+strconv.Itoa(i), elements[i], proof)
	}
	leaf3, proof3 := elements[3], tree.proof(3)
	sideTwo := append([]byte{}, proof3...)
	sideTwo[4] = 2
	deepSteps := func(n int) []byte {
		steps := make([][]byte, n)
		for i := range steps {
			steps[i] = step(1, types.Hash{})
		}
		return proofOf(uint32(n), steps...)
	}
	addProof("single message", elements[0], proofOf(0))
	addProof("wrong message", elements[4], proof3)
	addProof("empty proof", leaf3, nil)
	addProof("short header", leaf3, []byte{0, 0, 1})
	addProof("side 2", leaf3, sideTwo)
	addProof("trailing byte", leaf3, append(append([]byte{}, proof3...), 0))
	addProof("truncated step", leaf3, proof3[:len(proof3)-1])
	addProof("depth at limit", leaf3, deepSteps(constants.MaxMerkleProofDepth))
	addProof("depth over limit", leaf3, deepSteps(constants.MaxMerkleProofDepth+1))
	addProof("zero steps", leaf3, proofOf(0))

	valid := wmsg{source: source, input: 5, outbox: 2, amount: new(big.Int).Mul(big.NewInt(123456789), new(big.Int).Exp(big.NewInt(10), big.NewInt(12), nil))}
	maxAmount := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	nonCanonicalAsset := znnAssetId()
	nonCanonicalAsset[0] = 1
	withKind := func(b []byte, kind byte) []byte {
		out := append([]byte{}, b...)
		out[44] = kind
		return out
	}
	zeroAmount := valid
	zeroAmount.amount = new(big.Int)
	embedded := valid
	embedded.recipient = embeddedRecipient
	payload := valid
	payload.payloadLen = 1
	asset := valid
	asset.asset = nonCanonicalAsset
	qsr := wmsg{source: source, asset: qsrAssetId(), amount: big.NewInt(1)}
	max := wmsg{source: source, input: 1 << 40, outbox: 1 << 20, amount: maxAmount}

	var withdrawals []sdkWithdrawal
	addWithdrawal := func(name string, message []byte) {
		entry := sdkWithdrawal{Name: name, Message: hex.EncodeToString(message)}
		if m, err := decodeOutboxMessage(message); err == nil && m.Kind == outboxKindWithdrawal {
			entry.Valid = true
			entry.SourceContract = hex.EncodeToString(m.SourceContract.Bytes())
			entry.InputIndex = strconv.FormatUint(m.InputIndex, 10)
			entry.OutboxIndex = m.OutboxIndex
			entry.Recipient = m.Recipient.String()
			entry.AssetId = hex.EncodeToString(m.AssetId.Bytes())
			entry.Amount = m.Amount.String()
		}
		withdrawals = append(withdrawals, entry)
	}
	validBytes := valid.encode()
	kindZero := kindOf(0)
	zeroKind := valid
	zeroKind.kind = kindZero
	addWithdrawal("valid znn", validBytes)
	addWithdrawal("valid qsr", qsr.encode())
	addWithdrawal("valid max amount", max.encode())
	addWithdrawal("kind 0", zeroKind.encode())
	addWithdrawal("kind 2", withKind(validBytes, 2))
	addWithdrawal("payload length 1", payload.encode())
	addWithdrawal("non canonical asset", asset.encode())
	addWithdrawal("zero amount", zeroAmount.encode())
	addWithdrawal("embedded recipient", embedded.encode())
	addWithdrawal("too short", validBytes[:len(validBytes)-1])
	addWithdrawal("too long", append(append([]byte{}, validBytes...), 0))
	addWithdrawal("empty", []byte{})

	raw, err := json.MarshalIndent(map[string]interface{}{
		"maxMerkleProofDepth": constants.MaxMerkleProofDepth,
		"outboxIds":           ids,
		"proofs":              proofs,
		"withdrawals":         withdrawals,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
