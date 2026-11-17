package trie

import (
	"errors"

	"github.com/zenon-network/go-zenon/common/types"
)

// Path is the 32-byte SMT position, a distinct type from types.Hash requiring an explicit
// conversion at the L1/L2 boundary. The L2 derived key is a Path directly; callers of this API
// supply the path and the core never hashes it.
type Path types.Hash

// ErrDuplicatePath is returned when a leaf set built from parallel paths/values contains the
// same path more than once.
var ErrDuplicatePath = errors.New("trie: duplicate path in leaf set")

// ErrLengthMismatch is returned when the paths and values of a leaf set
// differ in length.
var ErrLengthMismatch = errors.New("trie: paths and values differ in length")

// leavesFromPaths zips parallel paths/values into the internal leaf
// form. Returns ErrLengthMismatch if the slices differ in length, and
// ErrDuplicatePath if paths contains the same path more than once.
func leavesFromPaths(paths []Path, values [][]byte) ([]leaf, error) {
	if len(paths) != len(values) {
		return nil, ErrLengthMismatch
	}
	seen := make(map[Path]struct{}, len(paths))
	ls := make([]leaf, len(paths))
	for i := range paths {
		if _, dup := seen[paths[i]]; dup {
			return nil, ErrDuplicatePath
		}
		seen[paths[i]] = struct{}{}
		ls[i] = leaf{path: types.Hash(paths[i]), value: values[i]}
	}
	return ls, nil
}

// RootOfLeaves computes the SMT root over a leaf set given as parallel
// slices
// (paths[i] holds values[i]). Empty set -> zero hash. No key hashing, no DB.
func RootOfLeaves(paths []Path, values [][]byte) (types.Hash, error) {
	ls, err := leavesFromPaths(paths, values)
	if err != nil {
		return types.Hash{}, err
	}
	return rootOfLeaves(ls), nil
}

// ProveByPath returns presence, the value if present, and the canonical proof bytes
// for targetPath over the leaf set. No key hashing, no DB.
func ProveByPath(paths []Path, values [][]byte, targetPath Path) (present bool, value []byte, proof []byte, err error) {
	ls, err := leavesFromPaths(paths, values)
	if err != nil {
		return false, nil, nil, err
	}
	sortLeaves(ls)
	present, value, w := proveLeaves(ls, types.Hash(targetPath))
	return present, value, encodeProof(&w), nil
}
