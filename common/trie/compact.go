package trie

import "github.com/zenon-network/go-zenon/common/types"

// CompactTree is an in-memory compact binary sparse Merkle tree.
//
// It materialises only two kinds of nodes:
//   - cLeaf: a populated leaf (path, value, hash).
//   - cInternal: a true branch with exactly two non-empty children,
//     stored at the level where the left/right split first occurs,
//     with its hash.
//
// Every node caches its hash, so Root reads one field. The resulting
// root is byte-identical to rootOfLeaves / oracleRoot for every
// sequence of inserts and deletes.
//
// Nodes are persistent: Insert and Delete build new nodes along the
// changed path and never write a field of an existing node. A copy of
// the CompactTree struct is therefore a snapshot that later Insert and
// Delete calls on either copy never change.
//
// CompactTree is the path-native incremental tree. No entry point hashes its path, and a
// zero-length value is a present-empty leaf, never a deletion. It is in-memory only: no disk, no
// versioning, no refcounts, no Truncate/Prune. It is not safe for concurrent use while a write
// is in progress; concurrent reads are safe.
type CompactTree struct {
	root cNode // nil = empty tree
}

// cNode is a compact subtree node; nil means empty.
type cNode interface {
	compactNode()
}

// cLeaf holds a single populated leaf.
type cLeaf struct {
	path  types.Hash
	value []byte     // the tree's own copy
	hash  types.Hash // LeafHash(path, value)
}

func (*cLeaf) compactNode() {}

// cInternal is a true-branch internal node. Both children are non-empty (the compact invariant).
//
// Fields:
//   - level: the bit index the branch splits on (MSB-first, 0 = root
//     level).
//   - left/right: child nodes (cLeaf or cInternal), never nil.
//   - repPath: the path of a leaf below this node (the left-most leaf
//     by convention). Used only
//     to route an insert or delete past the shared prefix above
//     `level`.
//   - hash: InternalHash(level, hashOf(left), hashOf(right)).
type cInternal struct {
	level   int
	left    cNode
	right   cNode
	repPath types.Hash
	hash    types.Hash
}

func (*cInternal) compactNode() {}

// hashOf returns the hash of a compact subtree; nil (empty) is
// emptyHash.
func hashOf(n cNode) types.Hash {
	switch v := n.(type) {
	case *cLeaf:
		return v.hash
	case *cInternal:
		return v.hash
	}
	return emptyHash
}

// newInternal builds the branch at `level` over two non-nil children.
func newInternal(level int, left, right cNode) *cInternal {
	return &cInternal{
		level:   level,
		left:    left,
		right:   right,
		repPath: repPathOf(left),
		hash:    InternalHash(uint8(level), hashOf(left), hashOf(right)),
	}
}

// repPathOf returns the representative path for any non-nil cNode.
func repPathOf(n cNode) types.Hash {
	switch v := n.(type) {
	case *cLeaf:
		return v.path
	case *cInternal:
		return v.repPath
	}
	panic("trie: repPathOf called on nil node")
}

// divergeLevel returns the first bit position >= startLevel where path a and path b differ.
// Callers guarantee that a != b, so this always finds a divergence
// before pathBits.
func divergeLevel(a, b types.Hash, startLevel int) int {
	for lvl := startLevel; lvl < pathBits; lvl++ {
		if pathBit(a, lvl) != pathBit(b, lvl) {
			return lvl
		}
	}
	// Unreachable for distinct 256-bit paths.
	panic("trie: identical paths in divergeLevel")
}

// divergeLevelBefore returns the first bit position in [startLevel, limit) where a and b
// differ, or `limit` if they agree on all bits in that range (meaning the path falls within
// the existing subtree rather than diverging from its prefix chain).
func divergeLevelBefore(a, b types.Hash, startLevel, limit int) int {
	for lvl := startLevel; lvl < limit; lvl++ {
		if pathBit(a, lvl) != pathBit(b, lvl) {
			return lvl
		}
	}
	return limit
}

// insertNode inserts nl into compact subtree n and returns the new
// subtree. `start` is the first bit not yet known to agree with the
// subtree: 0 at the root, M+1 below a node at level M.
func insertNode(n cNode, start int, nl *cLeaf) cNode {
	switch node := n.(type) {
	case nil:
		return nl
	case *cLeaf:
		if node.path == nl.path {
			return nl
		}
		return makeBranch(node, nl, divergeLevel(node.path, nl.path, start))
	case *cInternal:
		M := node.level
		if d := divergeLevelBefore(node.repPath, nl.path, start, M); d < M {
			// nl leaves the prefix this subtree shares: split above the
			// node.
			return makeBranch(node, nl, d)
		}
		if pathBit(nl.path, M) == 0 {
			return newInternal(M, insertNode(node.left, M+1, nl), node.right)
		}
		return newInternal(M, node.left, insertNode(node.right, M+1, nl))
	}
	panic("trie: unknown node type in insertNode")
}

// makeBranch creates a cInternal at level d over nodes a and b, which
// diverge at bit d, ordered by bit d of a's path.
func makeBranch(a, b cNode, d int) cNode {
	if pathBit(repPathOf(a), d) == 0 {
		return newInternal(d, a, b)
	}
	return newInternal(d, b, a)
}

// deleteNode removes the leaf with `path` from compact subtree n and
// returns the new subtree. `start` is as for insertNode. A subtree that
// does not hold `path` is returned unchanged; when a child empties, the
// surviving sibling takes its parent's place.
func deleteNode(n cNode, start int, path types.Hash) cNode {
	switch node := n.(type) {
	case nil:
		return nil
	case *cLeaf:
		if node.path == path {
			return nil
		}
		return node
	case *cInternal:
		M := node.level
		if divergeLevelBefore(node.repPath, path, start, M) < M {
			return node
		}
		if pathBit(path, M) == 0 {
			left := deleteNode(node.left, M+1, path)
			if left == node.left {
				return node
			}
			if left == nil {
				return node.right
			}
			return newInternal(M, left, node.right)
		}
		right := deleteNode(node.right, M+1, path)
		if right == node.right {
			return node
		}
		if right == nil {
			return node.left
		}
		return newInternal(M, node.left, right)
	}
	panic("trie: unknown node type in deleteNode")
}

// NewCompactTree returns an empty CompactTree.
func NewCompactTree() *CompactTree {
	return &CompactTree{}
}

// Insert inserts or replaces the leaf at path with the given value.
// path is the position itself and is never hashed; value is the raw
// value and is copied. A zero-length value stores a present-empty leaf.
func (t *CompactTree) Insert(path Path, value []byte) {
	v := make([]byte, len(value))
	copy(v, value)
	p := types.Hash(path)
	t.root = insertNode(t.root, 0, &cLeaf{path: p, value: v, hash: LeafHash(p, v)})
}

// Delete removes the leaf at path. It is a no-op if the path is not present.
func (t *CompactTree) Delete(path Path) {
	t.root = deleteNode(t.root, 0, types.Hash(path))
}

// Root returns the tree's root hash.
func (t *CompactTree) Root() types.Hash {
	return hashOf(t.root)
}

// ProveByPath returns presence, the value if present and the canonical proof bytes for path.
// Its output is byte-identical to the package-level ProveByPath over the tree's current leaf
// set. The returned value is a copy, so writing into it leaves the
// tree and its cached hashes unchanged.
func (t *CompactTree) ProveByPath(path Path) (present bool, value []byte, proof []byte) {
	present, value, w := proveCompact(t.root, types.Hash(path))
	if value != nil {
		value = append(make([]byte, 0, len(value)), value...)
	}
	return present, value, encodeProof(&w)
}

// proveCompact walks the compact tree towards target, recording the
// untaken child's hash at each node on the way, and ends at a leaf or
// on the empty tree.
func proveCompact(root cNode, target types.Hash) (present bool, value []byte, w walkProof) {
	n := root
	for {
		switch v := n.(type) {
		case nil:
			return false, nil, w
		case *cLeaf:
			present, value = w.endAtLeaf(target, v.path, v.value)
			return present, value, w
		case *cInternal:
			w.levels = append(w.levels, v.level)
			if pathBit(target, v.level) == 0 {
				w.siblings = append(w.siblings, hashOf(v.right))
				n = v.left
			} else {
				w.siblings = append(w.siblings, hashOf(v.left))
				n = v.right
			}
		}
	}
}
