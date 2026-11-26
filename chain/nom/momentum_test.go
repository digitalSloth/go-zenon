package nom

import (
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/rlp"

	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
)

func sampleMomentum(version uint64) *Momentum {
	return &Momentum{
		Version:         version,
		ChainIdentifier: 1,
		PreviousHash:    types.NewHash([]byte("prev")),
		Height:          10,
		TimestampUnix:   1700000000,
		Data:            nil,
		Content:         NewMomentumContent(nil),
		ChangesHash:     types.NewHash([]byte("changes")),
		NextFusionPrice: 100,
		NextWorkPrice:   200,
	}
}

// TestComputeHashV2BackwardCompat pins the v2 hash preimage: a v2 momentum's hash preimage is
// exactly the pre-state-root preimage and is independent of StateRoot.
func TestComputeHashV2BackwardCompat(t *testing.T) {
	m := sampleMomentum(2)

	// Independent reconstruction of the v2 preimage (no StateRoot term).
	expected := types.NewHash(common.JoinBytes(
		common.Uint64ToBytes(m.Version),
		common.Uint64ToBytes(m.ChainIdentifier),
		m.PreviousHash.Bytes(),
		common.Uint64ToBytes(m.Height),
		common.Uint64ToBytes(m.TimestampUnix),
		types.NewHash(m.Data).Bytes(),
		m.Content.Hash().Bytes(),
		m.ChangesHash.Bytes(),
		common.Uint64ToBytes(m.NextFusionPrice),
		common.Uint64ToBytes(m.NextWorkPrice),
	))
	if got := m.ComputeHash(); got != expected {
		t.Fatalf("v2 ComputeHash = %v, want %v", got, expected)
	}

	// Setting StateRoot must NOT change a v2 momentum's hash.
	before := m.ComputeHash()
	m.StateRoot = types.NewHash([]byte("ignored-on-v2"))
	if after := m.ComputeHash(); after != before {
		t.Fatalf("v2 hash changed when StateRoot was set: %v != %v", after, before)
	}
}

// TestComputeHashV3IncludesStateRoot confirms v3 binds StateRoot, appended raw after the v2
// price bytes.
func TestComputeHashV3IncludesStateRoot(t *testing.T) {
	m := sampleMomentum(3)
	m.StateRoot = types.NewHash([]byte("root"))

	expected := types.NewHash(common.JoinBytes(
		common.Uint64ToBytes(m.Version),
		common.Uint64ToBytes(m.ChainIdentifier),
		m.PreviousHash.Bytes(),
		common.Uint64ToBytes(m.Height),
		common.Uint64ToBytes(m.TimestampUnix),
		types.NewHash(m.Data).Bytes(),
		m.Content.Hash().Bytes(),
		m.ChangesHash.Bytes(),
		common.Uint64ToBytes(m.NextFusionPrice),
		common.Uint64ToBytes(m.NextWorkPrice),
		m.StateRoot.Bytes(),
		m.NextScheduleHash.Bytes(),
	))
	if got := m.ComputeHash(); got != expected {
		t.Fatalf("v3 ComputeHash = %v, want %v", got, expected)
	}

	// The root must actually move the hash.
	zero := sampleMomentum(3)
	if zero.ComputeHash() == m.ComputeHash() {
		t.Fatalf("v3 hash did not change with StateRoot")
	}
}

func TestProtoRoundTripV3(t *testing.T) {
	m := sampleMomentum(3)
	m.StateRoot = types.NewHash([]byte("root"))
	m.Hash = m.ComputeHash()

	data, err := m.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	got, err := DeserializeMomentum(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.StateRoot != m.StateRoot {
		t.Fatalf("proto round-trip StateRoot = %v, want %v", got.StateRoot, m.StateRoot)
	}
	if got.ComputeHash() != m.Hash {
		t.Fatalf("proto round-trip changed the hash")
	}
}

func TestProtoV2HasZeroStateRoot(t *testing.T) {
	m := sampleMomentum(2)
	data, err := m.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	got, err := DeserializeMomentum(data)
	if err != nil {
		t.Fatal(err)
	}
	if !got.StateRoot.IsZero() {
		t.Fatalf("v2 momentum decoded with non-zero StateRoot: %v", got.StateRoot)
	}
	// A zero StateRoot must not be emitted on the wire (keeps v2 serialization unchanged).
	if len(m.Proto().StateRoot) != 0 {
		t.Fatalf("v2 Proto emitted a StateRoot field")
	}
}

// TestRLPRoundTrip covers the wire path: a v3 momentum preserves StateRoot, and a v2 momentum
// (zero, trailing optional) decodes back to zero — the mixed-binary rollout guarantee.
func TestRLPRoundTrip(t *testing.T) {
	v3 := sampleMomentum(3)
	v3.StateRoot = types.NewHash([]byte("root"))
	v3.Hash = v3.ComputeHash()

	encoded, err := rlp.EncodeToBytes(v3)
	if err != nil {
		t.Fatalf("rlp encode v3: %v", err)
	}
	var decoded Momentum
	if err := rlp.DecodeBytes(encoded, &decoded); err != nil {
		t.Fatalf("rlp decode v3: %v", err)
	}
	if decoded.StateRoot != v3.StateRoot {
		t.Fatalf("rlp v3 StateRoot = %v, want %v", decoded.StateRoot, v3.StateRoot)
	}

	v2 := sampleMomentum(2)
	encoded2, err := rlp.EncodeToBytes(v2)
	if err != nil {
		t.Fatalf("rlp encode v2: %v", err)
	}
	var decoded2 Momentum
	if err := rlp.DecodeBytes(encoded2, &decoded2); err != nil {
		t.Fatalf("rlp decode v2: %v", err)
	}
	if !decoded2.StateRoot.IsZero() {
		t.Fatalf("rlp v2 StateRoot should be zero, got %v", decoded2.StateRoot)
	}
}

// TestMomentumVectorsV1V2 pins the hash and wire digests of the sample
// version-1 and version-2 momentums. These are the version-1 and
// version-2 hash and wire vectors and must never change.
func TestMomentumVectorsV1V2(t *testing.T) {
	vectors := []struct {
		version   uint64
		hash      string
		rlpDigest string
		pbDigest  string
	}{
		{1, "572e23440cbe13bfe27ced3995648f02e8e1ed2ea50ec83119311903b8bc5efb", "d0c1cd8368fc058d5716abd8b05c236c1b6e41a5d263f86985ebb20eb4dfb195", "f167061c99d42cd7516bd881a0a4a2689e1be7bd525c85ee89b26f34bd36ce16"},
		{2, "f110db279dcb005ff3bacb0a559badee8988b42ae9bd90420d67ad1d997c637a", "8fded83fb3cc0af5984a576b0437607b1cdbcf1f8e04cf0af4f3e19161498916", "f299627c6f2d0944985e2aed06c17419c045c37ce96f5b0c7391351aa79513da"},
	}
	for _, v := range vectors {
		m := sampleMomentum(v.version)
		rlpBytes, err := rlp.EncodeToBytes(m)
		if err != nil {
			t.Fatal(err)
		}
		pbBytes, err := m.Serialize()
		if err != nil {
			t.Fatal(err)
		}
		got := []string{
			m.ComputeHash().String(),
			types.NewHash(rlpBytes).String(),
			types.NewHash(pbBytes).String(),
		}
		want := []string{v.hash, v.rlpDigest, v.pbDigest}
		names := []string{"ComputeHash", "RLP digest", "protobuf digest"}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("v%d %s = %s, want %s", v.version, names[i], got[i], want[i])
			}
		}
	}
}

// TestComputeHashV3IncludesNextScheduleHash confirms v3 appends
// NextScheduleHash after StateRoot, and that lower versions ignore it.
func TestComputeHashV3IncludesNextScheduleHash(t *testing.T) {
	m := sampleMomentum(3)
	m.StateRoot = types.NewHash([]byte("root"))
	m.NextScheduleHash = types.NewHash([]byte("schedule"))

	v2Preimage := common.JoinBytes(
		common.Uint64ToBytes(m.Version),
		common.Uint64ToBytes(m.ChainIdentifier),
		m.PreviousHash.Bytes(),
		common.Uint64ToBytes(m.Height),
		common.Uint64ToBytes(m.TimestampUnix),
		types.NewHash(m.Data).Bytes(),
		m.Content.Hash().Bytes(),
		m.ChangesHash.Bytes(),
		common.Uint64ToBytes(m.NextFusionPrice),
		common.Uint64ToBytes(m.NextWorkPrice),
	)
	expected := types.NewHash(common.JoinBytes(v2Preimage, m.StateRoot.Bytes(), m.NextScheduleHash.Bytes()))
	if got := m.ComputeHash(); got != expected {
		t.Fatalf("v3 ComputeHash = %v, want %v", got, expected)
	}

	before := m.ComputeHash()
	m.NextScheduleHash = types.NewHash([]byte("other"))
	if m.ComputeHash() == before {
		t.Fatalf("v3 hash did not change with NextScheduleHash")
	}

	for _, version := range []uint64{1, 2} {
		sample := sampleMomentum(version)
		want := sample.ComputeHash()
		sample.NextScheduleHash = types.NewHash([]byte("schedule"))
		if got := sample.ComputeHash(); got != want {
			t.Fatalf("v%d hash changed when NextScheduleHash was set", version)
		}
	}
}

func TestNextScheduleHashRoundTrips(t *testing.T) {
	v3 := sampleMomentum(3)
	v3.StateRoot = types.NewHash([]byte("root"))
	v3.NextScheduleHash = types.NewHash([]byte("schedule"))
	v3.Hash = v3.ComputeHash()

	data, err := v3.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	fromProto, err := DeserializeMomentum(data)
	if err != nil {
		t.Fatal(err)
	}
	if fromProto.NextScheduleHash != v3.NextScheduleHash {
		t.Fatalf("proto round-trip NextScheduleHash = %v, want %v", fromProto.NextScheduleHash, v3.NextScheduleHash)
	}

	encoded, err := rlp.EncodeToBytes(v3)
	if err != nil {
		t.Fatal(err)
	}
	var fromRLP Momentum
	if err := rlp.DecodeBytes(encoded, &fromRLP); err != nil {
		t.Fatal(err)
	}
	if fromRLP.NextScheduleHash != v3.NextScheduleHash || fromRLP.StateRoot != v3.StateRoot {
		t.Fatalf("rlp round-trip changed StateRoot or NextScheduleHash")
	}

	v2 := sampleMomentum(2)
	if len(v2.Proto().NextScheduleHash) != 0 {
		t.Fatalf("v2 Proto emitted a NextScheduleHash field")
	}
	v2Data, err := v2.Serialize()
	if err != nil {
		t.Fatal(err)
	}
	v2Decoded, err := DeserializeMomentum(v2Data)
	if err != nil {
		t.Fatal(err)
	}
	if !v2Decoded.NextScheduleHash.IsZero() {
		t.Fatalf("v2 momentum decoded with non-zero NextScheduleHash")
	}
}

func TestDeProtoMomentumRejectsMalformedNextScheduleHash(t *testing.T) {
	m := sampleMomentum(3)
	m.Hash = m.ComputeHash()
	for _, size := range []int{31, 33} {
		pb := m.Proto()
		pb.NextScheduleHash = make([]byte, size)
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("DeProtoMomentum panicked on a %d-byte field: %v", size, r)
				}
			}()
			_, err := DeProtoMomentum(pb)
			if err == nil || !strings.Contains(err.Error(), "next schedule hash") {
				t.Fatalf("%d-byte field: err = %v, want one naming the next schedule hash", size, err)
			}
		}()
	}
}
