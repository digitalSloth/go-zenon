package trie

import (
	"bytes"
	"sort"

	"github.com/zenon-network/go-zenon/common/types"
)

// leaf is a populated entry: the key's path (= sha3(key)) and its raw value.
type leaf struct {
	path  types.Hash
	value []byte
}

// sortLeaves orders leaves by path ascending. Once sorted, the leaves on each side of a
// bit split at any level are contiguous, which is what lets
// subtreeRoot/proveLeaves recurse
// with simple slice partitioning.
func sortLeaves(leaves []leaf) {
	sort.Slice(leaves, func(i, j int) bool {
		return bytes.Compare(leaves[i].path[:], leaves[j].path[:]) < 0
	})
}

// splitPoint returns the index of the first leaf whose bit at `level` is 1, within a
// path-sorted slice that shares the prefix above `level`.
func splitPoint(leaves []leaf, level int) int {
	return sort.Search(len(leaves), func(i int) bool {
		return pathBit(leaves[i].path, level) == 1
	})
}

// rootOfLeaves computes the SMT root over a set of populated leaves.
// The input is copied and sorted; the empty set hashes to emptyHash (zero32).
func rootOfLeaves(leaves []leaf) types.Hash {
	if len(leaves) == 0 {
		return emptyHash
	}
	s := make([]leaf, len(leaves))
	copy(s, leaves)
	sortLeaves(s)
	return subtreeRoot(s, 0)
}

// subtreeRoot hashes a path-sorted, duplicate-free slice whose paths
// agree on every bit below `start`. The result is emptyHash, the leaf
// hash, or the node hash at the level where the first and last path
// first differ (sorted order puts the extreme paths furthest apart).
func subtreeRoot(sorted []leaf, start int) types.Hash {
	switch len(sorted) {
	case 0:
		return emptyHash
	case 1:
		return LeafHash(sorted[0].path, sorted[0].value)
	}
	d := divergeLevel(sorted[0].path, sorted[len(sorted)-1].path, start)
	mid := splitPoint(sorted, d)
	left := subtreeRoot(sorted[:mid], d+1)
	right := subtreeRoot(sorted[mid:], d+1)
	return InternalHash(uint8(d), left, right)
}

// proveLeaves walks `target` down the path-sorted leaf set. At each
// step the walk takes the node's level d, records (d, root of the
// subtree off the target's side), and descends into the target's side.
// It ends at a leaf or on an empty set (see walkProof.endAtLeaf).
func proveLeaves(sorted []leaf, target types.Hash) (present bool, value []byte, w walkProof) {
	cur := sorted
	start := 0
	for {
		switch len(cur) {
		case 0:
			return false, nil, walkProof{}
		case 1:
			present, value = w.endAtLeaf(target, cur[0].path, cur[0].value)
			return present, value, w
		}
		d := divergeLevel(cur[0].path, cur[len(cur)-1].path, start)
		mid := splitPoint(cur, d)
		var on, off []leaf
		if pathBit(target, d) == 0 {
			on, off = cur[:mid], cur[mid:]
		} else {
			on, off = cur[mid:], cur[:mid]
		}
		w.levels = append(w.levels, d)
		w.siblings = append(w.siblings, subtreeRoot(off, d+1))
		cur = on
		start = d + 1
	}
}
