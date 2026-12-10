package tests

import (
	"testing"

	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/rpc/api"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
)

// A domain-1 input refused after the domain checks takes neither a
// global index nor a momentum ordinal: the accepted inputs around it in
// one momentum carry consecutive indices and ordinals.
func TestSettlement_InputRecord_RefusedInputConsumesNoIndexOrOrdinal(t *testing.T) {
	z := newSettlementZenon(t)
	registerDomains(t, z, 1)
	target := types.Hash{0x07}
	send := func(from types.Address, plasmaLimit uint64) *common.Expecter {
		return z.CallContract(callL2Step(from, types.ZnnTokenStandard, 0, 1, target, plasmaLimit, nil))
	}

	first, refused, second := send(g.User1.Address, 0), send(g.User2.Address, constants.MaxInputGas+1), send(g.User3.Address, 0)
	z.InsertNewMomentum()
	z.InsertNewMomentum()
	first.Error(t, nil)
	refused.Error(t, constants.ErrForbiddenParam)
	second.Error(t, nil)

	if got := inputCounterOf(t, z); got != 2 {
		t.Fatalf("input counter %d want 2", got)
	}
	o0, o1 := ordinalOf(t, z, 1, 0), ordinalOf(t, z, 1, 1)
	if o0.GlobalInputIndex != 0 || o1.GlobalInputIndex != 1 {
		t.Fatalf("global indices %d %d want 0 1", o0.GlobalInputIndex, o1.GlobalInputIndex)
	}
	if sendMomentumHeight(t, z, o0.SourceAccountBlockHash) != sendMomentumHeight(t, z, o1.SourceAccountBlockHash) {
		t.Fatal("the two accepted sends are not in one momentum")
	}
	tail := callL2Tail(target, 0, types.ZeroHash, 0, nil)
	config := types.NewHash(domainRecordOf(t, z, 1).RuntimeConfig)
	chain := expectInputRecordWith(t, z, 1, 0, types.ZeroHash, definition.InputKindCallL2, tail, 0, 0, config)
	expectInputRecordWith(t, z, 1, 1, chain, definition.InputKindCallL2, tail, 0, 1, config)
}

// A chunked input takes the momentum of its finalize send, not that of
// its start or chunk sends, so it shares an ordinal sequence with an
// input confirmed by the same momentum.
func TestSettlement_InputRecord_ChunkedInputTakesFinalizeMomentum(t *testing.T) {
	z := newChunkedZenon(t)
	finalizer, caller := g.User1.Address, g.User2.Address
	payload := chunkedPayload(100)
	startChunked(t, z, finalizer, chunkedPayloadHash, 100)
	sendChunks(t, z, finalizer, chunkedPayloadHash, payload, 0)

	target := types.Hash{0x07}
	finalize := z.CallContract(chunkedFinalizeStep(finalizer, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, 300))
	call := z.CallContract(callL2Step(caller, types.ZnnTokenStandard, 0, chunkedDomain, target, 0, nil))
	z.InsertNewMomentum()
	z.InsertNewMomentum()
	finalize.Error(t, nil)
	call.Error(t, nil)

	o := []*definition.DomainInputOrdinal{ordinalOf(t, z, chunkedDomain, 0), ordinalOf(t, z, chunkedDomain, 1)}
	if sendMomentumHeight(t, z, o[0].SourceAccountBlockHash) != sendMomentumHeight(t, z, o[1].SourceAccountBlockHash) {
		t.Fatal("the finalize send and the CallL2 send are not in one momentum")
	}
	chunkedPos := 0
	if send, err := api.NewLedgerApi(z).GetAccountBlockByHash(o[1].SourceAccountBlockHash); err != nil {
		t.Fatal(err)
	} else if send.Address == finalizer {
		chunkedPos = 1
	}
	finalizeTail := chunkedFinalizeTail(target, 5000, chunkedPayloadHash, 100, chunksHashOf(payload))
	callTail := callL2Tail(target, 0, types.ZeroHash, 0, nil)
	config := types.NewHash(domainRecordOf(t, z, chunkedDomain).RuntimeConfig)
	chain := types.ZeroHash
	for pos := 0; pos < 2; pos++ {
		kind, tail, fee := definition.InputKindCallL2, callTail, int64(0)
		if pos == chunkedPos {
			kind, tail, fee = definition.InputKindChunkedInputFinalize, finalizeTail, 300
		}
		chain = expectInputRecordWith(t, z, chunkedDomain, uint64(pos), chain, kind, tail, fee, uint32(pos), config)
	}
}
