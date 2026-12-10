package definition

import (
	"bytes"
	"encoding/binary"
	"math/big"
	"testing"

	"github.com/zenon-network/go-zenon/common/types"
)

func chainFixture() []*InputRecord {
	return []*InputRecord{
		{
			InputEncoding:    append([]byte{1}, bytes.Repeat([]byte{0x41}, 32)...),
			GlobalInputIndex: 0, MomentumInputOrdinal: 0,
			MomentumHeight: 100, MomentumTime: 1700000000, MomentumHash: hashFromByte(0x31),
			L1Sender: repeatedAddress(0x32), UsedPlasma: 21000, RuntimeConfigHash: hashFromByte(0x37),
		},
		{
			InputEncoding:    append(append([]byte{8}, bytes.Repeat([]byte{0x24}, 32)...), bytes.Repeat([]byte{0x25}, 32)...),
			GlobalInputIndex: 2, MomentumInputOrdinal: 0,
			MomentumHeight: 101, MomentumTime: 1700000010, MomentumHash: hashFromByte(0x33),
			L1Sender: repeatedAddress(0x34), UsedPlasma: 5, Fee: big.NewInt(300), RuntimeConfigHash: hashFromByte(0x37),
		},
		{
			GlobalInputIndex: 3, MomentumInputOrdinal: 1,
			MomentumHeight: 101, MomentumTime: 1700000020, MomentumHash: hashFromByte(0x35),
			L1Sender: repeatedAddress(0x36), RuntimeConfigHash: hashFromByte(0x38),
		},
	}
}

func TestInputChain_FixtureYieldsPinnedValues(t *testing.T) {
	want := []string{
		"c73a6051eb85150f680d10a9fd36cfb3deaf0dc6681801cd085ef30b68d1bf9d",
		"93c04463059ff4345ab9c0b535d7bb3c4aac7c0ac727a1e8b28421109fc4bc57",
		"6ccc43d9dbe413a8f864416a2cd014b299f397da225cd2569412446d06536125",
	}
	value := types.ZeroHash
	for i, record := range chainFixture() {
		value = NextInputChainValue(value, record)
		if value != types.HexToHashPanic(want[i]) {
			t.Fatalf("after input %d: got %s want %s", i, value, want[i])
		}
	}
}

func TestInputChain_OrderChangesValue(t *testing.T) {
	fixture := chainFixture()
	forward, reverse := types.ZeroHash, types.ZeroHash
	for i := range fixture {
		forward = NextInputChainValue(forward, fixture[i])
		reverse = NextInputChainValue(reverse, fixture[len(fixture)-1-i])
	}
	if forward == reverse {
		t.Fatal("reordering the inputs left the chain value unchanged")
	}
}

func TestInputRecord_LengthPrefixIsU32BigEndian(t *testing.T) {
	for _, size := range []int{0, 255, 256, 300, 70000} {
		record := &InputRecord{InputEncoding: bytes.Repeat([]byte{0xAB}, size), Fee: big.NewInt(0)}
		got := record.Encode()
		if prefix := binary.BigEndian.Uint32(got[:4]); prefix != uint32(size) {
			t.Fatalf("size %d: prefix %d", size, prefix)
		}
		if !bytes.Equal(got[4:4+size], record.InputEncoding) {
			t.Fatalf("size %d: encoding is not copied after the prefix", size)
		}
		if want := 4 + size + 8 + 4 + 8 + 8 + 32 + 20 + 8 + 32 + 32; len(got) != want {
			t.Fatalf("size %d: length %d want %d", size, len(got), want)
		}
	}
}

func TestInputRecord_BoundaryAfterEncodingIsUnambiguous(t *testing.T) {
	a := &InputRecord{InputEncoding: []byte{0x01, 0x00}, GlobalInputIndex: 1}
	b := &InputRecord{InputEncoding: []byte{0x01}, GlobalInputIndex: 0x0100000000000000 | 1}
	if bytes.Equal(a.Encode(), b.Encode()) {
		t.Fatal("records with different encodings share an encoding")
	}
	if NextInputChainValue(types.ZeroHash, a) == NextInputChainValue(types.ZeroHash, b) {
		t.Fatal("records with different encodings share a chain value")
	}
}

func TestInputRecord_NilFeeEqualsZeroFee(t *testing.T) {
	nilFee := &InputRecord{InputEncoding: []byte{1}}
	zeroFee := &InputRecord{InputEncoding: []byte{1}, Fee: new(big.Int)}
	if !bytes.Equal(nilFee.Encode(), zeroFee.Encode()) {
		t.Fatal("nil and zero fee encode differently")
	}
}

func TestInputRecord_FeeIsFixedWidthU256(t *testing.T) {
	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	for _, fee := range []*big.Int{big.NewInt(1), max} {
		got := (&InputRecord{Fee: fee}).Encode()
		if want := 4 + 8 + 4 + 8 + 8 + 32 + 20 + 8 + 32 + 32; len(got) != want {
			t.Fatalf("fee %v: length %d want %d", fee, len(got), want)
		}
		if new(big.Int).SetBytes(got[len(got)-64:len(got)-32]).Cmp(fee) != 0 {
			t.Fatalf("fee %v: trailing word %x", fee, got[len(got)-64:len(got)-32])
		}
	}
}

func TestInputRecord_EachFieldChangesChainValue(t *testing.T) {
	base := chainFixture()[1]
	baseValue := NextInputChainValue(types.ZeroHash, base)
	for name, mutate := range map[string]func(r *InputRecord){
		"encoding": func(r *InputRecord) { r.InputEncoding = append([]byte{}, r.InputEncoding...); r.InputEncoding[0] ^= 1 },
		"height":   func(r *InputRecord) { r.MomentumHeight++ },
		"time":     func(r *InputRecord) { r.MomentumTime++ },
		"hash":     func(r *InputRecord) { r.MomentumHash = hashFromByte(0x99) },
		"sender":   func(r *InputRecord) { r.L1Sender = repeatedAddress(0x99) },
		"plasma":   func(r *InputRecord) { r.UsedPlasma++ },
		"fee":      func(r *InputRecord) { r.Fee = big.NewInt(301) },
		"index":    func(r *InputRecord) { r.GlobalInputIndex++ },
		"ordinal":  func(r *InputRecord) { r.MomentumInputOrdinal++ },
		"config":   func(r *InputRecord) { r.RuntimeConfigHash = hashFromByte(0x99) },
	} {
		copied := *base
		mutate(&copied)
		if NextInputChainValue(types.ZeroHash, &copied) == baseValue {
			t.Fatalf("changing %s left the chain value unchanged", name)
		}
	}
}
