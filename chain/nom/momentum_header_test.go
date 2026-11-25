package nom

import (
	"crypto/ed25519"
	"testing"

	"github.com/zenon-network/go-zenon/common/types"
)

func TestSignedHeaderCarriesEveryField(t *testing.T) {
	m := &Momentum{
		Version:          3,
		ChainIdentifier:  11,
		Hash:             types.NewHash([]byte("hash")),
		PreviousHash:     types.NewHash([]byte("prev")),
		Height:           12,
		TimestampUnix:    13,
		Data:             []byte("data"),
		Content:          NewMomentumContent([]*AccountBlock{{Address: types.Address{1}, Height: 2}}),
		ChangesHash:      types.NewHash([]byte("changes")),
		PublicKey:        ed25519.PublicKey([]byte("public-key")),
		Signature:        []byte("signature"),
		NextFusionPrice:  14,
		NextWorkPrice:    15,
		StateRoot:        types.NewHash([]byte("root")),
		NextScheduleHash: types.NewHash([]byte("schedule")),
	}
	h := m.SignedHeader()
	if h.Version != m.Version || h.ChainIdentifier != m.ChainIdentifier || h.Hash != m.Hash ||
		h.PreviousHash != m.PreviousHash || h.Height != m.Height || h.TimestampUnix != m.TimestampUnix ||
		h.ChangesHash != m.ChangesHash || h.NextFusionPrice != m.NextFusionPrice ||
		h.NextWorkPrice != m.NextWorkPrice || h.StateRoot != m.StateRoot ||
		h.NextScheduleHash != m.NextScheduleHash {
		t.Fatalf("SignedHeader dropped a field: %+v", h)
	}
	if h.DataHash != types.NewHash(m.Data) {
		t.Fatalf("DataHash = %v, want the hash of Data", h.DataHash)
	}
	if h.ContentHash != m.Content.Hash() {
		t.Fatalf("ContentHash = %v, want the hash of Content", h.ContentHash)
	}
	if string(h.PublicKey) != string(m.PublicKey) || string(h.Signature) != string(m.Signature) {
		t.Fatalf("SignedHeader dropped the key or signature")
	}
	if h.DataHash == h.ContentHash || h.DataHash == h.ChangesHash || h.ContentHash == h.ChangesHash {
		t.Fatalf("test fixture does not make the three hashes distinct")
	}
}

func TestSignedHeaderComputeHashMatchesMomentum(t *testing.T) {
	for _, version := range []uint64{1, 2, 3} {
		m := sampleMomentum(version)
		m.StateRoot = types.NewHash([]byte("root"))
		m.NextScheduleHash = types.NewHash([]byte("schedule"))
		if m.ComputeHash() != m.SignedHeader().ComputeHash() {
			t.Fatalf("version %d: Momentum.ComputeHash differs from SignedHeader().ComputeHash", version)
		}
	}
}
