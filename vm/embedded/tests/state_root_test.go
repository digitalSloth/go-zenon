package tests

import (
	"math/big"
	"testing"
	"time"

	"github.com/zenon-network/go-zenon/chain"
	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/trie"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/protocol"
	"github.com/zenon-network/go-zenon/rpc/api"
	"github.com/zenon-network/go-zenon/rpc/api/embedded"
	"github.com/zenon-network/go-zenon/vm"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
	"github.com/zenon-network/go-zenon/zenon/mock"
)

// activateStateRoot activates both the DynamicPlasma and StateRoot sporks (version 3 implies
// the version 2 rules) and advances past their enforcement height.
func activateStateRoot(t *testing.T, z mock.MockZenon) {
	saveSporkState(t)
	sporkAPI := embedded.NewSporkApi(z)

	create := func(name string) {
		z.InsertSendBlock(&nom.AccountBlock{
			Address:   g.Spork.Address,
			ToAddress: types.SporkContract,
			Data:      definition.ABISpork.PackMethodPanic(definition.SporkCreateMethodName, name, name),
		}, nil, mock.SkipVmChanges)
		z.InsertNewMomentum()
	}
	create("dynamic-plasma")
	create("state-root")

	list, err := sporkAPI.GetAll(0, 10)
	if err != nil {
		t.Fatal(err)
	}
	var dpId, srId types.Hash
	for _, s := range list.List {
		switch s.Name {
		case "dynamic-plasma":
			dpId = s.Id
		case "state-root":
			srId = s.Id
		}
	}

	activate := func(id types.Hash) {
		z.InsertSendBlock(&nom.AccountBlock{
			Address:   g.Spork.Address,
			ToAddress: types.SporkContract,
			Data:      definition.ABISpork.PackMethodPanic(definition.SporkActivateMethodName, id),
		}, nil, mock.SkipVmChanges)
		z.InsertNewMomentum()
	}
	activate(dpId)
	activate(srId)

	// The node's state-tree build reads these ids under the insert
	// lock.
	insert := z.Chain().AcquireInsert("test: set the activated spork ids")
	types.DynamicPlasmaSpork.SporkId = dpId
	types.StateRootSpork.SporkId = srId
	types.ImplementedSporksMap[dpId] = true
	types.ImplementedSporksMap[srId] = true
	insert.Unlock()

	z.InsertMomentumsTo(30)
}

// TestStateRoot_Activation checks end to end that activating the spork makes the
// pillars produce version-3 momentums whose StateRoot is computed in packMomentum and verified
// by every node. It covers the worker version bump landing before the verify, and the producer,
// verifier and maintainer agreeing on the root for real momentums.
func TestStateRoot_Activation(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	ledgerApi := api.NewLedgerApi(z)

	activateStateRoot(t, z)

	// Some post-activation account activity so the tree is non-trivial.
	z.InsertSendBlock(&nom.AccountBlock{
		Address:       g.User1.Address,
		ToAddress:     g.User2.Address,
		TokenStandard: types.ZnnTokenStandard,
		Amount:        big.NewInt(10 * g.Zexp),
	}, nil, mock.SkipVmChanges)
	z.InsertMomentumsTo(40)

	m, err := ledgerApi.GetFrontierMomentum()
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != nom.StateRootMomentumVersion {
		t.Fatalf("frontier momentum version = %d, want %d", m.Version, nom.StateRootMomentumVersion)
	}
	if m.StateRoot.IsZero() {
		t.Fatalf("version-3 momentum has a zero StateRoot")
	}

	// The signed header root equals the locally-maintained tree root at the same height.
	treeRoot, err := z.Chain().StateRoot(m.Identifier())
	if err != nil {
		t.Fatalf("StateRoot(%v): %v", m.Identifier(), err)
	}
	if treeRoot != m.StateRoot {
		t.Fatalf("header StateRoot %v != maintained tree root %v", m.StateRoot, treeRoot)
	}

	// A proof served by the node verifies against the signed header root with the standalone,
	// storage-free verifier: the trustless read the state root exists for.
	absent := []byte{0x09, 0xab, 0xcd, 0xef, 0x01}
	_, proof, err := z.Chain().GetProof(m.Identifier(), absent)
	if err != nil {
		t.Fatalf("GetProof: %v", err)
	}
	ok, err := trie.VerifyAbsence(m.StateRoot, absent, proof)
	if err != nil || !ok {
		t.Fatalf("absence proof failed against header root: ok=%v err=%v", ok, err)
	}
}

// TestStateRoot_ProofRPC checks that the ledger.getStateRoot / ledger.getProof RPC
// return the header root and a proof that the standalone storage-free verifier accepts against
// it. (The trie tests cover inclusion-proof byte correctness exhaustively; here the focus is
// the RPC plumbing and that the served root equals the signed header root.)
func TestStateRoot_ProofRPC(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	ledgerApi := api.NewLedgerApi(z)

	activateStateRoot(t, z)
	z.InsertMomentumsTo(35)

	m, err := ledgerApi.GetFrontierMomentum()
	if err != nil {
		t.Fatal(err)
	}
	if m.StateRoot.IsZero() {
		t.Fatalf("frontier momentum has a zero StateRoot")
	}

	// getStateRoot returns the header's root.
	root, err := ledgerApi.GetStateRoot(m.Height)
	if err != nil {
		t.Fatalf("GetStateRoot: %v", err)
	}
	if root != m.StateRoot {
		t.Fatalf("getStateRoot %v != header StateRoot %v", root, m.StateRoot)
	}

	// getProof returns the root and a proof that verifies with the standalone verifier.
	absent := []byte{0x09, 0x11, 0x22, 0x33}
	resp, err := ledgerApi.GetProof(m.Height, absent)
	if err != nil {
		t.Fatalf("GetProof: %v", err)
	}
	if resp.Root != m.StateRoot {
		t.Fatalf("proof root %v != header StateRoot %v", resp.Root, m.StateRoot)
	}
	if resp.Value != nil {
		t.Fatalf("absent key returned a value: %x", resp.Value)
	}
	ok, err := trie.VerifyAbsence(resp.Root, absent, resp.Proof)
	if err != nil || !ok {
		t.Fatalf("RPC absence proof failed against header root: ok=%v err=%v", ok, err)
	}

	// Height 0 is rejected.
	if _, err := ledgerApi.GetStateRoot(0); err == nil {
		t.Fatalf("GetStateRoot(0) should error")
	}
}

// TestStateRoot_InactiveStaysV2 confirms that without the spork, momentums stay version 2 with
// an empty StateRoot — the pre-activation invariant the verifier enforces.
func TestStateRoot_InactiveStaysV2(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	ledgerApi := api.NewLedgerApi(z)

	z.InsertMomentumsTo(10)

	m, err := ledgerApi.GetFrontierMomentum()
	if err != nil {
		t.Fatal(err)
	}
	if m.Version == nom.StateRootMomentumVersion {
		t.Fatalf("momentum is version 3 without the spork active")
	}
	if !m.StateRoot.IsZero() {
		t.Fatalf("pre-activation momentum has a non-zero StateRoot: %v", m.StateRoot)
	}
}

// TestStateRoot_RootsAndProofsAtEveryHeight checks, at every height of
// a chain that carries sends, that the stored state root equals the
// root computed from the enumerated state store under the fold rule,
// and that every proof the node serves verifies against the header
// root.
func TestStateRoot_RootsAndProofsAtEveryHeight(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	ledgerApi := api.NewLedgerApi(z)

	activateStateRoot(t, z)
	for i := 0; i < 10; i++ {
		z.InsertSendBlock(&nom.AccountBlock{
			Address:       g.User1.Address,
			ToAddress:     g.User2.Address,
			TokenStandard: types.ZnnTokenStandard,
			Amount:        big.NewInt(int64(i+1) * g.Zexp),
		}, nil, mock.SkipVmChanges)
		z.InsertNewMomentum()
	}

	frontier, err := z.Chain().GetFrontierMomentumStore().GetFrontierMomentum()
	if err != nil {
		t.Fatal(err)
	}

	balanceKey := func(a types.Address, zts types.ZenonTokenStandard) []byte {
		return common.JoinBytes([]byte{0x03}, a.Bytes(), []byte{0x03}, zts.Bytes())
	}
	keys := [][]byte{
		balanceKey(g.User1.Address, types.ZnnTokenStandard),
		balanceKey(g.User1.Address, types.QsrTokenStandard),
		balanceKey(g.User2.Address, types.ZnnTokenStandard),
		balanceKey(g.User2.Address, types.QsrTokenStandard),
		{0x09, 0x11, 0x22, 0x33},
	}

	const accountSubPrefixIndex = 21
	rootChecked, proofChecked, presentSeen := 0, 0, 0
	for h := uint64(1); h <= frontier.Height; h++ {
		m, err := z.Chain().GetFrontierMomentumStore().GetMomentumByHeight(h)
		if err != nil || m == nil {
			t.Fatalf("GetMomentumByHeight(%d) = %v, %v", h, m, err)
		}

		ms := z.Chain().GetMomentumStore(m.Identifier())
		it, ok := ms.(interface {
			NewIterator(prefix []byte) db.StorageIterator
		})
		if !ok {
			t.Fatalf("height %d: momentum store has no NewIterator", h)
		}
		var paths []trie.Path
		var values [][]byte
		iter := it.NewIterator([]byte{0x03})
		for iter.Next() {
			key := iter.Key()
			if len(key) <= accountSubPrefixIndex {
				continue
			}
			if sub := key[accountSubPrefixIndex]; sub != 0x03 && sub != 0x04 {
				continue
			}
			if len(iter.Value()) == 0 {
				continue
			}
			paths = append(paths, trie.Path(types.NewHash(key)))
			values = append(values, append([]byte(nil), iter.Value()...))
		}
		if err := iter.Error(); err != nil {
			t.Fatalf("height %d: iterator: %v", h, err)
		}
		iter.Release()

		want, err := trie.RootOfLeaves(paths, values)
		if err != nil {
			t.Fatalf("height %d: RootOfLeaves: %v", h, err)
		}
		got, err := z.Chain().StateRoot(m.Identifier())
		if err != nil {
			t.Fatalf("height %d: StateRoot: %v", h, err)
		}
		if got != want {
			t.Fatalf("height %d: stored root %v != root of %d enumerated leaves %v", h, got, len(paths), want)
		}
		rootChecked++

		if m.Version != nom.StateRootMomentumVersion {
			continue
		}

		root, err := ledgerApi.GetStateRoot(h)
		if err != nil || root != m.StateRoot {
			t.Fatalf("height %d: GetStateRoot = %v, %v; header root %v", h, root, err, m.StateRoot)
		}
		for _, key := range keys {
			resp, err := ledgerApi.GetProof(h, key)
			if err != nil {
				t.Fatalf("height %d: GetProof(%x): %v", h, key, err)
			}
			if resp.Root != m.StateRoot {
				t.Fatalf("height %d: proof root %v != header root %v", h, resp.Root, m.StateRoot)
			}
			var ok bool
			if resp.Value != nil {
				ok, err = trie.VerifyProof(m.StateRoot, key, resp.Value, resp.Proof)
				presentSeen++
			} else {
				ok, err = trie.VerifyAbsence(m.StateRoot, key, resp.Proof)
			}
			if err != nil || !ok {
				t.Fatalf("height %d: proof for %x does not verify: ok=%v err=%v", h, key, ok, err)
			}
			proofChecked++
		}
	}
	if rootChecked == 0 || proofChecked == 0 || presentSeen == 0 {
		t.Fatalf("checked %d roots, %d proofs, %d present-key proofs; want all non-zero", rootChecked, proofChecked, presentSeen)
	}
}

// TestStateRoot_ProofRPCRefusesTreeOffHeader asserts getProof refuses a
// proof that does not verify against the momentum header's StateRoot,
// here from a tree whose frontier version was rebuilt from a different
// write-set.
func TestStateRoot_ProofRPCRefusesTreeOffHeader(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	ledgerApi := api.NewLedgerApi(z)

	activateStateRoot(t, z)
	z.InsertMomentumsTo(35)

	m, err := z.Chain().GetFrontierMomentumStore().GetFrontierMomentum()
	common.FailIfErr(t, err)
	common.Expect(t, m.Version, nom.StateRootMomentumVersion)

	key := common.JoinBytes([]byte{0x03}, g.User1.Address.Bytes(), []byte{0x03}, []byte("not-a-token"))
	patch := db.NewPatch()
	patch.Put(key, []byte{0x01})
	insert := z.Chain().AcquireInsert("test: rebuild the frontier version off the header")
	common.FailIfErr(t, z.Chain().TruncateStateTreeTo(insert, m.Previous()))
	common.FailIfErr(t, z.Chain().UpdateStateTree(insert, &nom.DetailedMomentum{Momentum: m}, patch))
	insert.Unlock()

	if _, err := ledgerApi.GetProof(m.Height, key); err != api.ErrStateProofMismatch {
		t.Fatalf("GetProof = %v, want ErrStateProofMismatch", err)
	}
}

// TestStateRoot_FreshSyncLatchesAtActivation syncs a second node across
// the activation of the state-root spork: its tree stays not ready
// until the spork is active, and latches inside the insert that
// activates it, so the next momentum finds the tree ready.
func TestStateRoot_FreshSyncLatchesAtActivation(t *testing.T) {
	a := mock.NewMockZenon(t)
	defer a.StopPanic()
	activateStateRoot(t, a)
	for i := 0; i < 5; i++ {
		a.InsertSendBlock(&nom.AccountBlock{
			Address:       g.User1.Address,
			ToAddress:     g.User2.Address,
			TokenStandard: types.ZnnTokenStandard,
			Amount:        big.NewInt(int64(i+1) * g.Zexp),
		}, nil, mock.SkipVmChanges)
		a.InsertNewMomentum()
	}
	top, err := a.Chain().GetFrontierMomentumStore().GetFrontierMomentum()
	common.FailIfErr(t, err)
	common.Expect(t, top.Version, nom.StateRootMomentumVersion)

	list, err := embedded.NewSporkApi(a).GetAll(0, 10)
	common.FailIfErr(t, err)
	var enforcement uint64
	for _, s := range list.List {
		if s.Name == "state-root" {
			enforcement = s.EnforcementHeight
		}
	}
	if enforcement <= 1 || enforcement >= 30 {
		t.Fatalf("state-root enforcement height = %d, want within (1, 30)", enforcement)
	}

	// The momentum at height h is momentums[h-2].
	momentums := make([]*nom.DetailedMomentum, 0, top.Height-1)
	for h := uint64(2); h <= top.Height; h++ {
		m, err := a.Chain().GetFrontierMomentumStore().GetMomentumByHeight(h)
		common.FailIfErr(t, err)
		detailed, err := a.Chain().GetFrontierMomentumStore().PrefetchMomentum(m)
		common.FailIfErr(t, err)
		momentums = append(momentums, detailed)
	}

	b := mock.NewMockZenon(t)
	defer b.StopPanic()
	bridge := protocol.NewChainBridge(b.Chain(), b.Consensus(), b.Verifier(), vm.NewSupervisor(b.Chain(), b.Consensus()))

	_, err = bridge.InsertChain(momentums[:enforcement-2])
	common.FailIfErr(t, err)
	expectNotReady := func() {
		t.Helper()
		common.Expect(t, b.Chain().StateTreeReady(), false)
		if _, err := b.Chain().StateRoot(types.HashHeight{Height: enforcement - 1}); err != chain.ErrStateTreeNotReady {
			t.Fatalf("StateRoot before activation = %v, want ErrStateTreeNotReady", err)
		}
	}
	expectNotReady()
	// Longer than the build's idle pause, so the build has caught up
	// and is idle.
	time.Sleep(1500 * time.Millisecond)
	expectNotReady()

	_, err = bridge.InsertChain(momentums[enforcement-2:])
	common.FailIfErr(t, err)
	common.Expect(t, b.Chain().GetFrontierMomentumStore().Identifier(), top.Identifier())
	common.Expect(t, b.Chain().StateTreeReady(), true)
	root, err := b.Chain().StateRoot(top.Identifier())
	common.FailIfErr(t, err)
	common.Expect(t, root, top.StateRoot)
	rootA, err := a.Chain().StateRoot(top.Identifier())
	common.FailIfErr(t, err)
	common.Expect(t, root, rootA)
}
