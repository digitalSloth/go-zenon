package chain

import (
	"errors"
	"strings"
	"testing"

	"github.com/syndtr/goleveldb/leveldb"

	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/trie"
	"github.com/zenon-network/go-zenon/common/types"
)

// emptyFrontierManager is a db.Manager whose Frontier is an empty memDB, so
// db.GetFrontierIdentifier reports the zero HashHeight (chain frontier at genesis).
type emptyFrontierManager struct{}

func (emptyFrontierManager) Frontier() db.DB                    { return db.NewMemDB() }
func (emptyFrontierManager) Get(types.HashHeight) db.DB         { return nil }
func (emptyFrontierManager) GetPatch(types.HashHeight) db.Patch { return nil }
func (emptyFrontierManager) Add(db.Transaction) error           { return nil }
func (emptyFrontierManager) Pop() error                         { return nil }
func (emptyFrontierManager) Rebase(db.DB) error                 { return nil }
func (emptyFrontierManager) Stop() error                        { return nil }
func (emptyFrontierManager) Location() string                   { return "empty-frontier" }

// TestStateTree_ReadsFailClosedBeforeReady asserts the three read methods fail closed with
// ErrStateTreeNotReady before Init has reached the chain frontier, matching an un-upgraded
// node's behavior.
func TestStateTree_ReadsFailClosedBeforeReady(t *testing.T) {
	tree := newStateTree(t.TempDir(), false)

	common.ExpectTrue(t, !tree.StateTreeReady())

	if _, err := tree.StateRoot(types.ZeroHashHeight); err != ErrStateTreeNotReady {
		t.Fatalf("StateRoot before ready = %v, want %v", err, ErrStateTreeNotReady)
	}
	if _, err := tree.ComputeStateRoot(types.ZeroHashHeight, db.NewPatch()); err != ErrStateTreeNotReady {
		t.Fatalf("ComputeStateRoot before ready = %v, want %v", err, ErrStateTreeNotReady)
	}
	if _, _, err := tree.GetProof(types.ZeroHashHeight, []byte("key")); err != ErrStateTreeNotReady {
		t.Fatalf("GetProof before ready = %v, want %v", err, ErrStateTreeNotReady)
	}
}

// fixedFrontierManager is a db.Manager whose Frontier reports a fixed HashHeight, so Init can be
// driven against a chosen chain frontier without a real momentum store.
type fixedFrontierManager struct {
	frontier types.HashHeight
}

func (m fixedFrontierManager) Frontier() db.DB {
	d := db.NewMemDB()
	common.DealWithErr(db.SetFrontier(d, m.frontier, nil))
	return d
}
func (fixedFrontierManager) Get(types.HashHeight) db.DB         { return nil }
func (fixedFrontierManager) GetPatch(types.HashHeight) db.Patch { return nil }
func (fixedFrontierManager) Add(db.Transaction) error           { return nil }
func (fixedFrontierManager) Pop() error                         { return nil }
func (fixedFrontierManager) Rebase(db.DB) error                 { return nil }
func (fixedFrontierManager) Stop() error                        { return nil }
func (fixedFrontierManager) Location() string                   { return "fixed-frontier" }

// TestStateTree_InitFlipsReadyOnReachingFrontier asserts Init latches ready true once the tree
// reaches the chain frontier (here, the trivial genesis case: both frontiers at height 0), after
// which the three read methods work normally.
func TestStateTree_InitFlipsReadyOnReachingFrontier(t *testing.T) {
	tree := newStateTree(t.TempDir(), false)
	defer tree.stop()

	common.FailIfErr(t, tree.Init(emptyFrontierManager{}, nil))
	common.ExpectTrue(t, tree.StateTreeReady())

	if _, err := tree.StateRoot(types.ZeroHashHeight); err != nil {
		t.Fatalf("StateRoot after ready returned an error: %v", err)
	}
	if _, err := tree.ComputeStateRoot(types.ZeroHashHeight, db.NewPatch()); err != nil {
		t.Fatalf("ComputeStateRoot after ready returned an error: %v", err)
	}
	if _, _, err := tree.GetProof(types.ZeroHashHeight, []byte("key")); err != nil {
		t.Fatalf("GetProof after ready returned an error: %v", err)
	}
}

// TestStateTree_InitFlipsReadyOnRollbackBranch asserts Init latches ready true when the tree's
// on-disk frontier is ahead of the chain frontier, so Init takes the rollback branch (rollbackTo)
// rather than the at-frontier or build-loop branches.
func TestStateTree_InitFlipsReadyOnRollbackBranch(t *testing.T) {
	dir := t.TempDir()

	build := newStateTree(dir, false)
	common.FailIfErr(t, build.Init(emptyFrontierManager{}, nil))

	// Commit a few versions directly onto the tree, past the chain frontier it will be re-Init'd
	// against below.
	build.changes.Lock()
	var rollbackTarget types.HashHeight
	for h := uint64(1); h <= 3; h++ {
		id := types.HashHeight{Hash: types.NewHash([]byte{byte(h)}), Height: h}
		common.FailIfErr(t, build.tree.Update(db.NewPatch()))
		common.FailIfErr(t, build.tree.Commit(id))
		if h == 1 {
			rollbackTarget = id
		}
	}
	build.changes.Unlock()
	common.FailIfErr(t, build.stop())

	// Re-open the same directory against a chain manager whose frontier is behind the tree's
	// on-disk frontier (but within the rollback window), so Init takes the rollback branch.
	restarted := newStateTree(dir, false)
	defer restarted.stop()
	common.FailIfErr(t, restarted.Init(fixedFrontierManager{frontier: rollbackTarget}, nil))

	common.ExpectTrue(t, restarted.StateTreeReady())

	if got := restarted.tree.FrontierIdentifier(); got != rollbackTarget {
		t.Fatalf("after rollback branch, tree frontier = %v, want %v", got, rollbackTarget)
	}
	if _, err := restarted.StateRoot(rollbackTarget); err != nil {
		t.Fatalf("StateRoot after rollback branch returned an error: %v", err)
	}
}

// TestStateTree_OpenRefusesForeignDB asserts that open refuses a directory holding another
// database, names the directory in the error, and leaves the foreign data untouched.
func TestStateTree_OpenRefusesForeignDB(t *testing.T) {
	dir := t.TempDir()
	foreign, err := leveldb.OpenFile(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := foreign.Put([]byte{0x00}, []byte("foreign"), nil); err != nil {
		t.Fatal(err)
	}
	if err := foreign.Close(); err != nil {
		t.Fatal(err)
	}

	err = newStateTree(dir, false).open()
	if !errors.Is(err, trie.ErrFormatMismatch) {
		t.Fatalf("open on foreign DB = %v, want ErrFormatMismatch", err)
	}
	msg := err.Error()
	for _, want := range []string{dir, "delete the directory", "empty one"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q does not contain %q", msg, want)
		}
	}
	if strings.Contains(msg, "wipe") {
		t.Fatalf("error %q mentions wipe", msg)
	}

	reopened, err := leveldb.OpenFile(dir, nil)
	if err != nil {
		t.Fatalf("reopen foreign DB: %v", err)
	}
	defer reopened.Close()
	got, err := reopened.Get([]byte{0x00}, nil)
	if err != nil || string(got) != "foreign" {
		t.Fatalf("foreign key = %q, %v; want \"foreign\"", got, err)
	}
}

// TestStateTree_OpenRefusesPreviousFormat asserts that open refuses a
// directory holding a state tree in another format, names the directory
// and both remedies in the error, and leaves the format byte untouched.
func TestStateTree_OpenRefusesPreviousFormat(t *testing.T) {
	dir := t.TempDir()
	prev, err := leveldb.OpenFile(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := prev.Put([]byte{0x05}, []byte{0x03}, nil); err != nil {
		t.Fatal(err)
	}
	if err := prev.Close(); err != nil {
		t.Fatal(err)
	}

	err = newStateTree(dir, false).open()
	if !errors.Is(err, trie.ErrFormatMismatch) {
		t.Fatalf("open on a previous-format DB = %v, want ErrFormatMismatch", err)
	}
	msg := err.Error()
	for _, want := range []string{dir, "another format", "delete the directory", "empty one"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q does not contain %q", msg, want)
		}
	}

	reopened, err := leveldb.OpenFile(dir, nil)
	if err != nil {
		t.Fatalf("reopen directory: %v", err)
	}
	defer reopened.Close()
	got, err := reopened.Get([]byte{0x05}, nil)
	if err != nil || len(got) != 1 || got[0] != 0x03 {
		t.Fatalf("format byte = %x, %v; want 03", got, err)
	}
}
