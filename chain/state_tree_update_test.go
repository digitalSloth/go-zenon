package chain

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/inconshreveable/log15"
	"github.com/pkg/errors"

	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/chain/store"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/trie"
	"github.com/zenon-network/go-zenon/common/types"
)

// buildDirectTreeToHeight commits height versions 1..height directly onto a fresh tree via
// tree.Update/tree.Commit (bypassing catchUp/Init), so ready stays false regardless of the
// caller's chain-frontier story. Each version gets a distinct identifier hash so a mismatched
// PreviousHash can be told apart from the real one.
func buildDirectTreeToHeight(t *testing.T, height uint64) (*stateTree, []types.HashHeight) {
	t.Helper()
	tree := newStateTree(t.TempDir(), false)
	common.FailIfErr(t, tree.open())

	identifiers := make([]types.HashHeight, height+1) // index by height, index 0 unused
	tree.changes.Lock()
	for h := uint64(1); h <= height; h++ {
		id := types.HashHeight{Hash: types.NewHash([]byte{byte(h)}), Height: h}
		common.FailIfErr(t, tree.tree.Update(db.NewPatch()))
		common.FailIfErr(t, tree.tree.Commit(id))
		identifiers[h] = id
	}
	tree.changes.Unlock()
	return tree, identifiers
}

func detailedMomentumAt(height uint64, previous types.HashHeight) *nom.DetailedMomentum {
	m := &nom.Momentum{Height: height, PreviousHash: previous.Hash}
	m.Hash = m.ComputeHash()
	return &nom.DetailedMomentum{Momentum: m}
}

// TestStateTree_UpdateStateTreeSkipsWhileNotReady asserts that while
// the build owns the tree (ready == false), UpdateStateTree is a silent
// no-op for every height, including the one that builds on the tree
// frontier.
func TestStateTree_UpdateStateTreeSkipsWhileNotReady(t *testing.T) {
	tree, ids := buildDirectTreeToHeight(t, 3)
	defer tree.stop()
	insert := &sync.Mutex{}

	// Ahead of the frontier: skipped.
	ahead := detailedMomentumAt(7, ids[3])
	common.FailIfErr(t, tree.UpdateStateTree(insert, ahead, db.NewPatch()))
	if got := tree.tree.FrontierIdentifier(); got != ids[3] {
		t.Fatalf("frontier after ahead-of-frontier update = %v, want %v", got, ids[3])
	}

	// A repeat of an already-folded height: skipped.
	repeat := detailedMomentumAt(3, ids[2])
	common.FailIfErr(t, tree.UpdateStateTree(insert, repeat, db.NewPatch()))
	if got := tree.tree.FrontierIdentifier(); got != ids[3] {
		t.Fatalf("frontier after repeat update = %v, want %v", got, ids[3])
	}

	// Exactly frontier+1: skipped too, the build folds it.
	next := detailedMomentumAt(4, ids[3])
	common.FailIfErr(t, tree.UpdateStateTree(insert, next, db.NewPatch()))
	if got := tree.tree.FrontierIdentifier(); got != ids[3] {
		t.Fatalf("frontier after in-order update while not ready = %v, want %v", got, ids[3])
	}
}

// TestStateTree_UpdateStateTreeFailsOutOfOrderWhenReady asserts the not-ready skip rule does not
// apply once ready: an out-of-order fold errors and leaves the frontier unchanged.
func TestStateTree_UpdateStateTreeFailsOutOfOrderWhenReady(t *testing.T) {
	tree, ids := buildDirectTreeToHeight(t, 3)
	defer tree.stop()
	tree.ready.Store(true)
	insert := &sync.Mutex{}

	ahead := detailedMomentumAt(7, ids[3])
	if err := tree.UpdateStateTree(insert, ahead, db.NewPatch()); err == nil {
		t.Fatalf("expected an error folding an out-of-order height while ready")
	}
	if got := tree.tree.FrontierIdentifier(); got != ids[3] {
		t.Fatalf("frontier after failed update = %v, want %v", got, ids[3])
	}
}

// TestStateTree_UpdateStateTreeRejectsMismatchedPrevious asserts that,
// once ready, a height lining up with frontier+1 but carrying the wrong
// PreviousHash errors and leaves the frontier unchanged.
func TestStateTree_UpdateStateTreeRejectsMismatchedPrevious(t *testing.T) {
	tree, ids := buildDirectTreeToHeight(t, 3)
	defer tree.stop()
	tree.ready.Store(true)
	insert := &sync.Mutex{}

	wrongPrevious := types.HashHeight{Hash: types.NewHash([]byte("not-the-frontier-hash")), Height: 3}
	bad := detailedMomentumAt(4, wrongPrevious)
	if err := tree.UpdateStateTree(insert, bad, db.NewPatch()); err == nil {
		t.Fatalf("expected an error folding a mismatched-previous height")
	}
	if got := tree.tree.FrontierIdentifier(); got != ids[3] {
		t.Fatalf("frontier after mismatched-previous update = %v, want %v", got, ids[3])
	}
}

// TestStateTree_TruncateStateTreeToSkipsAtOrAboveFrontierWhileNotReady asserts that while the
// build owns the tree (ready == false), truncating at or above the tree's own frontier is a
// silent no-op, while truncating below it still rewinds.
func TestStateTree_TruncateStateTreeToSkipsAtOrAboveFrontierWhileNotReady(t *testing.T) {
	tree, ids := buildDirectTreeToHeight(t, 3)
	defer tree.stop()
	insert := &sync.Mutex{}

	common.FailIfErr(t, tree.TruncateStateTreeTo(insert, ids[3]))
	if got := tree.tree.FrontierIdentifier(); got != ids[3] {
		t.Fatalf("frontier after truncate-to-frontier = %v, want %v", got, ids[3])
	}

	above := types.HashHeight{Hash: types.NewHash([]byte("above")), Height: 7}
	common.FailIfErr(t, tree.TruncateStateTreeTo(insert, above))
	if got := tree.tree.FrontierIdentifier(); got != ids[3] {
		t.Fatalf("frontier after truncate-above-frontier = %v, want %v", got, ids[3])
	}

	common.FailIfErr(t, tree.TruncateStateTreeTo(insert, ids[1]))
	if got := tree.tree.FrontierIdentifier(); got != ids[1] {
		t.Fatalf("frontier after truncate-below-frontier = %v, want %v", got, ids[1])
	}
}

// TestStateTree_TruncateStateTreeToFailsAboveFrontierWhenReady asserts the not-ready skip rule
// does not apply once ready: truncating above the frontier errors, matching today's behaviour.
func TestStateTree_TruncateStateTreeToFailsAboveFrontierWhenReady(t *testing.T) {
	tree, ids := buildDirectTreeToHeight(t, 3)
	defer tree.stop()
	tree.ready.Store(true)
	insert := &sync.Mutex{}

	above := types.HashHeight{Hash: types.NewHash([]byte("above")), Height: 7}
	if err := tree.TruncateStateTreeTo(insert, above); err == nil {
		t.Fatalf("expected an error truncating above the frontier while ready")
	}
	if got := tree.tree.FrontierIdentifier(); got != ids[3] {
		t.Fatalf("frontier after failed truncate = %v, want %v", got, ids[3])
	}
}

// writeUndecodableVersion points the tree's version record at height to
// a root whose node record carries an unknown tag. The keys are the
// trie's version keyspace ({0x03} || height) and node keyspace ({0x01}
// || id).
func writeUndecodableVersion(t *testing.T, tree *stateTree, height uint64) {
	t.Helper()
	x := types.NewHash([]byte("undecodable"))
	common.FailIfErr(t, tree.ldb.Put(common.JoinBytes([]byte{0x03}, common.Uint64ToBytes(height)), x.Bytes(), nil))
	common.FailIfErr(t, tree.ldb.Put(common.JoinBytes([]byte{0x01}, x.Bytes()), []byte{0xff}, nil))
}

// TestStateTree_UpdateStateTreeKeepsFoldWhenPruneFails asserts a prune
// error after a successful fold is not returned: the fold stands and
// UpdateStateTree returns nil.
func TestStateTree_UpdateStateTreeKeepsFoldWhenPruneFails(t *testing.T) {
	tree, ids := buildDirectTreeToHeight(t, 3)
	defer tree.stop()
	tree.retentionOverride = 1
	tree.ready.Store(true)
	writeUndecodableVersion(t, tree, 1)

	next := detailedMomentumAt(4, ids[3])
	common.FailIfErr(t, tree.UpdateStateTree(&sync.Mutex{}, next, db.NewPatch()))
	if got := tree.tree.FrontierIdentifier(); got != next.Momentum.Identifier() {
		t.Fatalf("frontier after fold with failing prune = %v, want %v", got, next.Momentum.Identifier())
	}
}

// TestStateTree_CorruptTreeErrorsNameDirectory asserts that a corrupt
// record surfacing through ComputeStateRoot, UpdateStateTree or
// TruncateStateTreeTo is reported as trie.ErrCorrupt with the tree's
// directory and the remedy.
func TestStateTree_CorruptTreeErrorsNameDirectory(t *testing.T) {
	check := func(name string, tree *stateTree, err error) {
		t.Helper()
		if !errors.Is(err, trie.ErrCorrupt) {
			t.Fatalf("%s error = %v, want trie.ErrCorrupt", name, err)
		}
		if !strings.Contains(err.Error(), tree.dir) || !strings.Contains(err.Error(), "delete the directory") {
			t.Fatalf("%s error %q does not name the directory and the remedy", name, err)
		}
	}

	tree, ids := buildDirectTreeToHeight(t, 3)
	defer tree.stop()
	tree.ready.Store(true)
	common.FailIfErr(t, tree.ldb.Put(common.JoinBytes([]byte{0x03}, common.Uint64ToBytes(3)), types.NewHash([]byte("missing-root")).Bytes(), nil))
	patch := db.NewPatch()
	patch.Put(common.JoinBytes([]byte{0x03}, make([]byte, 20), []byte{0x03}, []byte("zts")), []byte{0x01})

	_, err := tree.ComputeStateRoot(ids[3], patch)
	check("ComputeStateRoot", tree, err)
	err = tree.UpdateStateTree(&sync.Mutex{}, detailedMomentumAt(4, ids[3]), patch)
	check("UpdateStateTree", tree, err)
	if got := tree.tree.FrontierIdentifier(); got != ids[3] {
		t.Fatalf("frontier after failed update = %v, want %v", got, ids[3])
	}

	truncated, tids := buildDirectTreeToHeight(t, 3)
	defer truncated.stop()
	truncated.ready.Store(true)
	writeUndecodableVersion(t, truncated, 3)
	err = truncated.TruncateStateTreeTo(&sync.Mutex{}, tids[2])
	check("TruncateStateTreeTo", truncated, err)
}

// TestStateTree_TruncateFailureWhileBuildingStopsBuild asserts that a
// truncate failure on the node's own tree before it latches is not
// returned to the caller: the build stops instead, and catchUp returns
// the error from then on.
func TestStateTree_TruncateFailureWhileBuildingStopsBuild(t *testing.T) {
	tree, ids := buildDirectTreeToHeight(t, 3)
	defer tree.stop()
	tree.awaitSpork = true
	writeUndecodableVersion(t, tree, 3)

	common.FailIfErr(t, tree.TruncateStateTreeTo(&sync.Mutex{}, ids[2]))

	tree.changes.Lock()
	defer tree.changes.Unlock()
	if _, err := tree.catchUp(nil, nil, 0, 0); !errors.Is(err, trie.ErrCorrupt) {
		t.Fatalf("catchUp after a failed truncate = %v, want trie.ErrCorrupt", err)
	}
}

// patchFrontierManager is a fixedFrontierManager that also serves an
// empty patch for every momentum.
type patchFrontierManager struct {
	fixedFrontierManager
}

func (patchFrontierManager) GetPatch(types.HashHeight) db.Patch { return db.NewPatch() }

// sporkMomentumStore is the momentum store surface the build reads: the
// spork flag, momentums by height and the frontier identifier.
type sporkMomentumStore struct {
	store.Momentum
	active    bool
	frontier  types.HashHeight
	momentums map[uint64]*nom.Momentum
}

func (s *sporkMomentumStore) IsSporkActive(*types.ImplementedSpork) (bool, error) {
	return s.active, nil
}

func (s *sporkMomentumStore) GetMomentumByHeight(height uint64) (*nom.Momentum, error) {
	return s.momentums[height], nil
}

func (s *sporkMomentumStore) Identifier() types.HashHeight { return s.frontier }

// TestStateTree_StoppedBuildStaysNotReadyAtActivation asserts that a
// build that stopped on an error before the state-root spork activated
// is not retried at activation: the tree stays not ready and the error
// is logged with the directory.
func TestStateTree_StoppedBuildStaysNotReadyAtActivation(t *testing.T) {
	cases := []struct {
		name      string
		foreign   bool
		wantBuild string
	}{
		{"foreign tree", true, "state tree's state is incorrect"},
		{"missing momentum", false, "missing momentum at height 4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree, ids := buildDirectTreeToHeight(t, 3)
			defer tree.stop()
			tree.awaitSpork = true

			var recorded []string
			logger := log15.New()
			logger.SetHandler(log15.FuncHandler(func(r *log15.Record) error {
				if r.Lvl <= log15.LvlError {
					recorded = append(recorded, r.Msg+" "+fmt.Sprint(r.Ctx...))
				}
				return nil
			}))
			tree.log = logger

			var m3 *nom.Momentum
			if tc.foreign {
				m3 = detailedMomentumAt(3, ids[2]).Momentum
				if m3.Identifier() == ids[3] {
					t.Fatalf("the chain momentum at height 3 must differ from the tree's")
				}
			} else {
				m3 = &nom.Momentum{Height: 3, Hash: ids[3].Hash}
			}
			m4 := detailedMomentumAt(4, m3.Identifier()).Momentum
			m5 := detailedMomentumAt(5, m4.Identifier()).Momentum
			store := &sporkMomentumStore{
				frontier:  m5.Identifier(),
				momentums: map[uint64]*nom.Momentum{3: m3, 5: m5},
			}
			if tc.foreign {
				store.momentums[4] = m4
			}
			manager := patchFrontierManager{fixedFrontierManager{frontier: m5.Identifier()}}

			tree.changes.Lock()
			_, err := tree.catchUp(manager, store, tree.bulkBatchSize(), stateTreeBuildTailBatchSize)
			tree.changes.Unlock()
			if err == nil || !strings.Contains(err.Error(), tc.wantBuild) {
				t.Fatalf("build batch error = %v, want one containing %q", err, tc.wantBuild)
			}
			if got := tree.tree.FrontierIdentifier(); got != ids[3] {
				t.Fatalf("frontier after the failed batch = %v, want %v", got, ids[3])
			}

			store.active = true
			if !tc.foreign {
				store.momentums[4] = m4
			}
			tree.catchUpAtActivation(manager, store)

			if tree.StateTreeReady() {
				t.Fatalf("tree latched at activation after the build stopped")
			}
			if got := tree.tree.FrontierIdentifier(); got != ids[3] {
				t.Fatalf("frontier after activation catch-up = %v, want %v", got, ids[3])
			}
			found := false
			for _, line := range recorded {
				if strings.Contains(line, tree.dir) {
					found = true
				}
			}
			if !found {
				t.Fatalf("no error line names the directory %s; recorded %q", tree.dir, recorded)
			}
		})
	}
}

// TestStateTree_BuildStoppedMessageRestartLine asserts the
// stopped-build message offers a restart only for errors a restart can
// resolve.
func TestStateTree_BuildStoppedMessageRestartLine(t *testing.T) {
	tree := newStateTree(t.TempDir(), false)
	const restart = "Restarting znnd resumes the build"
	cases := []struct {
		name        string
		err         error
		wantRestart bool
	}{
		{"other error", errors.New("leveldb: closed"), true},
		{"corrupt record", fmt.Errorf("fold: %w", trie.ErrCorrupt), false},
		{"foreign tree", errStateTreeIncorrect, false},
	}
	for _, tc := range cases {
		var out bytes.Buffer
		printBuildStopped(&out, tc.err, tree.withCorruptHint(tc.err))
		if got := strings.Contains(out.String(), restart); got != tc.wantRestart {
			t.Fatalf("%s: restart line present = %v, want %v; output %q", tc.name, got, tc.wantRestart, out.String())
		}
		if !strings.Contains(out.String(), "The background state-tree build stopped") {
			t.Fatalf("%s: output %q lacks the stop line", tc.name, out.String())
		}
	}
}

// TestStateTree_InitSkipsTreeWorkBeforeSpork asserts that Init leaves
// every tree check to the background build while the state-root spork
// is inactive: a tree whose frontier is not on the chain neither fails
// Init nor latches. Once the spork is active, Init runs the check and
// reports the foreign tree.
func TestStateTree_InitSkipsTreeWorkBeforeSpork(t *testing.T) {
	tree, ids := buildDirectTreeToHeight(t, 3)
	defer tree.stop()
	tree.awaitSpork = true

	foreign := types.HashHeight{Hash: types.NewHash([]byte("another chain")), Height: ids[3].Height}
	store := &sporkMomentumStore{frontier: foreign}
	manager := fixedFrontierManager{frontier: foreign}

	common.FailIfErr(t, tree.Init(manager, store))
	if tree.StateTreeReady() {
		t.Fatalf("tree latched before the state-root spork was active")
	}
	if tree.buildErr != nil {
		t.Fatalf("Init checked the tree before the spork was active: %v", tree.buildErr)
	}

	store.active = true
	if err := tree.Init(manager, store); !errors.Is(err, errStateTreeIncorrect) {
		t.Fatalf("Init with the spork active = %v, want errStateTreeIncorrect", err)
	}
	if tree.StateTreeReady() {
		t.Fatalf("a foreign tree latched")
	}
}

// slowMomentumStore delays every momentum read so a build batch
// outlasts its time budget.
type slowMomentumStore struct {
	*sporkMomentumStore
	delay time.Duration
}

func (s *slowMomentumStore) GetMomentumByHeight(height uint64) (*nom.Momentum, error) {
	time.Sleep(s.delay)
	return s.sporkMomentumStore.GetMomentumByHeight(height)
}

// TestStateTree_ActivationCatchUpWarnsWhenBudgetExpires asserts that
// the activation catch-up stops once its time budget is spent with the
// tree still behind: the tree stays not ready, the batch keeps the
// heights it folded, and a Warn line says the background build
// continues.
func TestStateTree_ActivationCatchUpWarnsWhenBudgetExpires(t *testing.T) {
	tree, ids := buildDirectTreeToHeight(t, 3)
	defer tree.stop()
	tree.awaitSpork = true

	var warned []string
	logger := log15.New()
	logger.SetHandler(log15.FuncHandler(func(r *log15.Record) error {
		if r.Lvl == log15.LvlWarn {
			warned = append(warned, r.Msg)
		}
		return nil
	}))
	tree.log = logger

	const top = 8
	momentums := map[uint64]*nom.Momentum{3: {Height: 3, Hash: ids[3].Hash}}
	previous := ids[3]
	for h := uint64(4); h <= top; h++ {
		m := detailedMomentumAt(h, previous).Momentum
		momentums[h] = m
		previous = m.Identifier()
	}
	store := &slowMomentumStore{
		sporkMomentumStore: &sporkMomentumStore{active: true, frontier: previous, momentums: momentums},
		delay:              stateTreeBuildBatchBudget / 3,
	}
	manager := patchFrontierManager{fixedFrontierManager{frontier: previous}}

	tree.catchUpAtActivation(manager, store)

	if tree.StateTreeReady() {
		t.Fatalf("tree latched although the budget expired before the frontier")
	}
	got := tree.tree.FrontierIdentifier().Height
	if got <= 3 || got >= top {
		t.Fatalf("tree frontier height after the budgeted catch-up = %d, want between 4 and %d", got, top-1)
	}
	if tree.buildErr != nil {
		t.Fatalf("budget expiry stopped the build: %v", tree.buildErr)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "the background build continues") {
		t.Fatalf("warn lines = %q, want one saying the background build continues", warned)
	}

	// The background build resumes from the persisted frontier and
	// latches.
	store.delay = 0
	tree.changes.Lock()
	defer tree.changes.Unlock()
	done, err := tree.catchUp(manager, store, tree.bulkBatchSize(), stateTreeBuildTailBatchSize)
	common.FailIfErr(t, err)
	if !done || !tree.StateTreeReady() {
		t.Fatalf("the resumed build did not latch the tree (done = %v)", done)
	}
}
