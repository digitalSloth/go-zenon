package tests

import (
	"testing"

	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
	"github.com/zenon-network/go-zenon/zenon/mock"
)

func expectNoInputState(t *testing.T, z mock.MockZenon, index uint64) {
	t.Helper()
	if _, err := definition.GetAssignedIndexRecord(settlementStorage(t, z), chunkedDomain, index); err == nil {
		t.Fatalf("expected no assigned-index record at index %d", index)
	}
	if _, err := definition.GetDomainInputOrdinal(settlementStorage(t, z), chunkedDomain, index); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no input ordinal %d, got %v", index, err)
	}
}

func TestSettlement_ChunkedInput_StartAndChunkWriteNoInputState(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	total := uint64(constants.MaxChunkData + 100)
	payload := chunkedPayload(int(total))

	startChunked(t, z, user, chunkedPayloadHash, total)
	expectNoInputState(t, z, 0)
	sendChunks(t, z, user, chunkedPayloadHash, payload, 0, 1)
	expectNoInputState(t, z, 0)
	expectCounter(t, z, 0)
	expectFeesCollected(t, z, 0)

	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, int64(total)*3), nil)
	if _, err := definition.GetAssignedIndexRecord(settlementStorage(t, z), chunkedDomain, 0); err != nil {
		t.Fatalf("expected an assigned-index record after finalize, got %v", err)
	}
	if _, err := definition.GetDomainInputOrdinal(settlementStorage(t, z), chunkedDomain, 0); err != nil {
		t.Fatalf("expected an input ordinal after finalize, got %v", err)
	}
	expectNoInputState(t, z, 1)
}

func TestSettlement_ChunkedInput_FinalizeNamingOtherDomainKeepsRecord(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	registerDomains(t, z, 2)

	completeChunked(t, z, user, chunkedPayloadHash)
	settlementCall(t, z, chunkedFinalizeStep(user, 2, chunkedPayloadHash, types.ZnnTokenStandard, 300), constants.ErrDataNonExistent)
	expectChunkedRecord(t, z, user, chunkedPayloadHash)
	expectCounter(t, z, 0)
	expectFeesCollected(t, z, 0)
}

func TestSettlement_ChunkedInput_FinalizeOnPausedDomainKeepsRecord(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address

	completeChunked(t, z, user, chunkedPayloadHash)
	paused := phase1Domain(chunkedDomain)
	paused.Status = definition.DomainStatusPaused
	settlementCall(t, z, registerDomainStep(g.User5.Address, paused), nil)

	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, 300), constants.ErrForbiddenParam)
	expectChunkedRecord(t, z, user, chunkedPayloadHash)
	expectCounter(t, z, 0)
	expectFeesCollected(t, z, 0)
}
