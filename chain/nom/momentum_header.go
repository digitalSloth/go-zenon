package nom

import (
	"crypto/ed25519"

	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
)

// SignedMomentumHeader is every input of the momentum hash, with Data
// and Content replaced by their hashes, plus the producer's key and
// signature. A client verifies it without the Content list.
type SignedMomentumHeader struct {
	Version          uint64            `json:"version"`
	ChainIdentifier  uint64            `json:"chainIdentifier"`
	Hash             types.Hash        `json:"hash"`
	PreviousHash     types.Hash        `json:"previousHash"`
	Height           uint64            `json:"height"`
	TimestampUnix    uint64            `json:"timestamp"`
	DataHash         types.Hash        `json:"dataHash"`
	ContentHash      types.Hash        `json:"contentHash"`
	ChangesHash      types.Hash        `json:"changesHash"`
	NextFusionPrice  uint64            `json:"nextFusionPrice"`
	NextWorkPrice    uint64            `json:"nextWorkPrice"`
	StateRoot        types.Hash        `json:"stateRoot"`
	NextScheduleHash types.Hash        `json:"nextScheduleHash"`
	PublicKey        ed25519.PublicKey `json:"publicKey"`
	Signature        []byte            `json:"signature"`
}

// SignedHeader returns the momentum's signed header. DataHash is
// types.NewHash(m.Data) and ContentHash is m.Content.Hash(); PublicKey
// and Signature share m's slices.
func (m *Momentum) SignedHeader() *SignedMomentumHeader {
	return &SignedMomentumHeader{
		Version:          m.Version,
		ChainIdentifier:  m.ChainIdentifier,
		Hash:             m.Hash,
		PreviousHash:     m.PreviousHash,
		Height:           m.Height,
		TimestampUnix:    m.TimestampUnix,
		DataHash:         types.NewHash(m.Data),
		ContentHash:      m.Content.Hash(),
		ChangesHash:      m.ChangesHash,
		NextFusionPrice:  m.NextFusionPrice,
		NextWorkPrice:    m.NextWorkPrice,
		StateRoot:        m.StateRoot,
		NextScheduleHash: m.NextScheduleHash,
		PublicKey:        m.PublicKey,
		Signature:        m.Signature,
	}
}

// ComputeHash returns the momentum hash: SHA3-256 over the fields
// below, in order, with uint64s big-endian:
//   - Version, ChainIdentifier, PreviousHash, Height, TimestampUnix
//   - DataHash, ContentHash, ChangesHash
//   - NextFusionPrice and NextWorkPrice, when Version is at least
//     DynamicPlasmaMomentumVersion
//   - StateRoot and NextScheduleHash, 32 raw bytes each, when Version
//     is at least StateRootMomentumVersion
//
// Hash, PublicKey and Signature are not covered.
func (h *SignedMomentumHeader) ComputeHash() types.Hash {
	bytes := common.JoinBytes(
		common.Uint64ToBytes(h.Version),
		common.Uint64ToBytes(h.ChainIdentifier),
		h.PreviousHash.Bytes(),
		common.Uint64ToBytes(h.Height),
		common.Uint64ToBytes(h.TimestampUnix),
		h.DataHash.Bytes(),
		h.ContentHash.Bytes(),
		h.ChangesHash.Bytes(),
	)
	if h.Version >= DynamicPlasmaMomentumVersion {
		bytes = common.JoinBytes(
			bytes,
			common.Uint64ToBytes(h.NextFusionPrice),
			common.Uint64ToBytes(h.NextWorkPrice),
		)
	}
	if h.Version >= StateRootMomentumVersion {
		bytes = common.JoinBytes(bytes, h.StateRoot.Bytes(), h.NextScheduleHash.Bytes())
	}
	return types.NewHash(bytes)
}
