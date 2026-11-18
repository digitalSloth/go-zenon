package protocol_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/zenon-network/go-zenon/chain"
	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/trie"
	"github.com/zenon-network/go-zenon/protocol"
	"github.com/zenon-network/go-zenon/zenon/mock"
)

// treeFailingChain counts cache updates and, when failTree is set,
// fails every state-tree update with it.
type treeFailingChain struct {
	chain.Chain
	cacheUpdates int
	failTree     error
}

func (c *treeFailingChain) UpdateCache(insertLocker sync.Locker, detailed *nom.DetailedMomentum, changes db.Patch) error {
	c.cacheUpdates++
	return c.Chain.UpdateCache(insertLocker, detailed, changes)
}

func (c *treeFailingChain) UpdateStateTree(insertLocker sync.Locker, detailed *nom.DetailedMomentum, changes db.Patch) error {
	if c.failTree != nil {
		return c.failTree
	}
	return c.Chain.UpdateStateTree(insertLocker, detailed, changes)
}

func injectedTreeFailure() error {
	return fmt.Errorf("injected state-tree failure: %w", trie.ErrCorrupt)
}

// childOf fabricates a momentum without content on top of parent.
func childOf(parent *nom.Momentum, height uint64, timestamp int64) *nom.Momentum {
	m := &nom.Momentum{
		Version:         parent.Version,
		ChainIdentifier: parent.ChainIdentifier,
		Height:          height,
		PreviousHash:    parent.Hash,
		TimestampUnix:   uint64(timestamp),
	}
	m.Hash = m.ComputeHash()
	return m
}

func TestCreateMomentum_TreeFailureRollsCacheBack(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	z.InsertMomentumsTo(3)

	before, err := z.Chain().GetFrontierMomentumStore().GetFrontierMomentum()
	common.FailIfErr(t, err)
	next := childOf(before, before.Height+1, int64(before.TimestampUnix)+10)

	wrapper := &treeFailingChain{Chain: z.Chain(), failTree: injectedTreeFailure()}
	transaction := &nom.MomentumTransaction{Momentum: next, Changes: db.NewPatch()}
	protocol.NewBroadcaster(wrapper, nil).CreateMomentum(transaction, &nom.DetailedMomentum{Momentum: next})

	common.Expect(t, wrapper.cacheUpdates, 1)
	common.Expect(t, z.Chain().GetFrontierCacheStore().Identifier(), before.Identifier())
	common.Expect(t, z.Chain().GetFrontierMomentumStore().Identifier(), before.Identifier())
}

func TestCreateMomentum_StaleCandidateNeverReachesCache(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	z.InsertMomentumsTo(3)

	store := z.Chain().GetFrontierMomentumStore()
	before, err := store.GetFrontierMomentum()
	common.FailIfErr(t, err)
	parent, err := store.GetMomentumByHeight(before.Height - 1)
	common.FailIfErr(t, err)
	stale := childOf(parent, before.Height, int64(before.TimestampUnix)+1)
	if stale.Hash == before.Hash {
		t.Fatal("the stale candidate has the frontier's hash")
	}

	wrapper := &treeFailingChain{Chain: z.Chain()}
	transaction := &nom.MomentumTransaction{Momentum: stale, Changes: db.NewPatch()}
	protocol.NewBroadcaster(wrapper, nil).CreateMomentum(transaction, &nom.DetailedMomentum{Momentum: stale})

	common.Expect(t, wrapper.cacheUpdates, 0)
	common.Expect(t, z.Chain().GetFrontierCacheStore().Identifier(), before.Identifier())
	common.Expect(t, z.Chain().GetFrontierMomentumStore().Identifier(), before.Identifier())
}
