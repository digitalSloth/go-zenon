// Package trie implements the consensus-visible Merkleized state commitment for go-zenon:
// a versioned, history-independent binary sparse Merkle tree whose root is recorded in the
// momentum header, plus a storage-free proof verifier usable by light clients.
//
// The tree is path-compressed: a node exists only where two paths first
// differ, and it records that bit index (its level). A leaf hashes as
// SHA3-256(0x00 ‖ path ‖ u32be(len) ‖ SHA3-256(value)) and a node as
// SHA3-256(0x01 ‖ level ‖ left ‖ right). The empty tree's root is 32
// zero bytes, and no other hash in the tree is zero. The hashes, the
// node placement and the proof byte layout are CONSENSUS-VISIBLE and
// frozen: a divergent hash halts the network.
//
// SHARED CORE vs L1 MOMENTUM ADAPTER: hash.go, compute.go, proof.go, and pathapi.go are the
// shared, frozen, consensus-visible SMT core used by both L1 and L2 — they never hash keys and
// never fold empties. compact.go's CompactTree is the path-native incremental form of that core:
// it hashes with hash.go and encodes with proof.go, and its roots and proofs equal compute.go's
// byte for byte under the same conformance vectors. nodestore.go (persistence/versioning) and
// momentum_fold.go (the fold rule and staged appliers) are the L1 momentum adapter: they hash
// arbitrary DB keys and fold empty→delete. L2 callers MUST use the path-native API (pathapi.go
// and CompactTree) and never the L1 adapter.
package trie

import (
	"encoding/binary"

	"github.com/zenon-network/go-zenon/common/crypto"
	"github.com/zenon-network/go-zenon/common/types"
)

const (
	// pathBits is the bit-length of a path (= sha3 output).
	pathBits = 256

	// leafTag and nodeTag prefix the preimage of a leaf hash and a node
	// hash.
	leafTag = 0x00
	nodeTag = 0x01
)

// emptyHash is the root of the empty tree: 32 zero bytes. No leaf or
// node hashes to it.
var emptyHash = types.Hash{}

// LeafHash is the consensus-visible hash of a populated leaf:
// SHA3-256(0x00 ‖ path ‖ u32be(len(value)) ‖ SHA3-256(value)). An empty
// value ([]byte{}) is a present leaf with length 0 and the hash of the
// empty string.
func LeafHash(path types.Hash, value []byte) types.Hash {
	return leafHashParts(path, uint32(len(value)), types.BytesToHashPanic(crypto.Hash(value)))
}

// leafHashParts is LeafHash from a value's length and hash, for callers
// that never hold the value.
func leafHashParts(path types.Hash, valueLen uint32, valueHash types.Hash) types.Hash {
	var n [4]byte
	binary.BigEndian.PutUint32(n[:], valueLen)
	return types.BytesToHashPanic(crypto.Hash([]byte{leafTag}, path[:], n[:], valueHash[:]))
}

// InternalHash is the consensus-visible hash of an internal node:
// SHA3-256(0x01 ‖ level ‖ left ‖ right), where level is the bit index
// the node splits on. There is no short-circuit: a node always has two
// non-empty children.
func InternalHash(level uint8, left, right types.Hash) types.Hash {
	return types.BytesToHashPanic(crypto.Hash([]byte{nodeTag, level}, left[:], right[:]))
}

// pathBit returns bit `level` of `path`, MSB-first (level 0 = most-significant bit).
// A 0 selects the left child, a 1 the right child, at that level.
func pathBit(path types.Hash, level int) int {
	return int((path[level>>3] >> (7 - uint(level&7))) & 1)
}
