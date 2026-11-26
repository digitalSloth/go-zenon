package tests

import (
	"errors"
	"fmt"
	"math/big"
	"testing"

	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/light"
	"github.com/zenon-network/go-zenon/rpc/api"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/zenon/mock"
)

// ledgerReader is the part of the ledger API the light client calls.
type ledgerReader interface {
	GetMomentumByHash(hash types.Hash) (*api.Momentum, error)
	GetMomentumHeaders(height, count uint64) (*api.SignedMomentumHeaderList, error)
	GetProducerSchedule(momentumHash types.Hash) (*api.ProducerSchedule, error)
	GetProof(height uint64, key []byte) (*api.StateProof, error)
}

// proveWithLightClient trusts only the checkpoint hash. Through node it
// advances the chain of trust one tick per hop until it holds the
// schedule of the tick after target's, proves target final, proves
// block is in it, and returns the value at key that node proves at
// target. It returns the first error any check returns.
func proveWithLightClient(p light.Params, node ledgerReader, checkpoint, target types.Hash, block *nom.AccountBlock, key []byte) (value []byte, hops int, err error) {
	cm, err := node.GetMomentumByHash(checkpoint)
	if err != nil {
		return nil, 0, err
	}
	if cm == nil {
		return nil, 0, errors.New("checkpoint momentum not found")
	}
	nextTick, next, err := light.Checkpoint(p, checkpoint, cm.SignedHeader())
	if err != nil {
		return nil, 0, err
	}
	source, nextHeight := checkpoint, cm.Height+1

	tm, err := node.GetMomentumByHash(target)
	if err != nil {
		return nil, 0, err
	}
	if tm == nil {
		return nil, 0, errors.New("target momentum not found")
	}
	targetTick, _, err := p.TickSlot(tm.TimestampUnix)
	if err != nil {
		return nil, 0, err
	}

	schedules := make(map[uint64]*light.TrustedSchedule)
	window := 3 * p.NodeCount
	for {
		ps, err := node.GetProducerSchedule(source)
		if err != nil {
			return nil, hops, err
		}
		if ps == nil {
			return nil, hops, errors.New("producer schedule not found")
		}
		ts, err := light.VerifySchedule(p, &nom.ProducerSchedule{Tick: ps.Tick, Producers: ps.Producers}, next)
		if err != nil {
			return nil, hops, err
		}
		schedules[ts.Tick()] = ts
		if ts.Tick() == targetTick+1 {
			break
		}

		list, err := node.GetMomentumHeaders(nextHeight, window)
		if err != nil {
			return nil, hops, err
		}
		var run []*nom.SignedMomentumHeader
		for _, h := range list.List {
			if h == nil {
				return nil, hops, errors.New("null header")
			}
			tick, _, err := p.TickSlot(h.TimestampUnix)
			if err != nil {
				return nil, hops, err
			}
			if tick >= nextTick {
				run = append(run, h)
			}
		}
		if len(run) == 0 {
			return nil, hops, errors.New("no header of the next tick")
		}
		if tick, _, _ := p.TickSlot(run[0].TimestampUnix); tick != nextTick {
			return nil, hops, fmt.Errorf("first header is of tick %d, want %d", tick, nextTick)
		}
		if next, err = light.NextScheduleHash(p, ts, run); err != nil {
			return nil, hops, err
		}
		source = run[0].Hash
		later := false
		for _, h := range run {
			if tick, _, _ := p.TickSlot(h.TimestampUnix); tick > nextTick {
				nextHeight, later = h.Height, true
				break
			}
		}
		if !later {
			return nil, hops, errors.New("no header of a later tick")
		}
		nextTick++
		hops++
	}

	list, err := node.GetMomentumHeaders(tm.Height, window)
	if err != nil {
		return nil, hops, err
	}
	if len(list.List) == 0 || list.List[0] == nil || list.List[0].Hash != target {
		return nil, hops, errors.New("headers do not start at the target")
	}
	if _, err := light.VerifyFinal(p, schedules, list.List); err != nil {
		return nil, hops, err
	}
	if err := light.VerifyAccountBlock(list.List[0], tm.Content, block); err != nil {
		return nil, hops, err
	}
	proof, err := node.GetProof(tm.Height, key)
	if err != nil {
		return nil, hops, err
	}
	if err := light.VerifyState(list.List[0], key, proof.Value, proof.Proof); err != nil {
		return nil, hops, err
	}
	return proof.Value, hops, nil
}

// lyingLedger answers like the node it wraps except for one lie, and
// copies every object it changes.
type lyingLedger struct {
	*api.LedgerApi
	lie          string
	forgedHeight uint64
	target       types.Hash
}

func (l *lyingLedger) GetMomentumHeaders(height, count uint64) (*api.SignedMomentumHeaderList, error) {
	list, err := l.LedgerApi.GetMomentumHeaders(height, count)
	if err != nil || l.lie != "header" {
		return list, err
	}
	out := &api.SignedMomentumHeaderList{Count: list.Count, List: append([]*nom.SignedMomentumHeader(nil), list.List...)}
	for i, h := range out.List {
		if h.Height == l.forgedHeight {
			c := *h
			c.PublicKey = g.Pillar4.Public
			c.Signature = g.Pillar4.Sign(c.Hash.Bytes())
			out.List[i] = &c
		}
	}
	return out, nil
}

func (l *lyingLedger) GetProducerSchedule(hash types.Hash) (*api.ProducerSchedule, error) {
	s, err := l.LedgerApi.GetProducerSchedule(hash)
	if err != nil || s == nil || l.lie != "schedule" {
		return s, err
	}
	out := *s
	out.Producers = append([]types.Address(nil), s.Producers...)
	for i := 1; i < len(out.Producers); i++ {
		if out.Producers[i] != out.Producers[0] {
			out.Producers[0], out.Producers[i] = out.Producers[i], out.Producers[0]
			break
		}
	}
	return &out, nil
}

func (l *lyingLedger) GetMomentumByHash(hash types.Hash) (*api.Momentum, error) {
	m, err := l.LedgerApi.GetMomentumByHash(hash)
	if err != nil || m == nil || l.lie != "content" || hash != l.target {
		return m, err
	}
	inner := *m.Momentum
	inner.Content = append(nom.MomentumContent(nil), m.Content[1:]...)
	out := *m
	out.Momentum = &inner
	return &out, nil
}

func (l *lyingLedger) GetProof(height uint64, key []byte) (*api.StateProof, error) {
	if l.lie == "proof" {
		return l.LedgerApi.GetProof(height-1, key)
	}
	return l.LedgerApi.GetProof(height, key)
}

func TestLightClient_EndToEnd(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	activateStateRoot(t, z)

	var checkpoint *nom.Momentum
	for h := uint64(2); checkpoint == nil; h++ {
		if m := scheduleMomentumAt(t, z, h); m.Version >= nom.StateRootMomentumVersion {
			checkpoint = m
		}
	}
	genesis := genesisUnix(z)
	startTick := tickOf(genesis, checkpoint.TimestampUnix)

	for tickOf(genesis, frontierOf(t, z).TimestampUnix) < startTick+3 {
		insertOneMomentum(t, z)
	}
	send := z.InsertSendBlock(&nom.AccountBlock{
		Address:       g.User1.Address,
		ToAddress:     g.User2.Address,
		TokenStandard: types.ZnnTokenStandard,
		Amount:        big.NewInt(10 * g.Zexp),
	}, nil, mock.SkipVmChanges)
	insertOneMomentum(t, z)
	final := frontierOf(t, z)
	listed := false
	for _, e := range final.Content {
		listed = listed || *e == send.Header()
	}
	if !listed {
		t.Fatal("the send block is not in the target momentum's content")
	}
	insertMomentumsTo(t, z, final.Height+2*uint64(constants.ConsensusConfig.NodeCount))

	p := light.Params{
		ChainIdentifier: z.Chain().ChainIdentifier(),
		GenesisUnix:     genesis,
		BlockTime:       uint64(constants.ConsensusConfig.BlockTime),
		NodeCount:       uint64(constants.ConsensusConfig.NodeCount),
	}
	key := common.JoinBytes([]byte{0x03}, g.User1.Address.Bytes(), []byte{0x03}, types.ZnnTokenStandard.Bytes())
	ledger := api.NewLedgerApi(z)

	balance, err := z.Chain().GetMomentumStore(final.Identifier()).GetAccountStore(g.User1.Address).GetBalance(types.ZnnTokenStandard)
	common.FailIfErr(t, err)
	value, hops, err := proveWithLightClient(p, ledger, checkpoint.Hash, final.Hash, send, key)
	if err != nil {
		t.Fatalf("true chain: %v", err)
	}
	if hops < 3 {
		t.Errorf("hops = %d, want at least 3", hops)
	}
	if string(value) != string(common.BigIntToBytes(balance)) {
		t.Errorf("value = %x, want %x", value, common.BigIntToBytes(balance))
	}

	before := scheduleMomentumAt(t, z, final.Height-1)
	if before.Version < nom.StateRootMomentumVersion || before.StateRoot == final.StateRoot {
		t.Fatalf("momentum %d must be version 3 with a state root other than the target's", before.Height)
	}
	forgedHeight := uint64(0)
	for h := checkpoint.Height + 1; forgedHeight == 0; h++ {
		if tickOf(genesis, scheduleMomentumAt(t, z, h).TimestampUnix) == startTick+1 {
			forgedHeight = h
		}
	}

	for _, c := range []struct {
		lie  string
		want error
	}{
		{"header", light.ErrNotScheduled},
		{"schedule", light.ErrScheduleHash},
		{"content", light.ErrContentHash},
		{"proof", light.ErrStateProof},
	} {
		liar := &lyingLedger{LedgerApi: ledger, lie: c.lie, forgedHeight: forgedHeight, target: final.Hash}
		if _, _, err := proveWithLightClient(p, liar, checkpoint.Hash, final.Hash, send, key); !errors.Is(err, c.want) {
			t.Errorf("%s lie: error = %v, want %v", c.lie, err, c.want)
		}
	}
}
