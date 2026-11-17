package trie

import (
	"encoding/binary"
	"errors"
	"sync"

	"github.com/syndtr/goleveldb/leveldb"
	"github.com/syndtr/goleveldb/leveldb/util"

	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/types"
)

// NodeTree is a disk-backed, content-addressed, refcounted binary sparse Merkle tree.
// It implements the same Update/Commit/Root/FrontierIdentifier API as the reference Tree the
// tests use, but stores compact nodes on disk rather than a flat leaf set.
//
// Storage keyspaces on its own leveldb:
//
//	0x00             -> frontier HashHeight
//	0x01 ‖ id[32]   -> node bytes (content-addressed, shared across versions)
//	0x02 ‖ id[32]   -> refcount uint64
//	0x03 ‖ height[8]-> rootId[32] (version→root mapping)
//	0x05             -> format-version byte (identifies a state-tree DB)
//
// Node bytes:
//
//	Leaf:     0x00 ‖ path[32] ‖ value[...]         (variable length, ≥33 bytes)
//	Internal: 0x01 ‖ level[1] ‖ leftId[32] ‖ rightId[32]   (66 bytes)
//
// The leaf stores the raw value bytes. The id is LeafHash(path, value).
// An internal node's id is InternalHash(level, leftId, rightId), so
// every id is the hash of the subtree it roots. The level is the bit
// the node splits on, 0 to 255.
//
// Every id is non-zero. The zero hash stands for the empty tree: a
// version root, or a subtree that a commit emptied. An internal record
// never holds a zero child.
//
// Format check: if the DB is non-empty and the format-version key is absent or holds another
// byte, NewNodeTree returns ErrFormatMismatch and the caller refuses the directory.
type NodeTree struct {
	mu  sync.Mutex
	ldb *leveldb.DB

	frontier types.HashHeight
	staged   map[types.Hash]stagedOp // staged ops from stagedApplier
}

// Storage key prefixes.
var (
	nsKeyFrontier      = []byte{0x00}
	nsKeyNode          = []byte{0x01}
	nsKeyRef           = []byte{0x02}
	nsKeyVersion       = []byte{0x03}
	nsKeyFormatVersion = []byte{0x05} // format-version marker
)

// nsCurrentFormatVersion is the format version this binary writes. A DB carrying a different
// byte (or no byte at all) is a foreign format; NewNodeTree returns ErrFormatMismatch.
const nsCurrentFormatVersion = byte(0x04)

// ErrFormatMismatch is returned by NewNodeTree when the DB is
// non-empty and lacks the current format-version marker: the directory
// holds some other database, or a state tree in another format.
var ErrFormatMismatch = errors.New("trie: not a state-tree database of this format")

var (
	ErrNoVersion = errors.New("trie: no such version")
	ErrCorrupt   = errors.New("trie: corrupt tree database")
)

// ErrNotStaged is returned by NodeTree.Commit or NodeTree.CommitBulk when there is no staged
// write-set (Update/AccumulateFrom was never called, or a prior Commit/CommitBulk/Truncate
// already consumed it).
var ErrNotStaged = errors.New("trie: commit called without a staged write-set")

// ErrCommitOutOfOrder is returned by NodeTree.Commit when identifier.Height is not exactly one
// above the current frontier, guarding against building on the wrong base version.
var ErrCommitOutOfOrder = errors.New("trie: commit height must be exactly one above the frontier")

// ErrBulkCommitOutOfOrder is returned by NodeTree.CommitBulk when identifier.Height is not
// strictly above the current frontier.
var ErrBulkCommitOutOfOrder = errors.New("trie: bulk commit height must be above the frontier")

const (
	nsLeafTag     = 0x00
	nsInternalTag = 0x01

	// Serialized sizes.
	nsLeafMinSize  = 1 + 32          // tag + path (value is variable length, may be 0 bytes)
	nsInternalSize = 1 + 1 + 32 + 32 // tag + level + leftId + rightId
)

// zeroHash stands for the empty tree: a version root, or a subtree that
// a commit emptied. Real node ids are sha3 outputs and are never zero,
// so this is unambiguous. An internal record never holds a zero child.
var zeroHash types.Hash

// ---- on-disk node representations ----

// diskLeaf is a deserialized leaf node. The raw value is stored in the node itself
// so that historical proofs return the correct versioned value.
type diskLeaf struct {
	path  types.Hash
	value []byte // raw value bytes
}

// id returns the leaf's storage id: LeafHash(path, value).
func (l *diskLeaf) id() types.Hash {
	return LeafHash(l.path, l.value)
}

// diskInternal is a deserialized internal node.
type diskInternal struct {
	level   int        // the bit the node splits on, 0 to 255
	leftId  types.Hash // left child's id, which is its subtree hash
	rightId types.Hash
}

// id returns the internal node's storage id: InternalHash(level,
// leftId, rightId).
func (n *diskInternal) id() types.Hash {
	return InternalHash(uint8(n.level), n.leftId, n.rightId)
}

// ---- serialization / deserialization ----

func serializeLeaf(l *diskLeaf) []byte {
	b := make([]byte, 1+32+len(l.value))
	b[0] = nsLeafTag
	copy(b[1:33], l.path[:])
	copy(b[33:], l.value)
	return b
}

func serializeInternal(n *diskInternal) []byte {
	b := make([]byte, nsInternalSize)
	b[0] = nsInternalTag
	b[1] = byte(n.level)
	copy(b[2:34], n.leftId[:])
	copy(b[34:66], n.rightId[:])
	return b
}

func deserializeNode(data []byte) (interface{}, error) {
	if len(data) == 0 {
		return nil, ErrCorrupt
	}
	switch data[0] {
	case nsLeafTag:
		if len(data) < nsLeafMinSize {
			return nil, ErrCorrupt
		}
		l := &diskLeaf{}
		copy(l.path[:], data[1:33])
		if len(data) > 33 {
			l.value = make([]byte, len(data)-33)
			copy(l.value, data[33:])
		}
		return l, nil
	case nsInternalTag:
		if len(data) != nsInternalSize {
			return nil, ErrCorrupt
		}
		n := &diskInternal{}
		n.level = int(data[1])
		copy(n.leftId[:], data[2:34])
		copy(n.rightId[:], data[34:66])
		if n.leftId == zeroHash || n.rightId == zeroHash {
			return nil, ErrCorrupt
		}
		return n, nil
	default:
		return nil, ErrCorrupt
	}
}

// decodeAt deserializes a record that a walk reached with `start` as
// the lowest level it may hold. An internal record whose level is
// below start is ErrCorrupt.
func decodeAt(data []byte, start int) (interface{}, error) {
	node, err := deserializeNode(data)
	if err != nil {
		return nil, err
	}
	if n, ok := node.(*diskInternal); ok && n.level < start {
		return nil, ErrCorrupt
	}
	return node, nil
}

// ---- storage key helpers ----

func nsNodeKey(id types.Hash) []byte {
	return common.JoinBytes(nsKeyNode, id[:])
}

func nsRefKey(id types.Hash) []byte {
	return common.JoinBytes(nsKeyRef, id[:])
}

func nsVersionKey(height uint64) []byte {
	return common.JoinBytes(nsKeyVersion, common.Uint64ToBytes(height))
}

// ---- constructor / recovery ----

// NewNodeTree opens a NodeTree over an existing leveldb handle, recovering the frontier.
//
// Format check: if the DB is non-empty and the format-version key is absent or holds another
// byte, NewNodeTree returns ErrFormatMismatch and the caller refuses the directory.
//
// On a fresh empty DB, NewNodeTree writes the format-version key before returning.
func NewNodeTree(ldb *leveldb.DB) (*NodeTree, error) {
	t := &NodeTree{ldb: ldb}

	// Check the format-version marker.
	fmtData, fmtErr := ldb.Get(nsKeyFormatVersion, nil)
	switch {
	case fmtErr == nil:
		// Marker present — verify it matches.
		if len(fmtData) != 1 || fmtData[0] != nsCurrentFormatVersion {
			return nil, ErrFormatMismatch
		}
	case fmtErr == leveldb.ErrNotFound:
		// No format-version key: a fresh DB is empty, and any non-empty DB without the key is
		// some other database.
		iter := ldb.NewIterator(nil, nil)
		hasAny := iter.Next()
		iter.Release()
		if hasAny {
			// Non-empty DB without the format key: some other database.
			return nil, ErrFormatMismatch
		}
		// Fresh empty DB: write the format-version key.
		if err := ldb.Put(nsKeyFormatVersion, []byte{nsCurrentFormatVersion}, nil); err != nil {
			return nil, err
		}
	default:
		return nil, fmtErr
	}

	data, err := ldb.Get(nsKeyFrontier, nil)
	if err == leveldb.ErrNotFound {
		t.frontier = types.ZeroHashHeight
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	if len(data) != types.HashSize+8 {
		return nil, ErrCorrupt
	}
	var h types.Hash
	copy(h[:], data[:types.HashSize])
	t.frontier = types.HashHeight{Hash: h, Height: common.BytesToUint64(data[types.HashSize:])}
	return t, nil
}

// FrontierIdentifier returns the highest committed version.
func (t *NodeTree) FrontierIdentifier() types.HashHeight {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.frontier
}

// Update stages a write-set (fold rule) for the next Commit. It does not persist.
// Uses the stagedApplier fold logic in momentum_fold.go.
func (t *NodeTree) Update(changes db.Patch) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	staged := map[types.Hash]stagedOp{}
	if err := changes.Replay(&stagedApplier{staged: staged}); err != nil {
		return err
	}
	t.staged = staged
	return nil
}

// Commit applies the staged write-set as version identifier by copy-on-write from the current
// root. It builds new branch/leaf nodes, serializes them in the node byte format above, and
// writes nodes + refcounts + version→root + frontier in one leveldb batch. The root is NOT
// returned (lazy).
func (t *NodeTree) Commit(identifier types.HashHeight) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.staged == nil {
		return ErrNotStaged
	}
	if identifier.Height != t.frontier.Height+1 {
		return ErrCommitOutOfOrder
	}

	return t.commitStagedLocked(identifier)
}

// commitStagedLocked applies t.staged as version identifier by copy-on-write from the current
// frontier's root. Callers must hold t.mu and must have already validated identifier
// (Commit and CommitBulk each apply their own ordering guard before calling this).
func (t *NodeTree) commitStagedLocked(identifier types.HashHeight) error {
	currentRootId, err := t.loadVersionRoot(t.frontier.Height)
	if err != nil {
		return err
	}

	inserts := map[types.Hash][]byte{}
	deletes := map[types.Hash]bool{}
	for path, op := range t.staged {
		if op.del {
			deletes[path] = true
		} else {
			inserts[path] = op.value
		}
	}

	batch := new(leveldb.Batch)

	ctx := &commitCtx{
		ldb:     t.ldb,
		batch:   batch,
		pending: map[types.Hash][]byte{},
		rc:      &refcountAccum{ldb: t.ldb},
	}

	newRootId, err := ctx.applyChanges(currentRootId, 0, inserts, deletes)
	if err != nil {
		return err
	}

	// version→root entry + +1 root refcount.
	batch.Put(nsVersionKey(identifier.Height), newRootId[:])
	if newRootId != zeroHash {
		ctx.rc.inc(newRootId)
	}

	if err := ctx.rc.flush(batch); err != nil {
		return err
	}

	batch.Put(nsKeyFrontier, identifier.Bytes())

	if err := t.ldb.Write(batch, nil); err != nil {
		return err
	}
	t.frontier = identifier
	t.staged = nil
	return nil
}

// AccumulateFrom merges a write-set into the staged set without committing, so a range of
// per-height patches can be folded into a single version by a following CommitBulk. Later
// patches win per path (deletes included), matching the fold rule applied by Update.
// Callers stream one patch per height, so no patch history is retained — only the merged staged
// set, one entry per distinct path touched. That bound does NOT carry over to the following
// CommitBulk: its peak memory is O(nodes created) — commitCtx.pending, the leveldb batch, and
// refcountAccum.delta each hold roughly one entry per node touched, a multiple of the
// staged-set size, not equal to it. Callers must bound the accumulated range accordingly.
//
// The accumulate→CommitBulk sequence is NOT atomic: t.mu is held per call only. The caller must
// hold its own exclusive lock across the whole sequence. A concurrent Update, Commit or Truncate
// interleaved between two AccumulateFrom calls invalidates the accumulation without returning an
// error (Update replaces it wholesale, Commit consumes it, then accumulation resumes into a
// fresh map), except that a Truncate with no further AccumulateFrom after it clears t.staged, so
// the following CommitBulk returns ErrNotStaged; a Truncate followed by more AccumulateFrom
// calls is silent like the others.
func (t *NodeTree) AccumulateFrom(changes db.Patch) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.staged == nil {
		t.staged = map[types.Hash]stagedOp{}
	}
	return changes.Replay(&stagedApplier{staged: t.staged})
}

// CommitBulk commits the accumulated staged set as the single version identifier, seeding the
// frontier to identifier. Unlike Commit it does not require identifier.Height to be exactly one
// above the frontier — a bulk fold of a range of momentums lands at the range's boundary height —
// but the commit is still built copy-on-write from the current frontier's root, and the height
// must be above the current frontier. Intermediate heights in the folded range get no
// version→root entry.
//
// The caller must hold its own exclusive lock across the whole accumulate→commit sequence; see
// AccumulateFrom.
//
// Peak memory during the commit is O(nodes created) — the serialized bytes of every written node
// are held in commitCtx.pending, again in the leveldb batch, plus one refcount-delta entry per
// node — a multiple of the staged-set size, not equal to it. Callers must bound the accumulated
// range accordingly.
//
// Because intermediate heights get no version→root entry, this is the first operation that can
// leave gaps in the version keyspace. Two consequences: Truncate to a height inside a folded gap
// returns ErrNoVersion (it requires a committed version at the target height), and Truncate from
// a bulk frontier down across a gap performs one no-op loadVersionRoot read per skipped height.
func (t *NodeTree) CommitBulk(identifier types.HashHeight) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.staged == nil {
		return ErrNotStaged
	}
	if identifier.Height <= t.frontier.Height {
		return ErrBulkCommitOutOfOrder
	}

	return t.commitStagedLocked(identifier)
}

// Root returns the root hash at identifier's height.
func (t *NodeTree) Root(identifier types.HashHeight) (types.Hash, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rootAt(identifier.Height)
}

func (t *NodeTree) rootAt(height uint64) (types.Hash, error) {
	rootId, err := t.loadVersionRoot(height)
	if err != nil {
		return types.Hash{}, err
	}
	if rootId == zeroHash {
		return emptyHash, nil
	}
	// A stored root id is the root hash: a node id is the hash of its
	// subtree.
	return rootId, nil
}

// loadVersionRoot returns the rootId stored for `height`, or zeroHash for height 0 (empty).
// Returns ErrNoVersion if height is non-zero and not found.
func (t *NodeTree) loadVersionRoot(height uint64) (types.Hash, error) {
	if height == 0 {
		return zeroHash, nil
	}
	data, err := t.ldb.Get(nsVersionKey(height), nil)
	if err == leveldb.ErrNotFound {
		return zeroHash, ErrNoVersion
	}
	if err != nil {
		return zeroHash, err
	}
	if len(data) != types.HashSize {
		return zeroHash, ErrCorrupt
	}
	var id types.Hash
	copy(id[:], data)
	return id, nil
}

// ComputeRoot folds changes (fold rule) onto the version at `previous` and returns
// the resulting root WITHOUT writing anything to disk or mutating refcounts/frontier (the
// verifier's hook). In the consensus path `previous` is always the frontier.
//
// The computation is done entirely in memory using a transient commitCtx whose batch and
// pending cache are discarded after the root hash is derived; no nodes are written to ldb.
// Returns ErrNoVersion if `previous.Height` is not retained.
func (t *NodeTree) ComputeRoot(previous types.HashHeight, changes db.Patch) (types.Hash, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	currentRootId, err := t.loadVersionRoot(previous.Height)
	if err != nil {
		return types.Hash{}, err
	}

	// Stage the filtered write-set.
	staged := map[types.Hash]stagedOp{}
	if err := changes.Replay(&stagedApplier{staged: staged}); err != nil {
		return types.Hash{}, err
	}

	inserts := map[types.Hash][]byte{}
	deletes := map[types.Hash]bool{}
	for path, op := range staged {
		if op.del {
			deletes[path] = true
		} else {
			inserts[path] = op.value
		}
	}

	// Use a transient commitCtx: batch/pending are discarded; ldb is read-only here.
	// We pass a nil batch because we never call rc.flush or ldb.Write.
	ctx := &commitCtx{
		ldb:     t.ldb,
		batch:   new(leveldb.Batch), // discarded
		pending: map[types.Hash][]byte{},
		rc:      &refcountAccum{ldb: t.ldb}, // accumulator discarded
	}

	newRootId, err := ctx.applyChanges(currentRootId, 0, inserts, deletes)
	if err != nil {
		return types.Hash{}, err
	}
	return newRootId, nil
}

// ---- commit context ----

// commitCtx holds the state for a single Commit: a leveldb batch, a pending-node cache
// (nodes written to batch but not yet in ldb), and a refcount accumulator.
// The pending cache is essential: new nodes are added to batch during CoW traversal; if a
// later step needs to read back a newly-written node (e.g. a rep-path
// walk through a branch built earlier in the commit), it must find it in
// pending, not ldb.
type commitCtx struct {
	ldb     *leveldb.DB
	batch   *leveldb.Batch
	pending map[types.Hash][]byte // id -> serialized node bytes, for batch-written nodes
	rc      *refcountAccum
}

// loadNode loads a node by id, checking the pending cache first, then
// disk. A record that is missing is ErrCorrupt, as is an internal record
// whose level is below start.
func (ctx *commitCtx) loadNode(id types.Hash, start int) (interface{}, error) {
	if data, ok := ctx.pending[id]; ok {
		return decodeAt(data, start)
	}
	data, err := ctx.ldb.Get(nsNodeKey(id), nil)
	if err == leveldb.ErrNotFound {
		return nil, ErrCorrupt
	}
	if err != nil {
		return nil, err
	}
	return decodeAt(data, start)
}

// nodeExists checks whether a node is already known (pending or on disk).
func (ctx *commitCtx) nodeExists(id types.Hash) (bool, error) {
	if _, ok := ctx.pending[id]; ok {
		return true, nil
	}
	_, err := ctx.ldb.Get(nsNodeKey(id), nil)
	if err == leveldb.ErrNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// writeNode writes a node to batch and pending cache.
func (ctx *commitCtx) writeNode(id types.Hash, data []byte) {
	ctx.batch.Put(nsNodeKey(id), data)
	ctx.pending[id] = data
}

// ---- CoW commit engine ----

// applyChanges applies inserts and deletes to the subtree rooted at
// `nodeId` (whose leaves agree on every bit above `level`) by
// copy-on-write. Returns the new subtree's id, which is also its hash.
// An unchanged subtree is returned as is, without loading it.
func (ctx *commitCtx) applyChanges(
	nodeId types.Hash,
	level int,
	inserts map[types.Hash][]byte,
	deletes map[types.Hash]bool,
) (types.Hash, error) {
	if len(inserts) == 0 && len(deletes) == 0 {
		return nodeId, nil
	}

	// Only the empty version root is zero: a decoded child never is.
	if nodeId == zeroHash {
		return ctx.buildSubtree(level, inserts)
	}

	raw, err := ctx.loadNode(nodeId, level)
	if err != nil {
		return zeroHash, err
	}

	switch node := raw.(type) {
	case *diskLeaf:
		return ctx.applyToLeaf(nodeId, node, level, inserts, deletes)
	case *diskInternal:
		return ctx.applyToInternal(nodeId, node, level, inserts, deletes)
	default:
		return zeroHash, ErrCorrupt
	}
}

// applyToLeaf applies changes to a subtree currently consisting of a
// single leaf with id `id`. A delete of any other path is absent and
// ignored. The leaf keeps its id unless its own path is changed.
func (ctx *commitCtx) applyToLeaf(
	id types.Hash,
	leaf *diskLeaf,
	level int,
	inserts map[types.Hash][]byte,
	deletes map[types.Hash]bool,
) (types.Hash, error) {
	others := make(map[types.Hash][]byte, len(inserts))
	for path, v := range inserts {
		if path != leaf.path {
			others[path] = v
		}
	}

	var cur types.Hash
	if v, ok := inserts[leaf.path]; ok {
		var err error
		cur, err = ctx.buildSubtree(level, map[types.Hash][]byte{leaf.path: v})
		if err != nil {
			return zeroHash, err
		}
	} else if deletes[leaf.path] {
		return ctx.buildSubtree(level, others)
	} else {
		cur = id
	}
	return ctx.graft(cur, leaf.path, pathBits, level, others)
}

// applyToInternal applies changes to a subtree rooted at an internal
// node `node` with id `id`.
func (ctx *commitCtx) applyToInternal(
	id types.Hash,
	node *diskInternal,
	level int,
	inserts map[types.Hash][]byte,
	deletes map[types.Hash]bool,
) (types.Hash, error) {
	M := node.level
	if M == level {
		return ctx.applyToInternalAtLevel(node, inserts, deletes)
	}

	// The leaves share bits level..M-1. A path is inside when it agrees
	// with them there, and outside when it diverges first.
	repPath, err := ctx.getRepPath(node)
	if err != nil {
		return zeroHash, err
	}

	insideInserts := map[types.Hash][]byte{}
	outsideInserts := map[types.Hash][]byte{}
	insideDeletes := map[types.Hash]bool{}
	for path, v := range inserts {
		if divergeLevelBefore(repPath, path, level, M) == M {
			insideInserts[path] = v
		} else {
			outsideInserts[path] = v
		}
	}
	for path := range deletes {
		// An outside delete names an absent path.
		if divergeLevelBefore(repPath, path, level, M) == M {
			insideDeletes[path] = true
		}
	}

	cur := id
	if len(insideInserts) > 0 || len(insideDeletes) > 0 {
		cur, err = ctx.applyToInternalAtLevel(node, insideInserts, insideDeletes)
		if err != nil {
			return zeroHash, err
		}
	}
	if cur == zeroHash {
		return ctx.buildSubtree(level, outsideInserts)
	}
	return ctx.graft(cur, repPath, M, level, outsideInserts)
}

// graft returns the subtree at `level` holding the existing non-empty
// subtree `id` and the new leaves in inserts. Every leaf below id
// agrees with repPath on bits [level, top); every path in inserts
// should differ from repPath somewhere in [level, top). An insert
// that agrees with repPath on all of [level, top) can only come from
// a leaf record stored against its parent's routing bits, and graft
// returns ErrCorrupt for it. id is kept as is.
func (ctx *commitCtx) graft(
	id, repPath types.Hash,
	top, level int,
	inserts map[types.Hash][]byte,
) (types.Hash, error) {
	if len(inserts) == 0 {
		return id, nil
	}

	d := top
	for path := range inserts {
		if x := divergeLevelBefore(repPath, path, level, top); x < d {
			d = x
		}
	}
	if d == top {
		return zeroHash, ErrCorrupt
	}

	near := map[types.Hash][]byte{}
	far := map[types.Hash][]byte{}
	for path, v := range inserts {
		if pathBit(path, d) == pathBit(repPath, d) {
			near[path] = v
		} else {
			far[path] = v
		}
	}

	nearId, err := ctx.graft(id, repPath, top, d+1, near)
	if err != nil {
		return zeroHash, err
	}
	farId, err := ctx.buildSubtree(d+1, far)
	if err != nil {
		return zeroHash, err
	}
	if pathBit(repPath, d) == 0 {
		return ctx.makeInternalNode(d, nearId, farId)
	}
	return ctx.makeInternalNode(d, farId, nearId)
}

// applyToInternalAtLevel processes changes at an internal node where level == node.level.
// Returns the new subtree's id.
func (ctx *commitCtx) applyToInternalAtLevel(
	node *diskInternal,
	inserts map[types.Hash][]byte,
	deletes map[types.Hash]bool,
) (types.Hash, error) {
	M := node.level

	leftInserts := map[types.Hash][]byte{}
	rightInserts := map[types.Hash][]byte{}
	leftDeletes := map[types.Hash]bool{}
	rightDeletes := map[types.Hash]bool{}
	for path, v := range inserts {
		if pathBit(path, M) == 0 {
			leftInserts[path] = v
		} else {
			rightInserts[path] = v
		}
	}
	for path := range deletes {
		if pathBit(path, M) == 0 {
			leftDeletes[path] = true
		} else {
			rightDeletes[path] = true
		}
	}

	newLeftId, err := ctx.applyChanges(node.leftId, M+1, leftInserts, leftDeletes)
	if err != nil {
		return zeroHash, err
	}
	newRightId, err := ctx.applyChanges(node.rightId, M+1, rightInserts, rightDeletes)
	if err != nil {
		return zeroHash, err
	}

	if newLeftId == zeroHash {
		// The right side survives (or both are empty) and takes this
		// node's place.
		return newRightId, nil
	}
	if newRightId == zeroHash {
		return newLeftId, nil
	}
	return ctx.makeInternalNode(M, newLeftId, newRightId)
}

// makeInternalNode creates (or reuses) a diskInternal node at `level`
// over two non-empty children and returns its id. Handles
// content-addressed dedup and child refcount increments.
func (ctx *commitCtx) makeInternalNode(
	level int,
	leftId, rightId types.Hash,
) (types.Hash, error) {
	n := &diskInternal{
		level:   level,
		leftId:  leftId,
		rightId: rightId,
	}
	id := n.id()

	exists, err := ctx.nodeExists(id)
	if err != nil {
		return zeroHash, err
	}
	if !exists {
		ctx.writeNode(id, serializeInternal(n))
		// +1 each child for the edges this new node creates.
		ctx.rc.inc(leftId)
		ctx.rc.inc(rightId)
	}
	return id, nil
}

// buildSubtree builds a compact subtree from scratch from a map of
// (path, rawValue) pairs, whose paths agree on every bit above `level`,
// and returns its id.
func (ctx *commitCtx) buildSubtree(
	level int,
	leaves map[types.Hash][]byte,
) (types.Hash, error) {
	if len(leaves) == 0 {
		return zeroHash, nil
	}
	if len(leaves) == 1 {
		for path, v := range leaves {
			l := &diskLeaf{path: path, value: v}
			id := l.id()
			exists, err := ctx.nodeExists(id)
			if err != nil {
				return zeroHash, err
			}
			if !exists {
				ctx.writeNode(id, serializeLeaf(l))
			}
			return id, nil
		}
	}

	leftLeaves := map[types.Hash][]byte{}
	rightLeaves := map[types.Hash][]byte{}
	for path, v := range leaves {
		if pathBit(path, level) == 0 {
			leftLeaves[path] = v
		} else {
			rightLeaves[path] = v
		}
	}

	if len(leftLeaves) == 0 {
		return ctx.buildSubtree(level+1, rightLeaves)
	}
	if len(rightLeaves) == 0 {
		return ctx.buildSubtree(level+1, leftLeaves)
	}

	leftId, err := ctx.buildSubtree(level+1, leftLeaves)
	if err != nil {
		return zeroHash, err
	}
	rightId, err := ctx.buildSubtree(level+1, rightLeaves)
	if err != nil {
		return zeroHash, err
	}

	return ctx.makeInternalNode(level, leftId, rightId)
}

// ---- routing helpers (read-only, using pending cache) ----

// getRepPath returns a representative leaf path from a diskInternal's subtree.
func (ctx *commitCtx) getRepPath(node *diskInternal) (types.Hash, error) {
	return ctx.getRepPathById(node.leftId, node.level+1)
}

// getRepPathById walks the left-most child chain until a leaf is found.
// start is the lowest level the record at id may hold.
func (ctx *commitCtx) getRepPathById(id types.Hash, start int) (types.Hash, error) {
	for {
		raw, err := ctx.loadNode(id, start)
		if err != nil {
			return types.Hash{}, err
		}
		switch n := raw.(type) {
		case *diskLeaf:
			return n.path, nil
		case *diskInternal:
			id = n.leftId
			start = n.level + 1
		default:
			return types.Hash{}, ErrCorrupt
		}
	}
}

// Prove returns the raw value (nil if absent) and a proof for key at
// the committed version identifier. It walks the stored nodes from the
// version's root. Returns ErrNoVersion if the height is not retained,
// and ErrCorrupt if the walk meets a missing record.
func (t *NodeTree) Prove(identifier types.HashHeight, key []byte) (value []byte, proof []byte, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	rootId, err := t.loadVersionRoot(identifier.Height)
	if err != nil {
		return nil, nil, err
	}

	rctx := &readCtx{ldb: t.ldb}
	present, value, w, err := rctx.prove(rootId, types.NewHash(key))
	if err != nil {
		return nil, nil, err
	}

	proof = encodeProof(&w)
	if present {
		return value, proof, nil
	}
	return nil, proof, nil
}

// ---- read context (for Root, not in Commit) ----

// readCtx is a thin wrapper for read-only operations that only use committed disk state.
type readCtx struct {
	ldb *leveldb.DB
}

// loadNode loads a record from disk. A record that is missing is
// ErrCorrupt, as is an internal record whose level is below start.
func (rc *readCtx) loadNode(id types.Hash, start int) (interface{}, error) {
	data, err := rc.ldb.Get(nsNodeKey(id), nil)
	if err == leveldb.ErrNotFound {
		return nil, ErrCorrupt
	}
	if err != nil {
		return nil, err
	}
	return decodeAt(data, start)
}

// prove walks `target` from rootId: at each internal record it appends
// the level and the untaken child's id, then descends into the taken
// child. It ends at a leaf record or, for the zero root, at the empty
// tree. A missing record, a zero child id or a level that does not rise
// along the walk is ErrCorrupt.
func (rc *readCtx) prove(rootId, target types.Hash) (present bool, value []byte, w walkProof, err error) {
	if rootId == zeroHash {
		return false, nil, w, nil
	}
	id := rootId
	start := 0
	for {
		raw, err := rc.loadNode(id, start)
		if err != nil {
			return false, nil, walkProof{}, err
		}
		switch node := raw.(type) {
		case *diskLeaf:
			present, value = w.endAtLeaf(target, node.path, node.value)
			return present, value, w, nil
		case *diskInternal:
			w.levels = append(w.levels, node.level)
			if pathBit(target, node.level) == 0 {
				w.siblings = append(w.siblings, node.rightId)
				id = node.leftId
			} else {
				w.siblings = append(w.siblings, node.leftId)
				id = node.rightId
			}
			start = node.level + 1
		default:
			return false, nil, walkProof{}, ErrCorrupt
		}
	}
}

// Truncate removes every version above identifier (a reorg) and restores identifier as the
// frontier. It operates on the node store's version→root keyspace and refcount cascade.
//
// Guards: returns ErrNoVersion if identifier is above the current frontier
// or if identifier's height is not a committed version (and is non-zero).
func (t *NodeTree) Truncate(identifier types.HashHeight) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if identifier.Height > t.frontier.Height {
		return ErrNoVersion
	}
	// Height 0 is always "the empty origin" — no version→root entry needed for it.
	if identifier.Height != 0 {
		if _, err := t.loadVersionRoot(identifier.Height); err != nil {
			return err
		}
	}

	batch := new(leveldb.Batch)
	rc := &refcountAccum{ldb: t.ldb}

	for h := t.frontier.Height; h > identifier.Height; h-- {
		rootId, err := t.loadVersionRoot(h)
		if err != nil {
			if err == ErrNoVersion {
				// Already pruned — skip.
				continue
			}
			return err
		}
		batch.Delete(nsVersionKey(h))
		if rootId != zeroHash {
			if err := decrementCascade(t.ldb, batch, rc, rootId, 1); err != nil {
				return err
			}
		}
	}

	if err := rc.flush(batch); err != nil {
		return err
	}

	batch.Put(nsKeyFrontier, identifier.Bytes())
	if err := t.ldb.Write(batch, nil); err != nil {
		return err
	}
	t.frontier = identifier
	t.staged = nil
	return nil
}

// Prune deletes every version→root entry for height < horizon, decrementing refcounts via
// cascade. Heights below horizon will return ErrNoVersion from Root/Prove after this call.
func (t *NodeTree) Prune(horizon uint64) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	batch := new(leveldb.Batch)
	rc := &refcountAccum{ldb: t.ldb}

	iter := t.ldb.NewIterator(util.BytesPrefix(nsKeyVersion), nil)
	for iter.Next() {
		key := iter.Key()
		h := common.BytesToUint64(key[len(nsKeyVersion):])
		if h >= horizon {
			break // version keys are big-endian → height-ordered
		}
		var rootId types.Hash
		copy(rootId[:], iter.Value())
		if rootId != zeroHash {
			if err := decrementCascade(t.ldb, batch, rc, rootId, 1); err != nil {
				iter.Release()
				return err
			}
		}
		batch.Delete(append([]byte{}, key...))
	}
	iter.Release()
	if err := iter.Error(); err != nil {
		return err
	}

	if err := rc.flush(batch); err != nil {
		return err
	}

	return t.ldb.Write(batch, nil)
}

// decrementCascade decrements node id's refcount by `by`. If the refcount reaches 0, the
// node bytes and refcount record are deleted from the batch, and if the node is an Internal,
// each child is recursively decremented (−2 if the same id is in both child slots,
// since refcounts count edges).
//
// The refcountAccum `rc` accumulates deltas; the caller must call rc.flush(batch) once after
// all cascade calls are done. Node deletes are written directly into `batch`.
//
// Re-entrant safety: if the same node is decremented to 0 by a previous call in the same
// batch (already marked deleted), we still accumulate the decrement in rc.delta (for flush to
// skip) but do not recurse into children again — the first cascade already queued their frees.
func decrementCascade(ldb *leveldb.DB, batch *leveldb.Batch, rc *refcountAccum, id types.Hash, by int64) error {
	// Always accumulate the decrement so flush has the full picture.
	rc.dec(id, by)

	// If this node was already freed by an earlier cascade in this batch, do not recurse again.
	if rc.deleted[id] {
		return nil
	}

	// Compute what the refcount will be after all accumulated changes.
	cur, err := rc.loadRef(id)
	if err != nil {
		return err
	}
	pending := rc.delta[id] // full accumulated delta (negative)
	newVal := int64(cur) + pending
	if newVal > 0 {
		// Node still referenced by other retained versions — stop here.
		return nil
	}

	// Refcount hits 0: delete the node and its refcount record, and cascade to children.
	// Mark deleted before recursing so re-entrant calls (shared children) skip the cascade.
	rc.markDeleted(id)
	batch.Delete(nsNodeKey(id))
	batch.Delete(nsRefKey(id))

	// Load the node to find children (if Internal).
	data, err := ldb.Get(nsNodeKey(id), nil)
	if err == leveldb.ErrNotFound {
		// Node already absent — nothing to cascade into.
		return nil
	}
	if err != nil {
		return err
	}
	node, err := deserializeNode(data)
	if err != nil {
		return err
	}
	internal, ok := node.(*diskInternal)
	if !ok {
		// Leaf: no children.
		return nil
	}

	// Cascade into children. If both slots hold the same id, decrement by 2.
	if internal.leftId == internal.rightId {
		return decrementCascade(ldb, batch, rc, internal.leftId, 2)
	}
	if err := decrementCascade(ldb, batch, rc, internal.leftId, 1); err != nil {
		return err
	}
	return decrementCascade(ldb, batch, rc, internal.rightId, 1)
}

// ---- refcount accumulator ----

// refcountAccum accumulates per-node refcount increments and flushes them to a batch.
type refcountAccum struct {
	ldb     *leveldb.DB
	delta   map[types.Hash]int64
	deleted map[types.Hash]bool // ids whose refcount records will be deleted, not written
}

func (rc *refcountAccum) inc(id types.Hash) {
	if rc.delta == nil {
		rc.delta = map[types.Hash]int64{}
	}
	rc.delta[id]++
}

func (rc *refcountAccum) dec(id types.Hash, by int64) {
	if rc.delta == nil {
		rc.delta = map[types.Hash]int64{}
	}
	rc.delta[id] -= by
}

// markDeleted records that the node's refcount record will be deleted from the DB (rather
// than written back as zero). flush skips deleted ids to avoid writing a zero-count record
// after the Delete has already been queued in the batch.
func (rc *refcountAccum) markDeleted(id types.Hash) {
	if rc.deleted == nil {
		rc.deleted = map[types.Hash]bool{}
	}
	rc.deleted[id] = true
}

func (rc *refcountAccum) flush(batch *leveldb.Batch) error {
	for id, d := range rc.delta {
		if d == 0 {
			continue
		}
		if rc.deleted[id] {
			// The node and its refcount record are already queued for deletion.
			continue
		}
		cur, err := rc.loadRef(id)
		if err != nil {
			return err
		}
		newVal := int64(cur) + d
		if newVal < 0 {
			newVal = 0
		}
		buf := make([]byte, 8)
		binary.BigEndian.PutUint64(buf, uint64(newVal))
		batch.Put(nsRefKey(id), buf)
	}
	return nil
}

func (rc *refcountAccum) loadRef(id types.Hash) (uint64, error) {
	data, err := rc.ldb.Get(nsRefKey(id), nil)
	if err == leveldb.ErrNotFound {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if len(data) != 8 {
		return 0, ErrCorrupt
	}
	return binary.BigEndian.Uint64(data), nil
}
