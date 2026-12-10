package tests

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"testing"

	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/rpc/api"
	"github.com/zenon-network/go-zenon/rpc/api/embedded"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
	"github.com/zenon-network/go-zenon/zenon/mock"
)

// expectRpcJson marshals got compactly and compares it with the golden
// JSON in want; whitespace in want is ignored.
func expectRpcJson(t *testing.T, got interface{}, err error, want string) {
	t.Helper()
	common.FailIfErr(t, err)
	gotBytes, mErr := json.Marshal(got)
	common.FailIfErr(t, mErr)
	var compact bytes.Buffer
	if cErr := json.Compact(&compact, []byte(want)); cErr != nil {
		t.Fatalf("invalid golden JSON: %v\n%s", cErr, want)
	}
	if string(gotBytes) != compact.String() {
		t.Fatalf("JSON mismatch\n got: %s\nwant: %s", gotBytes, compact.String())
	}
}

func rpcFrontierHeight(t *testing.T, z mock.MockZenon) uint64 {
	t.Helper()
	m, err := z.Chain().GetFrontierMomentumStore().GetFrontierMomentum()
	common.FailIfErr(t, err)
	return m.Height
}

func TestSettlementRpc_EmptyBeforeActivation(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	a := embedded.NewSettlementApi(z)

	d1, err := a.GetDomainInfo(1)
	expectRpcJson(t, d1, err, `null`)
	d0, err := a.GetDomainInfo(0)
	expectRpcJson(t, d0, err, `null`)
	all, err := a.GetAllDomains(0, 10)
	expectRpcJson(t, all, err, `{"count":0,"list":[]}`)
	b, err := a.GetBatch(1, 0)
	expectRpcJson(t, b, err, `null`)
	bs, err := a.GetBatches(1, 0, 10)
	expectRpcJson(t, bs, err, `{"count":0,"list":[]}`)
	dr, err := a.GetChunkedInputRecord(1, g.User1.Address, types.Hash{0x01})
	expectRpcJson(t, dr, err, `null`)
	drs, err := a.GetChunkedInputRecordsByCaller(1, g.User1.Address, 0, 10)
	expectRpcJson(t, drs, err, `{"count":0,"list":[]}`)
	ps, err := a.GetPauseState()
	expectRpcJson(t, ps, err, `{"global":{"submitPaused":false,"relayPaused":false,"submitEndHeight":0,"relayEndHeight":0},"domains":[]}`)
	pc, err := a.GetPeripheryConfig()
	expectRpcJson(t, pc, err, `null`)
	es, err := a.GetExecutorSet()
	expectRpcJson(t, es, err, `{"count":0,"list":[]}`)
	fi, err := a.GetFeeInfo()
	expectRpcJson(t, fi, err, `{"totalFeesCollected":"0","totalFeesBurned":"0","totalFeesCredited":"0","totalRewardsCollected":"0","pendingEpochHead":null}`)
	ai, err := a.GetAssetInfo(1, assetIdFor(types.ZnnTokenStandard))
	expectRpcJson(t, ai, err, `null`)
	rq, err := a.GetReleaseQueue(1, 0, 10)
	expectRpcJson(t, rq, err, `{"head":0,"tail":0,"count":0,"list":[]}`)
	op, err := a.IsOutboxProcessed(types.Hash{0x01})
	expectRpcJson(t, op, err, `false`)
	tc, err := a.GetTimeChallengesInfo()
	expectRpcJson(t, tc, err, `{"count":0,"list":[]}`)
}

func TestSettlementRpc_Domains(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	constants.MinAdministratorDelay = 20
	a := embedded.NewSettlementApi(z)

	registerDomains(t, z, 1, 2)
	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), nil)
	advanceMomentums(t, z, constants.MinSoftDelay)
	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), nil)
	settlementCall(t, z, pauseStep(g.User5.Address, 1, false, definition.PauseScopeSubmit, true), nil)
	settlementCall(t, z, pauseStep(g.User5.Address, 2, false, definition.PauseScopeRelay, true), nil)

	domain := func(id uint32, submitPaused, relayPaused bool, modes string) string {
		pause, err := definition.GetDomainPauseState(settlementStorage(t, z), id)
		common.FailIfErr(t, err)
		return fmt.Sprintf(`{
			"domainId": %d,
			"domainClass": %d,
			"runtimeKind": %d,
			"stfSpecHash": %q,
			"genesisStateRoot": %q,
			"runtimeConfig": %q,
			"inputSource": %d,
			"execProfile": %d,
			"foreignProfile": %d,
			"profileConfig": "",
			"chainBinding": "",
			"proposerPolicy": %d,
			"finalityModel": %d,
			"status": %d,
			"backlogSinceHeight": %d,
			"activationHeight": %d,
			"withdrawalDelay": %d,
			"runtimeUpgradeDelay": %d,
			"approvedDAModes": %s,
			"pauseState": {"submitPaused": %t, "relayPaused": %t, "submitEndHeight": %d, "relayEndHeight": %d},
			"inputCursor": {"consumedInputCount": 0, "nextBatchId": 0},
			"receivedInputCount": 0,
			"inputChainHead": %q
		}`, id, definition.DomainClassExecution, definition.RuntimeKindWASM,
			domainRecordOf(t, z, id).StfSpecHash.String(), types.ZeroHash.String(), base64.StdEncoding.EncodeToString(encodedRuntimeConfig(nil)),
			definition.InputSourceL1Native, definition.ExecProfileAttestation, definition.ForeignProfileNone,
			definition.ProposerPolicySingle, definition.FinalityModelDelay, definition.DomainStatusActive,
			domainRecordOf(t, z, id).BacklogSinceHeight, domainRecordOf(t, z, id).ActivationHeight,
			constants.WithdrawalDelayMin, domainConfigOf(t, z, id).RuntimeUpgradeDelay, modes,
			submitPaused, relayPaused, pause.EndHeight(definition.PauseScopeSubmit), pause.EndHeight(definition.PauseScopeRelay), types.ZeroHash.String())
	}
	domain1 := domain(1, true, false, `[0]`)
	domain2 := domain(2, false, true, `[0]`)

	d1, err := a.GetDomainInfo(1)
	expectRpcJson(t, d1, err, domain1)
	d2, err := a.GetDomainInfo(2)
	expectRpcJson(t, d2, err, domain2)
	d0, err := a.GetDomainInfo(0)
	expectRpcJson(t, d0, err, `null`)
	d3, err := a.GetDomainInfo(3)
	expectRpcJson(t, d3, err, `null`)

	p0, err := a.GetAllDomains(0, 1)
	expectRpcJson(t, p0, err, fmt.Sprintf(`{"count":2,"list":[%s]}`, domain1))
	p1, err := a.GetAllDomains(1, 1)
	expectRpcJson(t, p1, err, fmt.Sprintf(`{"count":2,"list":[%s]}`, domain2))
	p2, err := a.GetAllDomains(2, 1)
	expectRpcJson(t, p2, err, `{"count":2,"list":[]}`)
	zero, err := a.GetAllDomains(0, 0)
	expectRpcJson(t, zero, err, `{"count":2,"list":[]}`)
	if _, err := a.GetAllDomains(0, api.RpcMaxPageSize+1); err != api.ErrPageSizeParamTooBig {
		t.Fatalf("expected ErrPageSizeParamTooBig, got %v", err)
	}

	endHeight := func(id uint32, scope uint8) uint64 {
		pause, err := definition.GetDomainPauseState(settlementStorage(t, z), id)
		common.FailIfErr(t, err)
		return pause.EndHeight(scope)
	}
	ps, err := a.GetPauseState()
	expectRpcJson(t, ps, err, fmt.Sprintf(`{
		"global": {"submitPaused": false, "relayPaused": false, "submitEndHeight": 0, "relayEndHeight": 0},
		"domains": [
			{"domainId": 1, "status": 0, "submitPaused": true, "relayPaused": false, "submitEndHeight": %d, "relayEndHeight": 0},
			{"domainId": 2, "status": 0, "submitPaused": false, "relayPaused": true, "submitEndHeight": 0, "relayEndHeight": %d}
		]
	}`, endHeight(1, definition.PauseScopeSubmit), endHeight(2, definition.PauseScopeRelay)))
}

// batchesFixture returns the withdrawal fixture plus a second batch
// (id 1) chained on batch 0.
func batchesFixture(t *testing.T) *withdrawalSetup {
	w := newWithdrawalZenon(t)
	w.finalize(t)
	settlementCall(t, w.z, depositStep(g.User2.Address, types.ZnnTokenStandard, 7, 1, types.Hash{0x07}, 5000), nil)
	commitment := batchCommitment(1, 1, 2, 2, hashFromByteForTest(0x51), hashFromByteForTest(0x52), g.User1.Address, znnDepositSummary(7))
	settlementCall(t, w.z, submitBatchStep(g.User1.Address, commitment), nil)
	return w
}

func TestSettlementRpc_Batches(t *testing.T) {
	w := batchesFixture(t)
	z := w.z
	a := embedded.NewSettlementApi(z)

	b0, err := definition.GetBatchEntry(settlementStorage(t, z), 1, 0)
	common.FailIfErr(t, err)
	b1, err := definition.GetBatchEntry(settlementStorage(t, z), 1, 1)
	common.FailIfErr(t, err)

	batch := func(e *definition.BatchEntry, finalized bool) string {
		return fmt.Sprintf(`{
			"domainId": 1,
			"batchId": %d,
			"protocolVersion": 2,
			"firstInputSeq": %d,
			"lastInputSeq": %d,
			"preStateRoot": %q,
			"postStateRoot": %q,
			"receiptRoot": %q,
			"outboxRoot": %q,
			"daHash": %q,
			"daMode": 0,
			"executorPillar": %q,
			"submittedAtHeight": %d,
			"finalizeAtHeight": %d,
			"assetFlowSummary": %q,
			"feeTotal": %q,
			"proofData": %q,
			"state": %d,
			"isFinalized": %t
		}`, e.BatchId, e.FirstInputSeq, e.LastInputSeq, e.PreStateRoot, e.PostStateRoot,
			e.ReceiptRoot, e.OutboxRoot, e.DaHash, g.Pillar1Name, e.SubmittedAtHeight,
			e.FinalizeAtHeight, base64Of(e.AssetFlowSummary), e.FeeTotal.String(), base64Of(e.ProofData), e.State, finalized)
	}

	if b0.BatchId != 0 || b1.BatchId != 1 || b1.FinalizeAtHeight <= b0.FinalizeAtHeight {
		t.Fatalf("unexpected fixture batches %+v %+v", b0, b1)
	}

	// batch 0 finalizes before batch 1
	if rpcFrontierHeight(t, z) < b0.FinalizeAtHeight {
		t.Fatal("expected batch 0 to be finalized at the fixture frontier")
	}

	list, err := a.GetBatches(1, 0, 1)
	expectRpcJson(t, list, err, fmt.Sprintf(`{"count":2,"list":[%s]}`, batch(b1, false)))
	list, err = a.GetBatches(1, 1, 1)
	expectRpcJson(t, list, err, fmt.Sprintf(`{"count":2,"list":[%s]}`, batch(b0, true)))
	list, err = a.GetBatches(1, 2, 1)
	expectRpcJson(t, list, err, `{"count":2,"list":[]}`)
	if _, err := a.GetBatches(1, 0, api.RpcMaxPageSize+1); err != api.ErrPageSizeParamTooBig {
		t.Fatalf("expected ErrPageSizeParamTooBig, got %v", err)
	}
	empty, err := a.GetBatches(9, 0, 10)
	expectRpcJson(t, empty, err, `{"count":0,"list":[]}`)

	one, err := a.GetBatch(1, 1)
	expectRpcJson(t, one, err, batch(b1, false))
	missing, err := a.GetBatch(1, 9)
	expectRpcJson(t, missing, err, `null`)

	z.InsertMomentumsTo(b1.FinalizeAtHeight - 1)
	one, err = a.GetBatch(1, 1)
	common.FailIfErr(t, err)
	if one.IsFinalized {
		t.Fatalf("expected batch 1 unfinalized at height %d", b1.FinalizeAtHeight-1)
	}
	z.InsertNewMomentum()
	one, err = a.GetBatch(1, 1)
	common.FailIfErr(t, err)
	if !one.IsFinalized {
		t.Fatalf("expected batch 1 finalized at height %d", b1.FinalizeAtHeight)
	}
	// the stored state is unchanged by finalization
	if one.State != definition.BatchStateSubmitted {
		t.Fatalf("expected the stored state %d, got %d", definition.BatchStateSubmitted, one.State)
	}
}

func base64Of(b []byte) string {
	out, _ := json.Marshal(b)
	return strings.Trim(string(out), `"`)
}

func TestSettlementRpc_Custody(t *testing.T) {
	w := newWithdrawalZenon(t)
	z := w.z
	a := embedded.NewSettlementApi(z)
	w.finalize(t)
	for i := range w.leaves {
		w.relay(t, i, nil)
	}

	storage := settlementStorage(t, z)
	entries := make([]*definition.ReleaseQueueEntry, 3)
	for i := range entries {
		e, err := definition.GetReleaseQueueEntry(storage, 1, uint64(i))
		common.FailIfErr(t, err)
		entries[i] = e
	}
	item := func(i int) string {
		e := entries[i]
		return fmt.Sprintf(`{"registrationIndex":%d,"recipient":%q,"assetId":%q,"amount":%q,"outboxId":%q}`,
			e.RegistrationIndex, e.Recipient.String(), e.AssetId.String(), e.Amount.String(), e.OutboxId.String())
	}

	q, err := a.GetReleaseQueue(1, 0, 2)
	expectRpcJson(t, q, err, fmt.Sprintf(`{"head":0,"tail":3,"count":3,"list":[%s,%s]}`, item(0), item(1)))
	q, err = a.GetReleaseQueue(1, 1, 2)
	expectRpcJson(t, q, err, fmt.Sprintf(`{"head":0,"tail":3,"count":3,"list":[%s]}`, item(2)))
	if _, err := a.GetReleaseQueue(1, 0, api.RpcMaxPageSize+1); err != api.ErrPageSizeParamTooBig {
		t.Fatalf("expected ErrPageSizeParamTooBig, got %v", err)
	}
	other, err := a.GetReleaseQueue(2, 0, 10)
	expectRpcJson(t, other, err, `{"head":0,"tail":0,"count":0,"list":[]}`)

	processed, err := a.IsOutboxProcessed(entries[0].OutboxId)
	expectRpcJson(t, processed, err, `true`)
	processed, err = a.IsOutboxProcessed(types.Hash{0x01})
	expectRpcJson(t, processed, err, `false`)

	znn := assetIdFor(types.ZnnTokenStandard)
	info, err := a.GetAssetInfo(1, znn)
	expectRpcJson(t, info, err, fmt.Sprintf(`{
		"domainId": 1,
		"assetId": %q,
		"maxBatchWithdrawal": "1000",
		"cumulativeDeposited": "150",
		"cumulativeCredited": "150",
		"totalDeposited": "150",
		"pendingWithdrawalReserve": "140",
		"totalReleased": "0"
	}`, znn.String()))
	unconfigured, err := a.GetAssetInfo(1, assetIdFor(types.QsrTokenStandard))
	expectRpcJson(t, unconfigured, err, `null`)

	settlementCall(t, z, releaseWithdrawalsStep(g.User1.Address, 1), nil)
	q, err = a.GetReleaseQueue(1, 0, 10)
	expectRpcJson(t, q, err, `{"head":3,"tail":3,"count":0,"list":[]}`)
	info, err = a.GetAssetInfo(1, znn)
	common.FailIfErr(t, err)
	if info.PendingWithdrawalReserve != "0" || info.TotalReleased != "140" {
		t.Fatalf("unexpected asset counters after release: %+v", info)
	}
}

func TestSettlementRpc_AssetInfoCreditStartsAtZero(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	constants.MinAdministratorDelay = 10
	a := embedded.NewSettlementApi(z)

	registerDomains(t, z, 1)
	znn := assetIdFor(types.ZnnTokenStandard)
	configureAsset(t, z, 1, znn)
	settlementCall(t, z, depositStep(g.User2.Address, types.ZnnTokenStandard, 100, 1, types.Hash{0x07}, 5000), nil)

	info, err := a.GetAssetInfo(1, znn)
	expectRpcJson(t, info, err, fmt.Sprintf(`{
		"domainId": 1,
		"assetId": %q,
		"maxBatchWithdrawal": "1000",
		"cumulativeDeposited": "100",
		"cumulativeCredited": "0",
		"totalDeposited": "100",
		"pendingWithdrawalReserve": "0",
		"totalReleased": "0"
	}`, znn.String()))
}

func TestSettlementRpc_ChunkedInputRecords(t *testing.T) {
	z := newChunkedExpiryZenon(t)
	a := embedded.NewSettlementApi(z)
	registerDomains(t, z, 2)
	u1, u2 := g.User1.Address, g.User2.Address
	hashA, hashB, hashC := types.Hash{0xA1}, types.Hash{0xA2}, types.Hash{0xA3}

	start := func(user types.Address, domain uint32, payloadHash types.Hash) {
		settlementCall(t, z, chunkedStartStep(user, domain, types.Hash{0x07}, 5000, payloadHash, 100, chunkCountOf(100)), nil)
	}
	start(u1, 1, hashB)
	start(u1, 1, hashA)
	start(u1, 2, hashC)
	start(u2, 1, hashA)

	record := func(caller types.Address, domain uint32, payloadHash types.Hash, expired bool) string {
		r, err := definition.GetChunkedInputRecord(settlementStorage(t, z), domain, caller, payloadHash)
		common.FailIfErr(t, err)
		return fmt.Sprintf(`{
			"domainId": %d,
			"caller": %q,
			"payloadHash": %q,
			"targetContract": %q,
			"plasmaLimit": 5000,
			"totalSize": 100,
			"chunkCount": %d,
			"startHeight": %d,
			"receivedCount": 0,
			"expiresAtHeight": %d,
			"isExpired": %t
		}`, domain, caller.String(), payloadHash.String(), r.TargetContract.String(), chunkCountOf(100),
			r.StartHeight, r.StartHeight+constants.ChunkedInputExpiryWindow, expired)
	}

	list, err := a.GetChunkedInputRecordsByCaller(1, u1, 0, 10)
	expectRpcJson(t, list, err, fmt.Sprintf(`{"count":2,"list":[%s,%s]}`,
		record(u1, 1, hashA, false), record(u1, 1, hashB, false)))
	page, err := a.GetChunkedInputRecordsByCaller(1, u1, 1, 1)
	expectRpcJson(t, page, err, fmt.Sprintf(`{"count":2,"list":[%s]}`, record(u1, 1, hashB, false)))
	if _, err := a.GetChunkedInputRecordsByCaller(1, u1, 0, api.RpcMaxPageSize+1); err != api.ErrPageSizeParamTooBig {
		t.Fatalf("expected ErrPageSizeParamTooBig, got %v", err)
	}
	none, err := a.GetChunkedInputRecordsByCaller(1, g.User3.Address, 0, 10)
	expectRpcJson(t, none, err, `{"count":0,"list":[]}`)

	advanceMomentums(t, z, constants.ChunkedInputExpiryWindow)
	list, err = a.GetChunkedInputRecordsByCaller(1, u1, 0, 10)
	expectRpcJson(t, list, err, fmt.Sprintf(`{"count":2,"list":[%s,%s]}`,
		record(u1, 1, hashA, true), record(u1, 1, hashB, true)))

	one, err := a.GetChunkedInputRecord(1, u2, hashA)
	expectRpcJson(t, one, err, record(u2, 1, hashA, true))
	missing, err := a.GetChunkedInputRecord(1, u2, types.Hash{0xEE})
	expectRpcJson(t, missing, err, `null`)
}

func TestSettlementRpc_NetworkState(t *testing.T) {
	z := newChunkedZenon(t)
	constants.MinAdministratorDelay = 10
	a := embedded.NewSettlementApi(z)

	registerExecutorFully(t, z, g.Pillar1.Address, g.User1.Address)
	completeChunked(t, z, g.User1.Address, chunkedPayloadHash)
	settlementCall(t, z, chunkedFinalizeStep(g.User1.Address, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, 300), nil)

	pc, err := a.GetPeripheryConfig()
	expectRpcJson(t, pc, err, `{"znnPerByteOfPayload":"3","znnPerByteOfState":"1","fallbackDelay":60}`)

	set, err := definition.GetExecutorSet(settlementStorage(t, z))
	common.FailIfErr(t, err)
	if len(set) != 1 {
		t.Fatalf("expected one executor, got %d", len(set))
	}
	es, err := a.GetExecutorSet()
	expectRpcJson(t, es, err, fmt.Sprintf(`{"count":1,"list":[{"pillarName":%q,"executorAddress":%q,"registrationHeight":%d,"status":0,"timedOut":false,"timedOutEpoch":0}]}`,
		g.Pillar1Name, g.User1.Address.String(), set[0].RegistrationHeight))

	fi, err := a.GetFeeInfo()
	expectRpcJson(t, fi, err, `{"totalFeesCollected":"300","totalFeesBurned":"0","totalFeesCredited":"0","totalRewardsCollected":"0","pendingEpochHead":null}`)
}

func timeChallengeByPrefix(t *testing.T, a *embedded.SettlementApi, prefix string) *embedded.SettlementTimeChallenge {
	t.Helper()
	list, err := a.GetTimeChallengesInfo()
	common.FailIfErr(t, err)
	var found *embedded.SettlementTimeChallenge
	for _, c := range list.List {
		if strings.HasPrefix(c.MethodName, prefix) {
			if found != nil {
				t.Fatalf("two challenges match %q", prefix)
			}
			found = c
		}
	}
	return found
}

func TestSettlementRpc_TimeChallenges(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	constants.MinAdministratorDelay = 20
	a := embedded.NewSettlementApi(z)
	registerDomains(t, z, 1)

	// 1. RegisterDomain challenge
	spec := phase1Domain(1)
	spec.RuntimeConfig = encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas-- })
	settlementCall(t, z, registerDomainStep(g.User5.Address, spec), nil)

	// 2. SetAssetConfig challenge, started last so the apply height
	// stays ahead of the frontier
	assetId := assetIdFor(types.ZnnTokenStandard)
	assetBlock := func() *nom.AccountBlock { return setAssetConfigStep(g.User5.Address, 1, assetId, big.NewInt(1000)) }
	settlementCall(t, z, assetBlock(), nil)

	domain := timeChallengeByPrefix(t, a, definition.SettlementRegisterDomainMethodName+"/1")
	asset := timeChallengeByPrefix(t, a, definition.SettlementSetAssetConfigMethodName+"/1/")
	if domain == nil || asset == nil {
		t.Fatalf("expected two pending challenges, got %+v %+v", domain, asset)
	}
	runtimeUpgradeDelay := domainConfigOf(t, z, 1).RuntimeUpgradeDelay
	if domain.DueHeight != domain.ChallengeStartHeight+runtimeUpgradeDelay {
		t.Fatalf("RegisterDomain dueHeight %d, start %d, delay %d", domain.DueHeight, domain.ChallengeStartHeight, runtimeUpgradeDelay)
	}
	if asset.DueHeight != asset.ChallengeStartHeight+constants.MinSoftDelay {
		t.Fatalf("SetAssetConfig dueHeight %d, start %d", asset.DueHeight, asset.ChallengeStartHeight)
	}
	for _, c := range []*embedded.SettlementTimeChallenge{domain, asset} {
		if c.ExpiresAtHeight != c.DueHeight+constants.ChallengeValidityWindow+1 || c.IsExpired {
			t.Fatalf("expected a live challenge expiring at dueHeight + window + 1, got %+v", c)
		}
	}
	if !strings.HasSuffix(asset.MethodName, assetId.String()) {
		t.Fatalf("expected the asset id in %q", asset.MethodName)
	}
	list, err := a.GetTimeChallengesInfo()
	common.FailIfErr(t, err)
	if list.Count != 2 || len(list.List) != 2 {
		t.Fatalf("expected 2 challenges, got %+v", list)
	}

	// 3. the apply is refused at dueHeight-1 and passes at dueHeight
	due := asset.DueHeight
	if rpcFrontierHeight(t, z) > due-2 {
		t.Fatalf("frontier %d is past dueHeight-2 = %d", rpcFrontierHeight(t, z), due-2)
	}
	z.InsertMomentumsTo(due - 2)
	probe := z.CallContract(assetBlock())
	z.InsertNewMomentum()
	apply := z.CallContract(assetBlock())
	z.InsertNewMomentum()
	z.InsertNewMomentum()
	probe.Error(t, constants.ErrTimeChallengeNotDue)
	apply.Error(t, nil)

	// 4. the applied entry is gone, the others stay
	if gone := timeChallengeByPrefix(t, a, definition.SettlementSetAssetConfigMethodName+"/1/"); gone != nil {
		t.Fatalf("expected the applied challenge to be omitted, got %+v", gone)
	}
	list, err = a.GetTimeChallengesInfo()
	common.FailIfErr(t, err)
	if list.Count != 1 || len(list.List) != 1 {
		t.Fatalf("expected 1 challenge, got %+v", list)
	}
	if timeChallengeByPrefix(t, a, definition.SettlementRegisterDomainMethodName+"/1") == nil {
		t.Fatal("expected the unapplied challenge to remain")
	}
}

func TestSettlementRpc_DomainInfoBacklogSinceAfterLapsedPause(t *testing.T) {
	z, _, _ := newFallbackZenon(t, 100000)
	a := embedded.NewSettlementApi(z)
	b := domainRecordOf(t, z, 1).BacklogSinceHeight
	if b == 0 {
		t.Fatal("expected a backlog")
	}
	constants.MaxPauseDuration = 20
	rpcSince := func() uint64 {
		t.Helper()
		info, err := a.GetDomainInfo(1)
		common.FailIfErr(t, err)
		return info.BacklogSinceHeight
	}

	if got := rpcSince(); got != b {
		t.Fatalf("expected backlogSinceHeight %d before any pause, got %d", b, got)
	}
	p := frontierHeight(t, z) + 3
	pauseAt(t, z, p, 1, false, definition.PauseScopeSubmit, true, nil)
	if got := rpcSince(); got != b {
		t.Fatalf("expected backlogSinceHeight %d while paused, got %d", b, got)
	}

	// The pause lapses at p + MaxPauseDuration without a call; the view
	// reports that end height, the stored record is untouched.
	e := p + constants.MaxPauseDuration
	z.InsertMomentumsTo(e)
	if got := rpcSince(); got != e {
		t.Fatalf("expected backlogSinceHeight %d after the lapse, got %d", e, got)
	}
	if stored := domainRecordOf(t, z, 1).BacklogSinceHeight; stored != b {
		t.Fatalf("expected the stored backlog height %d, got %d", b, stored)
	}
	list, err := a.GetAllDomains(0, 10)
	common.FailIfErr(t, err)
	if len(list.List) != 1 || list.List[0].BacklogSinceHeight != e {
		t.Fatalf("expected the list view to report %d, got %+v", e, list.List)
	}
}
