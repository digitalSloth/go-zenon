// Package light verifies momentum headers, account-block inclusion and
// state values for a client that trusts one version-3 momentum hash and
// no node. Every function is pure: no database, no network.
//
// The finality rule. With d distinct addresses in the committed
// schedule of tick T, the quorum is q = floor(2d/3) + 1. A momentum N
// of tick T is directly final when N and its descendants within tick T
// carry signatures from at least q distinct producers of that
// schedule; N's own producer counts. A momentum is final when it or any
// descendant is directly final. Signatures from later ticks never count
// toward an earlier tick's quorum.
//
// Lag, with every slot produced, from N's timestamp to that of the
// momentum completing the quorum: 200 to 400 seconds at d = 30, and 20
// to 400 seconds at d = 3.
//
// Safety. Two conflicting momenta directly final in one tick need at
// least 2q - d producers who signed both branches: 12 at d = 30. For a
// momentum final through a descendant directly final in a later tick,
// the bound is 2q - u, with u the distinct addresses of the two ticks'
// schedules: 12 at exactly 30 active pillars, and 0 once u reaches 42,
// which 42 or more active pillars allow. A partition across a tick
// boundary can then make two conflicting momenta of one tick final
// with no producer signing both branches.
//
// Liveness. The chain of trust passes tick T only when q distinct
// producers of its schedule sign momenta of tick T on the branch.
//
// Signatures. A header signature is valid when crypto/ed25519 accepts
// it: RFC 8032 cofactorless verification, a scalar below the group
// order, the signature's R compared as bytes with the recomputed
// point (so a non-canonical R fails), and any 32-byte public key that
// decodes, including small-order and non-canonical keys. A key of
// another length fails. Another implementation must apply the same
// rules, or it counts a different signer set.
//
// Limits. Fork choice does not enforce this rule, signing two momenta
// costs a producer nothing, and producers count equally whatever their
// delegated weight.
package light

import (
	"crypto/ed25519"
	"errors"

	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common/trie"
	"github.com/zenon-network/go-zenon/common/types"
)

var (
	ErrScheduleSize     = errors.New("light: schedule does not hold NodeCount producers")
	ErrScheduleHash     = errors.New("light: schedule does not match its trusted hash")
	ErrScheduleTick     = errors.New("light: schedule is not the one of the header's tick")
	ErrHeaderHash       = errors.New("light: header hash does not match its fields or the trusted hash")
	ErrVersion          = errors.New("light: momentum version is below 3")
	ErrChainIdentifier  = errors.New("light: chain identifier does not match")
	ErrSlotTimestamp    = errors.New("light: timestamp is not a slot start at or after genesis")
	ErrSignature        = errors.New("light: producer signature does not verify")
	ErrNotScheduled     = errors.New("light: signer is not the scheduled producer of the slot")
	ErrNotLinked        = errors.New("light: headers are not one linked run")
	ErrScheduleDisagree = errors.New("light: next schedule hash disagrees within a tick or with the trusted hash")
	ErrNotFinal         = errors.New("light: no header of the run is directly final")
	ErrContentHash      = errors.New("light: content does not match the header's content hash")
	ErrBlockHash        = errors.New("light: account block hash does not match its fields")
	ErrNotInContent     = errors.New("light: account block is not in the content")
	ErrStateProof       = errors.New("light: state proof does not verify against the header's state root")
)

// Params are the chain constants a client holds. BlockTime and
// NodeCount must be non-zero.
type Params struct {
	ChainIdentifier uint64 `json:"chainIdentifier"`
	GenesisUnix     uint64 `json:"genesisUnix"`
	BlockTime       uint64 `json:"blockTime"`
	NodeCount       uint64 `json:"nodeCount"`
}

// TickSlot returns the tick and slot of a momentum timestamp. It
// returns ErrSlotTimestamp for a timestamp before genesis or off a
// slot start.
func (p Params) TickSlot(timestamp uint64) (tick, slot uint64, err error) {
	if timestamp < p.GenesisUnix || (timestamp-p.GenesisUnix)%p.BlockTime != 0 {
		return 0, 0, ErrSlotTimestamp
	}
	e := timestamp - p.GenesisUnix
	tickLen := p.BlockTime * p.NodeCount
	return e / tickLen, (e % tickLen) / p.BlockTime, nil
}

// TrustedSchedule is a schedule checked against a trusted hash. Only
// VerifySchedule builds one.
type TrustedSchedule struct {
	tick      uint64
	producers []types.Address
	hash      types.Hash
}

// Tick returns the tick the schedule covers.
func (s *TrustedSchedule) Tick() uint64 { return s.tick }

// Producers returns a copy of the producers in slot order.
func (s *TrustedSchedule) Producers() []types.Address {
	return append([]types.Address(nil), s.producers...)
}

// VerifySchedule checks that s holds NodeCount producers and hashes to
// want, and returns a TrustedSchedule holding a copy of it.
func VerifySchedule(p Params, s *nom.ProducerSchedule, want types.Hash) (*TrustedSchedule, error) {
	if s == nil || uint64(len(s.Producers)) != p.NodeCount {
		return nil, ErrScheduleSize
	}
	if s.Hash() != want {
		return nil, ErrScheduleHash
	}
	return &TrustedSchedule{
		tick:      s.Tick,
		producers: append([]types.Address(nil), s.Producers...),
		hash:      want,
	}, nil
}

// Quorum returns the number of distinct addresses in s and the quorum
// floor(2*distinct/3) + 1.
func Quorum(s *nom.ProducerSchedule) (distinct, quorum int) {
	if s == nil {
		return 0, 1
	}
	seen := make(map[types.Address]struct{}, len(s.Producers))
	for _, a := range s.Producers {
		seen[a] = struct{}{}
	}
	distinct = len(seen)
	return distinct, 2*distinct/3 + 1
}

// checkHeaderFields runs the checks shared by VerifyHeader and
// Checkpoint: version, chain identifier and slot timestamp.
func checkHeaderFields(p Params, h *nom.SignedMomentumHeader) (tick, slot uint64, err error) {
	if h.Version < nom.StateRootMomentumVersion {
		return 0, 0, ErrVersion
	}
	if h.ChainIdentifier != p.ChainIdentifier {
		return 0, 0, ErrChainIdentifier
	}
	return p.TickSlot(h.TimestampUnix)
}

// VerifyHeader checks that h is a valid header of the tick s covers:
// version, chain identifier, slot timestamp, tick, hash, signature, and
// the slot's scheduled producer.
func VerifyHeader(p Params, s *TrustedSchedule, h *nom.SignedMomentumHeader) error {
	if s == nil {
		return ErrScheduleTick
	}
	if h == nil {
		return ErrHeaderHash
	}
	tick, slot, err := checkHeaderFields(p, h)
	if err != nil {
		return err
	}
	if tick != s.tick {
		return ErrScheduleTick
	}
	if h.ComputeHash() != h.Hash {
		return ErrHeaderHash
	}
	if len(h.PublicKey) != ed25519.PublicKeySize || !ed25519.Verify(h.PublicKey, h.Hash.Bytes(), h.Signature) {
		return ErrSignature
	}
	if types.PubKeyToAddress(h.PublicKey) != s.producers[slot] {
		return ErrNotScheduled
	}
	return nil
}

// Checkpoint checks a header against a trusted momentum hash and
// returns the tick after the header's and the schedule hash the header
// commits to for that tick. The hash is trusted, so the signature is
// not checked.
func Checkpoint(p Params, trusted types.Hash, h *nom.SignedMomentumHeader) (nextTick uint64, next types.Hash, err error) {
	if h == nil {
		return 0, types.Hash{}, ErrHeaderHash
	}
	tick, _, err := checkHeaderFields(p, h)
	if err != nil {
		return 0, types.Hash{}, err
	}
	if h.Hash != trusted || h.ComputeHash() != trusted {
		return 0, types.Hash{}, ErrHeaderHash
	}
	return tick + 1, h.NextScheduleHash, nil
}

// checkBlock checks that b hashes to its Hash, that its amount is not
// negative (the hash covers the absolute value only), and the same for
// every descendant block, whose bodies the hash does not cover.
func checkBlock(b *nom.AccountBlock) error {
	if b == nil {
		return ErrBlockHash
	}
	for _, d := range b.DescendantBlocks {
		if err := checkBlock(d); err != nil {
			return err
		}
	}
	if b.ComputeHash() != b.Hash {
		return ErrBlockHash
	}
	if b.Amount != nil && b.Amount.Sign() < 0 {
		return ErrBlockHash
	}
	return nil
}

// VerifyAccountBlock checks that content is the list h commits to and
// that block, with its descendant blocks, is intact and listed in it.
// It trusts h as given.
func VerifyAccountBlock(h *nom.SignedMomentumHeader, content nom.MomentumContent, block *nom.AccountBlock) error {
	if h == nil {
		return ErrHeaderHash
	}
	for _, e := range content {
		if e == nil {
			return ErrContentHash
		}
	}
	if content.Hash() != h.ContentHash {
		return ErrContentHash
	}
	if err := checkBlock(block); err != nil {
		return err
	}
	want := block.Header()
	for _, e := range content {
		if *e == want {
			return nil
		}
	}
	return ErrNotInContent
}

// VerifyState checks a state proof against h's StateRoot: that key
// holds value, or that key is absent when value is nil. It trusts h as
// given.
func VerifyState(h *nom.SignedMomentumHeader, key, value, proof []byte) error {
	if h == nil {
		return ErrHeaderHash
	}
	if h.Version < nom.StateRootMomentumVersion {
		return ErrVersion
	}
	var ok bool
	var err error
	if value == nil {
		ok, err = trie.VerifyAbsence(h.StateRoot, key, proof)
	} else {
		ok, err = trie.VerifyProof(h.StateRoot, key, value, proof)
	}
	if err != nil || !ok {
		return ErrStateProof
	}
	return nil
}
