package tests

import (
	"encoding/json"
	"testing"

	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/rpc/api/embedded"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
)

func TestSettlementRpc_InputChainHeadFollowsAdmissionsPerDomain(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1, 2)
	znnAsset := assetIdFor(types.ZnnTokenStandard)
	configureAsset(t, z, 1, znnAsset)
	a := embedded.NewSettlementApi(z)
	target := types.Hash{0x07}

	headOf := func(domainId uint32) (string, json.RawMessage) {
		info, err := a.GetDomainInfo(domainId)
		common.FailIfErr(t, err)
		raw, err := json.Marshal(info)
		common.FailIfErr(t, err)
		var fields map[string]json.RawMessage
		common.FailIfErr(t, json.Unmarshal(raw, &fields))
		return info.InputChainHead.String(), fields["inputCursor"]
	}

	if head, _ := headOf(1); head != types.ZeroHash.String() {
		t.Fatalf("expected a zero head before any input, got %s", head)
	}

	settlementCall(t, z, depositStep(g.User1.Address, types.ZnnTokenStandard, 100, 1, target, 5000), nil)
	first := expectInputRecord(t, z, 1, 0, types.ZeroHash, definition.InputKindDeposit, depositTail(target, 5000, znnAsset, 100), 0)
	if head, _ := headOf(1); head != first.String() {
		t.Fatalf("head %s want %s", head, first)
	}
	if head, _ := headOf(2); head != types.ZeroHash.String() {
		t.Fatalf("domain 2 head %s, expected zero", head)
	}

	settlementCall(t, z, depositStep(g.User1.Address, types.ZnnTokenStandard, 5, 1, target, 5000), nil)
	second := expectInputRecord(t, z, 1, 1, first, definition.InputKindDeposit, depositTail(target, 5000, znnAsset, 5), 0)
	head, cursor := headOf(1)
	if head != second.String() {
		t.Fatalf("head %s want %s", head, second)
	}
	if string(cursor) != `{"consumedInputCount":0,"nextBatchId":0}` {
		t.Fatalf("cursor JSON %s", cursor)
	}

	page, err := a.GetAllDomains(0, 10)
	common.FailIfErr(t, err)
	byId := map[uint32]types.Hash{}
	for _, d := range page.List {
		byId[d.DomainId] = d.InputChainHead
	}
	if byId[1] != second || byId[2] != types.ZeroHash {
		t.Fatalf("domain list heads %v", byId)
	}
}
