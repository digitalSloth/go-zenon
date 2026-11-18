package trie

import (
	"encoding/binary"
	"errors"
	"math/bits"

	"github.com/zenon-network/go-zenon/common/crypto"
	"github.com/zenon-network/go-zenon/common/types"
)

// Proof format. All integers are big-endian; a proof carries neither
// the key nor the value.
//
//	kind     : u8        // 0 = absent, empty tree
//	                     // 1 = present
//	                     // 2 = absent, the walk ends at another
//	                     //     key's leaf
//	levels   : 32 bytes  // bit i (same bit order as a path) is set
//	                     // iff i is a level of the walk
//	siblings : 32 bytes × popcount(levels), the sibling of the
//	           highest set level first
//	// kind 2 only:
//	other_path       : 32 bytes // the leaf the walk ends at
//	other_value_len  : u32
//	other_value_hash : 32 bytes
//
// The levels of a walk are the levels of the nodes it passes; its
// siblings are the children it did not take. For a given tree and key
// exactly one byte string is a valid proof.
//
// The verifier is pure: it depends only on common/crypto + common/types and never touches a
// database, so it can run in a light client.
const (
	proofKindEmpty   = 0
	proofKindPresent = 1
	proofKindAbsent  = 2

	bitmapBytes      = pathBits / 8                        // 32
	proofHeaderBytes = 1 + bitmapBytes                     // 33
	otherLeafBytes   = types.HashSize + 4 + types.HashSize // 68
)

var ErrProofMalformed = errors.New("trie: malformed proof")

// walkProof is one walk: what every prover fills, what encodeProof
// writes and what decodeProof returns. The zero value is a kind 0
// proof.
type walkProof struct {
	kind     byte
	levels   []int        // ascending: levels[0] is the root's level
	siblings []types.Hash // siblings[i] is the sibling at levels[i]

	// kind 2 only: the leaf the walk ends at.
	otherPath      types.Hash
	otherLen       uint32
	otherValueHash types.Hash
}

// endAtLeaf ends the walk at a leaf. A leaf at the target's path makes
// the proof kind 1 and returns (true, leafValue). Any other leaf makes
// it kind 2, recording that leaf's path, length and value hash, and
// returns (false, nil).
func (w *walkProof) endAtLeaf(target, leafPath types.Hash, leafValue []byte) (present bool, value []byte) {
	if leafPath == target {
		w.kind = proofKindPresent
		return true, leafValue
	}
	w.kind = proofKindAbsent
	w.otherPath = leafPath
	w.otherLen = uint32(len(leafValue))
	w.otherValueHash = types.BytesToHashPanic(crypto.Hash(leafValue))
	return false, nil
}

func bitmapGet(bm []byte, i int) bool {
	return bm[i>>3]&(1<<(7-uint(i&7))) != 0
}

func bitmapSet(bm []byte, i int) {
	bm[i>>3] |= 1 << (7 - uint(i&7))
}

// encodeProof serializes a walk: kind, level bitmap, siblings from the
// highest level to the lowest, then (kind 2) the other leaf.
func encodeProof(w *walkProof) []byte {
	size := proofHeaderBytes + len(w.siblings)*types.HashSize
	if w.kind == proofKindAbsent {
		size += otherLeafBytes
	}
	out := make([]byte, proofHeaderBytes, size)
	out[0] = w.kind
	for _, l := range w.levels {
		bitmapSet(out[1:proofHeaderBytes], l)
	}
	for i := len(w.siblings) - 1; i >= 0; i-- {
		out = append(out, w.siblings[i][:]...)
	}
	if w.kind == proofKindAbsent {
		out = append(out, w.otherPath[:]...)
		out = binary.BigEndian.AppendUint32(out, w.otherLen)
		out = append(out, w.otherValueHash[:]...)
	}
	return out
}

// decodeProof parses a proof, rejecting every byte string that is not
// the encoding of a walk: too short or an unknown kind, a length that
// does not match the bitmap, a zero sibling, or kind 0 with a level
// set.
func decodeProof(proof []byte) (*walkProof, error) {
	if len(proof) < proofHeaderBytes || proof[0] > proofKindAbsent {
		return nil, ErrProofMalformed
	}
	kind := proof[0]
	bitmap := proof[1:proofHeaderBytes]
	n := 0
	for _, b := range bitmap {
		n += bits.OnesCount8(b)
	}
	want := proofHeaderBytes + n*types.HashSize
	if kind == proofKindAbsent {
		want += otherLeafBytes
	}
	if len(proof) != want || (kind == proofKindEmpty && n != 0) {
		return nil, ErrProofMalformed
	}

	w := &walkProof{kind: kind, levels: make([]int, 0, n), siblings: make([]types.Hash, n)}
	for i := 0; i < pathBits; i++ {
		if bitmapGet(bitmap, i) {
			w.levels = append(w.levels, i)
		}
	}
	off := proofHeaderBytes
	for i := n - 1; i >= 0; i-- {
		copy(w.siblings[i][:], proof[off:off+types.HashSize])
		if w.siblings[i] == emptyHash {
			return nil, ErrProofMalformed
		}
		off += types.HashSize
	}
	if kind == proofKindAbsent {
		copy(w.otherPath[:], proof[off:])
		off += types.HashSize
		w.otherLen = binary.BigEndian.Uint32(proof[off:])
		off += 4
		copy(w.otherValueHash[:], proof[off:])
	}
	return w, nil
}

// verifyWalk checks a claim, present with `value` or absent, for `path`
// against `root`. A proof that does not decode returns (false,
// ErrProofMalformed); a well-formed proof that does not prove the claim
// returns (false, nil).
func verifyWalk(root, path types.Hash, present bool, value, proof []byte) (bool, error) {
	w, err := decodeProof(proof)
	if err != nil {
		return false, err
	}
	var cur types.Hash
	switch w.kind {
	case proofKindEmpty:
		return !present && root == emptyHash, nil
	case proofKindPresent:
		if !present {
			return false, nil
		}
		cur = LeafHash(path, value)
	case proofKindAbsent:
		if present || w.otherPath == path {
			return false, nil
		}
		for _, l := range w.levels {
			if pathBit(w.otherPath, l) != pathBit(path, l) {
				return false, nil
			}
		}
		cur = leafHashParts(w.otherPath, w.otherLen, w.otherValueHash)
	}
	for i := len(w.levels) - 1; i >= 0; i-- {
		l := w.levels[i]
		if pathBit(path, l) == 0 {
			cur = InternalHash(uint8(l), cur, w.siblings[i])
		} else {
			cur = InternalHash(uint8(l), w.siblings[i], cur)
		}
	}
	return cur == root, nil
}

// VerifyProofByPath reports whether `proof` proves that `path` holds
// `value` under `root`. `path` is the 32-byte SMT position directly (no
// key hashing). Used by the L2 executor, whose keys are already SHA3
// outputs. A nil value claims a zero-length value. Pure; no DB.
func VerifyProofByPath(root types.Hash, path Path, value, proof []byte) (bool, error) {
	return verifyWalk(root, types.Hash(path), true, value, proof)
}

// VerifyAbsenceByPath reports whether `proof` proves that `path` is
// absent under `root`. `path` is the 32-byte SMT position directly (no
// key hashing). Pure.
func VerifyAbsenceByPath(root types.Hash, path Path, proof []byte) (bool, error) {
	return verifyWalk(root, types.Hash(path), false, nil, proof)
}

// VerifyProof verifies a proof for a raw application key (sha3 is applied internally to derive
// the path). Thin wrapper over VerifyProofByPath.
func VerifyProof(root types.Hash, key, value, proof []byte) (bool, error) {
	return VerifyProofByPath(root, Path(types.NewHash(key)), value, proof)
}

// VerifyAbsence verifies an absence proof for a raw application key (sha3 applied internally).
// Thin wrapper over VerifyAbsenceByPath.
func VerifyAbsence(root types.Hash, key, proof []byte) (bool, error) {
	return VerifyAbsenceByPath(root, Path(types.NewHash(key)), proof)
}
