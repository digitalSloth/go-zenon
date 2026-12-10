package tests

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
	"testing"

	"github.com/zenon-network/go-zenon/common/crypto"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/trie"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
	"github.com/zenon-network/go-zenon/vm/embedded/implementation"

	"github.com/inconshreveable/log15"

	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/rpc/api"
	"github.com/zenon-network/go-zenon/rpc/api/embedded"
	"github.com/zenon-network/go-zenon/zenon/mock"
)

// activateOffchainExecution activates the sporks Settlement needs to
// resolve: the three of activateOffchainExecutionSporks and the
// embedded-refund spork.
func activateOffchainExecution(t *testing.T, z mock.MockZenon) {
	activateOffchainExecutionSporks(t, z)
	activateEmbeddedRefundSpork(t, z)
}

// activateOffchainExecutionSporks activates the dynamic-plasma,
// state-root and offchain-execution sporks. Settlement does not resolve
// on these alone: it also needs the embedded-refund spork. The
// state-root spork needs dynamic plasma before it.
func activateOffchainExecutionSporks(t *testing.T, z mock.MockZenon) {
	saveSporkState(t)
	sporkAPI := embedded.NewSporkApi(z)
	names := []string{"spork-dynamic-plasma", "spork-state-root", "spork-offchain-execution"}
	for _, name := range names {
		z.InsertSendBlock(&nom.AccountBlock{
			Address:   g.Spork.Address,
			ToAddress: types.SporkContract,
			Data:      definition.ABISpork.PackMethodPanic(definition.SporkCreateMethodName, name, name),
		}, nil, mock.SkipVmChanges)
	}
	z.InsertNewMomentum()

	sporkList, err := sporkAPI.GetAll(0, 10)
	common.FailIfErr(t, err)
	ids := make([]types.Hash, len(names))
	for i, name := range names {
		for _, spork := range sporkList.List {
			if spork.Name == name {
				ids[i] = spork.Id
			}
		}
		if ids[i].IsZero() {
			t.Fatalf("spork %s not created", name)
		}
	}

	for _, id := range ids {
		z.InsertSendBlock(&nom.AccountBlock{
			Address:   g.Spork.Address,
			ToAddress: types.SporkContract,
			Data:      definition.ABISpork.PackMethodPanic(definition.SporkActivateMethodName, id),
		}, nil, mock.SkipVmChanges)
	}
	z.InsertNewMomentum()

	// The node's state-tree build reads these ids under the insert
	// lock.
	insert := z.Chain().AcquireInsert("test: set the activated spork ids")
	types.DynamicPlasmaSpork.SporkId = ids[0]
	types.StateRootSpork.SporkId = ids[1]
	types.OffchainExecutionSpork.SporkId = ids[2]
	for _, id := range ids {
		types.ImplementedSporksMap[id] = true
	}
	insert.Unlock()
	z.InsertMomentumsTo(20)
}

func TestSettlement_RejectedBeforeSpork(t *testing.T) {
	cases := []struct {
		name    string
		logs    string
		prepare func(t *testing.T, z mock.MockZenon)
	}{
		{"no spork", ``, func(t *testing.T, z mock.MockZenon) {}},
		{"offchain execution without state root", `
t=2001-09-09T01:46:50+0000 lvl=dbug msg=created module=embedded contract=spork spork="&{Id:e14cf57f9969593bdc37d0700c6426dcdbbfa56aa5d4f0d93b7986033707be31 Name:spork-offchain-execution Description:spork-offchain-execution Activated:false EnforcementHeight:0}"
t=2001-09-09T01:47:00+0000 lvl=dbug msg=activated module=embedded contract=spork spork="&{Id:e14cf57f9969593bdc37d0700c6426dcdbbfa56aa5d4f0d93b7986033707be31 Name:spork-offchain-execution Description:spork-offchain-execution Activated:true EnforcementHeight:9}"
`, func(t *testing.T, z mock.MockZenon) {
			saveSporkState(t)
			activateSporkByName(t, z, "spork-offchain-execution", types.OffchainExecutionSpork)
			z.InsertMomentumsTo(20)
		}},
		{"offchain execution and state root without embedded refund", `
t=2001-09-09T01:46:50+0000 lvl=dbug msg=created module=embedded contract=spork spork="&{Id:21b7a3844a8721ee4c3ebca50b299dfe749fcbb01f48296223cdd32ee3e9bf98 Name:spork-dynamic-plasma Description:spork-dynamic-plasma Activated:false EnforcementHeight:0}"
t=2001-09-09T01:46:50+0000 lvl=dbug msg=created module=embedded contract=spork spork="&{Id:2a272dd59a35c541651001111c1d96df1e0fac0cb0f2c7832e7b9469b5e4c49d Name:spork-state-root Description:spork-state-root Activated:false EnforcementHeight:0}"
t=2001-09-09T01:46:50+0000 lvl=dbug msg=created module=embedded contract=spork spork="&{Id:1b7e8ed2e0757a40a85af9e4bc726057ee1856c5052c9d7d648f780017c92eb9 Name:spork-offchain-execution Description:spork-offchain-execution Activated:false EnforcementHeight:0}"
t=2001-09-09T01:47:00+0000 lvl=dbug msg=activated module=embedded contract=spork spork="&{Id:21b7a3844a8721ee4c3ebca50b299dfe749fcbb01f48296223cdd32ee3e9bf98 Name:spork-dynamic-plasma Description:spork-dynamic-plasma Activated:true EnforcementHeight:9}"
t=2001-09-09T01:47:00+0000 lvl=dbug msg=activated module=embedded contract=spork spork="&{Id:2a272dd59a35c541651001111c1d96df1e0fac0cb0f2c7832e7b9469b5e4c49d Name:spork-state-root Description:spork-state-root Activated:true EnforcementHeight:9}"
t=2001-09-09T01:47:00+0000 lvl=dbug msg=activated module=embedded contract=spork spork="&{Id:1b7e8ed2e0757a40a85af9e4bc726057ee1856c5052c9d7d648f780017c92eb9 Name:spork-offchain-execution Description:spork-offchain-execution Activated:true EnforcementHeight:9}"
`, func(t *testing.T, z mock.MockZenon) {
			activateOffchainExecutionSporks(t, z)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			z := mock.NewMockZenon(t)
			defer z.StopPanic()
			defer z.SaveLogs(common.EmbeddedLogger).Equals(t, tc.logs)
			tc.prepare(t, z)

			z.InsertSendBlock(&nom.AccountBlock{
				Address:       g.User1.Address,
				ToAddress:     types.SettlementContract,
				Data:          definition.ABISettlement.PackMethodPanic(definition.SettlementReleaseWithdrawalsMethodName, uint32(0)),
				TokenStandard: types.ZnnTokenStandard,
				Amount:        big.NewInt(0),
			}, constants.ErrContractDoesntExist, mock.SkipVmChanges)
			z.InsertNewMomentum()
		})
	}
}

// domainParams mirrors the RegisterDomain inputs.
type domainParams struct {
	DomainId            uint32
	DomainClass         uint8
	RuntimeKind         uint8
	GenesisStateRoot    types.Hash
	RuntimeConfig       []byte
	InputSource         uint8
	ExecProfile         uint8
	ForeignProfile      uint8
	ProfileConfig       []byte
	ChainBinding        []byte
	ProposerPolicy      uint8
	FinalityModel       uint8
	Status              uint8
	WithdrawalDelay     uint64
	RuntimeUpgradeDelay uint64
}

// testnetRuntimeConfig returns the WASM default runtimeConfig.
func testnetRuntimeConfig() definition.RuntimeConfig {
	return definition.RuntimeConfig{
		MaxCallPayload:        constants.MaxCallPayload,
		MaxInputGas:           constants.MaxInputGas,
		MaxReturnData:         4096,
		MaxExecutionResult:    constants.MaxExecutionResult,
		MaxStateValueSize:     16384,
		MaxEventsPerExecution: 64,
		MaxEventDataSize:      1024,
		MaxTopicsPerEvent:     4,
		MaxOutboxPerExecution: 32,
		MaxChunkedPayload:     262144,
		StorageFees:           definition.StorageFeesSettlementQuota,
	}
}

// encodedRuntimeConfig applies mutate to the default runtimeConfig and
// returns its encoding.
func encodedRuntimeConfig(mutate func(*definition.RuntimeConfig)) []byte {
	c := testnetRuntimeConfig()
	if mutate != nil {
		mutate(&c)
	}
	return c.Encode()
}

// derivedSpecHash returns the stfSpecHash of record with runtimeConfig
// replaced by cfg.
func derivedSpecHash(record *definition.DomainRecord, cfg []byte) types.Hash {
	candidate := *record
	candidate.RuntimeConfig = cfg
	return candidate.ComputeStfSpecHash()
}

// phase1Domain returns the only domain profile RegisterDomain accepts:
// active, with the withdrawal delay at its floor and the
// runtime-upgrade delay at the smallest value both floors allow.
func phase1Domain(domainId uint32) domainParams {
	return domainParams{
		DomainId:            domainId,
		DomainClass:         definition.DomainClassExecution,
		RuntimeKind:         definition.RuntimeKindWASM,
		RuntimeConfig:       encodedRuntimeConfig(nil),
		InputSource:         definition.InputSourceL1Native,
		ExecProfile:         definition.ExecProfileAttestation,
		ForeignProfile:      definition.ForeignProfileNone,
		ProfileConfig:       []byte{},
		ChainBinding:        []byte{},
		ProposerPolicy:      definition.ProposerPolicySingle,
		FinalityModel:       definition.FinalityModelDelay,
		Status:              definition.DomainStatusActive,
		WithdrawalDelay:     constants.WithdrawalDelayMin,
		RuntimeUpgradeDelay: max(constants.MinRuntimeUpgradeDelay, constants.WithdrawalDelayMin),
	}
}

// assetIdFor builds the canonical asset id: 22 zero bytes then the ZTS.
func assetIdFor(zts types.ZenonTokenStandard) types.Hash {
	var id types.Hash
	copy(id[22:], zts.Bytes())
	return id
}

func settlementStep(from types.Address, method string, args ...interface{}) *nom.AccountBlock {
	return &nom.AccountBlock{
		Address:       from,
		ToAddress:     types.SettlementContract,
		TokenStandard: types.ZnnTokenStandard,
		Amount:        big.NewInt(0),
		Data:          definition.ABISettlement.PackMethodPanic(method, args...),
	}
}

func registerDomainStep(admin types.Address, p domainParams) *nom.AccountBlock {
	return settlementStep(admin, definition.SettlementRegisterDomainMethodName,
		p.DomainId,
		p.DomainClass,
		p.RuntimeKind,
		p.GenesisStateRoot,
		p.RuntimeConfig,
		p.InputSource,
		p.ExecProfile,
		p.ForeignProfile,
		p.ProfileConfig,
		p.ChainBinding,
		p.ProposerPolicy,
		p.FinalityModel,
		p.Status,
		p.WithdrawalDelay,
		p.RuntimeUpgradeDelay,
	)
}

func setDomainConfigStep(admin types.Address, domainId uint32, withdrawalDelay, runtimeUpgradeDelay uint64) *nom.AccountBlock {
	return settlementStep(admin, definition.SettlementSetDomainConfigMethodName, domainId, withdrawalDelay, runtimeUpgradeDelay)
}

func setAssetConfigStep(admin types.Address, domainId uint32, assetId types.Hash, maxBatchWithdrawal *big.Int) *nom.AccountBlock {
	return settlementStep(admin, definition.SettlementSetAssetConfigMethodName, domainId, assetId, maxBatchWithdrawal)
}

func setApprovedDAModesStep(admin types.Address, domainId uint32, modes []byte) *nom.AccountBlock {
	return settlementStep(admin, definition.SettlementSetApprovedDAModesMethodName, domainId, modes)
}

// newSettlementZenon starts a mock chain with the sporks Settlement
// needs active and g.User5 as network admin.
func newSettlementZenon(t *testing.T) mock.MockZenon {
	z := mock.NewMockZenon(t)
	t.Cleanup(z.StopPanic)
	activateOffchainExecution(t, z)
	logs := z.SaveLogs(common.EmbeddedLogger)
	t.Cleanup(func() { logs.Equals(t, ``) })
	saveBridgeConstants(t)
	saveSettlementConstants(t)

	savedAdmin := types.NetworkAdmin
	types.NetworkAdmin = g.User5.Address
	t.Cleanup(func() { types.NetworkAdmin = savedAdmin })
	return z
}

// settlementCall executes the block against the contract and checks the
// receive error.
func settlementCall(t *testing.T, z mock.MockZenon, block *nom.AccountBlock, want error) {
	t.Helper()
	call := z.CallContract(block)
	z.InsertNewMomentum()
	z.InsertNewMomentum()
	call.Error(t, want)
}

// settlementRejectedAtSend checks that send validation rejects the block.
func settlementRejectedAtSend(z mock.MockZenon, block *nom.AccountBlock) {
	z.InsertSendBlock(block, constants.ErrForbiddenParam, mock.SkipVmChanges)
	z.InsertNewMomentum()
}

func settlementStorage(t *testing.T, z mock.MockZenon) db.DB {
	t.Helper()
	_, context, err := api.GetFrontierContext(z.Chain(), types.SettlementContract)
	common.FailIfErr(t, err)
	return context.Storage()
}

func frontierHeight(t *testing.T, z mock.MockZenon) uint64 {
	t.Helper()
	frMom, err := z.Chain().GetFrontierMomentumStore().GetFrontierMomentum()
	common.FailIfErr(t, err)
	return frMom.Height
}

func advanceMomentums(t *testing.T, z mock.MockZenon, n uint64) {
	t.Helper()
	frMom, err := z.Chain().GetFrontierMomentumStore().GetFrontierMomentum()
	common.FailIfErr(t, err)
	z.InsertMomentumsTo(frMom.Height + n)
}

// challengeHash returns the params hash of a scope's stored challenge,
// or the zero hash when none is stored.
func challengeHash(t *testing.T, z mock.MockZenon, scope string) types.Hash {
	t.Helper()
	challenge, err := definition.GetSettlementChallenge(settlementStorage(t, z), scope)
	if err == constants.ErrDataNonExistent {
		return types.ZeroHash
	}
	common.FailIfErr(t, err)
	return challenge.ParamsHash
}

func domainRecordOf(t *testing.T, z mock.MockZenon, domainId uint32) *definition.DomainRecord {
	t.Helper()
	record, err := definition.GetDomainRecord(settlementStorage(t, z), domainId)
	common.FailIfErr(t, err)
	return record
}

func domainConfigOf(t *testing.T, z mock.MockZenon, domainId uint32) *definition.DomainConfig {
	t.Helper()
	config, err := definition.GetDomainConfig(settlementStorage(t, z), domainId)
	common.FailIfErr(t, err)
	return config
}

func registerDomains(t *testing.T, z mock.MockZenon, ids ...uint32) {
	t.Helper()
	for _, id := range ids {
		settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(id)), nil)
	}
}

func pauseStep(admin types.Address, domainId uint32, isGlobal bool, scope uint8, active bool) *nom.AccountBlock {
	return &nom.AccountBlock{
		Address:       admin,
		ToAddress:     types.SettlementContract,
		TokenStandard: types.ZnnTokenStandard,
		Amount:        big.NewInt(0),
		Data: definition.ABISettlement.PackMethodPanic(definition.SettlementPauseMethodName,
			domainId,
			isGlobal,
			scope,
			active,
		),
	}
}

func TestSettlement_AdminGate_RejectsNonNetworkAdmin(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	activateOffchainExecution(t, z)
	defer z.SaveLogs(common.EmbeddedLogger).Equals(t, ``)

	settlementCall(t, z, registerDomainStep(g.User1.Address, phase1Domain(1)), constants.ErrPermissionDenied)
	settlementCall(t, z, setDomainConfigStep(g.User1.Address, 1, constants.WithdrawalDelayMin, phase1Domain(1).RuntimeUpgradeDelay), constants.ErrPermissionDenied)
	settlementCall(t, z, setAssetConfigStep(g.User1.Address, 1, assetIdFor(types.ZnnTokenStandard), big.NewInt(1000)), constants.ErrPermissionDenied)
	settlementCall(t, z, setApprovedDAModesStep(g.User1.Address, 1, []byte{definition.DAModeBestEffort}), constants.ErrPermissionDenied)

	call := z.CallContract(pauseStep(g.User1.Address, 0, true, definition.PauseScopeSubmit, true))
	z.InsertNewMomentum()
	z.InsertNewMomentum()
	call.Error(t, constants.ErrPermissionDenied)
}

func TestSettlement_RegisterDomain_Phase1Profile(t *testing.T) {
	z := newSettlementZenon(t)

	settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(1)), nil)

	record := domainRecordOf(t, z, 1)
	if record.DomainClass != definition.DomainClassExecution || record.RuntimeKind != definition.RuntimeKindWASM ||
		record.GenesisStateRoot != types.ZeroHash || !bytes.Equal(record.RuntimeConfig, encodedRuntimeConfig(nil)) ||
		record.StfSpecHash.IsZero() || record.StfSpecHash != record.ComputeStfSpecHash() ||
		record.InputSource != definition.InputSourceL1Native ||
		record.ExecProfile != definition.ExecProfileAttestation || record.ForeignProfile != definition.ForeignProfileNone ||
		len(record.ProfileConfig) != 0 || len(record.ChainBinding) != 0 ||
		record.ProposerPolicy != definition.ProposerPolicySingle ||
		record.FinalityModel != definition.FinalityModelDelay || record.Status != definition.DomainStatusActive {
		t.Fatalf("unexpected domain record: %+v", record)
	}
	config := domainConfigOf(t, z, 1)
	if config.WithdrawalDelay != constants.WithdrawalDelayMin || config.RuntimeUpgradeDelay != max(constants.MinRuntimeUpgradeDelay, constants.WithdrawalDelayMin) {
		t.Fatalf("unexpected domain config: %+v", config)
	}
	if last, err := definition.GetLastDomainId(settlementStorage(t, z)); err != nil || last != 1 {
		t.Fatalf("expected last domain id 1, got %d err %v", last, err)
	}

	settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(2)), nil)
	if last, err := definition.GetLastDomainId(settlementStorage(t, z)); err != nil || last != 2 {
		t.Fatalf("expected last domain id 2, got %d err %v", last, err)
	}
}

func TestSettlement_RegisterDomain_RejectsReservedValues(t *testing.T) {
	z := newSettlementZenon(t)
	d := constants.WithdrawalDelayMin

	cases := []struct {
		name   string
		mutate func(*domainParams)
	}{
		{"domainId 0", func(p *domainParams) { p.DomainId = 0 }},
		{"inputSource relayed", func(p *domainParams) { p.InputSource = 1 }},
		{"inputSource 2", func(p *domainParams) { p.InputSource = 2 }},
		{"proposerPolicy 1", func(p *domainParams) { p.ProposerPolicy = 1 }},
		{"proposerPolicy 2", func(p *domainParams) { p.ProposerPolicy = 2 }},
		{"proposerPolicy 4", func(p *domainParams) { p.ProposerPolicy = 4 }},
		{"domainClass 1", func(p *domainParams) { p.DomainClass = 1 }},
		{"domainClass 2", func(p *domainParams) { p.DomainClass = 2 }},
		{"execProfile 1", func(p *domainParams) { p.ExecProfile = 1 }},
		{"execProfile 2", func(p *domainParams) { p.ExecProfile = 2 }},
		{"foreignProfile 1", func(p *domainParams) { p.ForeignProfile = 1 }},
		{"foreignProfile 2", func(p *domainParams) { p.ForeignProfile = 2 }},
		{"foreignProfile 3", func(p *domainParams) { p.ForeignProfile = 3 }},
		{"runtimeKind 2", func(p *domainParams) { p.RuntimeKind = 2 }},
		{"finalityModel 1", func(p *domainParams) { p.FinalityModel = 1 }},
		{"finalityModel 2", func(p *domainParams) { p.FinalityModel = 2 }},
		{"status 2", func(p *domainParams) { p.Status = 2 }},
		{"chainBinding set", func(p *domainParams) { p.ChainBinding = []byte{1} }},
		{"profileConfig set", func(p *domainParams) { p.ProfileConfig = []byte{1} }},
		{"withdrawalDelay below min", func(p *domainParams) { p.WithdrawalDelay = d - 1 }},
		{"withdrawalDelay above max", func(p *domainParams) {
			p.WithdrawalDelay = constants.WithdrawalDelayMax + 1
			p.RuntimeUpgradeDelay = constants.WithdrawalDelayMax + 1
		}},
		{"runtimeUpgradeDelay above max", func(p *domainParams) {
			p.RuntimeUpgradeDelay = math.MaxUint64
		}},
		{"runtimeUpgradeDelay below withdrawalDelay", func(p *domainParams) {
			p.WithdrawalDelay, p.RuntimeUpgradeDelay = d+1, d
		}},
	}
	for _, c := range cases {
		p := phase1Domain(1)
		c.mutate(&p)
		settlementRejectedAtSend(z, registerDomainStep(g.User5.Address, p))
	}
}

func TestSettlement_RegisterDomain_RejectsSkippedIdChangedDelaysAndNoOp(t *testing.T) {
	z := newSettlementZenon(t)
	d := constants.WithdrawalDelayMin

	settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(2)), constants.ErrForbiddenParam)
	if last, err := definition.GetLastDomainId(settlementStorage(t, z)); err != nil || last != 0 {
		t.Fatalf("expected last domain id 0, got %d err %v", last, err)
	}

	registerDomains(t, z, 1)

	changed := phase1Domain(1)
	changed.WithdrawalDelay, changed.RuntimeUpgradeDelay = d+1, phase1Domain(1).RuntimeUpgradeDelay+1
	settlementCall(t, z, registerDomainStep(g.User5.Address, changed), constants.ErrForbiddenParam)

	settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(1)), constants.ErrForbiddenParam)

	if h := challengeHash(t, z, "RegisterDomain/1"); !h.IsZero() {
		t.Fatalf("expected no pending challenge, got %v", h)
	}
}

func TestSettlement_RegisterDomain_StatusAppliesWhileRuntimeConfigChangeIsPending(t *testing.T) {
	z := newSettlementZenon(t)
	savedMin := constants.WithdrawalDelayMin
	constants.WithdrawalDelayMin = 10
	constants.MinRuntimeUpgradeDelay = 10
	t.Cleanup(func() { constants.WithdrawalDelayMin = savedMin })
	scope := "RegisterDomain/1"

	p := phase1Domain(1)
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	stored := domainRecordOf(t, z, 1)
	oldCfg := stored.RuntimeConfig
	oldHash := stored.StfSpecHash
	newCfg := encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas-- })
	newHash := derivedSpecHash(stored, newCfg)

	// 1. new runtimeConfig with PAUSED: status applies at once, the config stays pending
	p.RuntimeConfig, p.Status = newCfg, definition.DomainStatusPaused
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	record := domainRecordOf(t, z, 1)
	if record.Status != definition.DomainStatusPaused || record.StfSpecHash != oldHash || !bytes.Equal(record.RuntimeConfig, oldCfg) {
		t.Fatalf("expected PAUSED with old runtimeConfig, got %+v", record)
	}
	h := challengeHash(t, z, scope)
	if h.IsZero() {
		t.Fatal("expected a pending challenge")
	}

	// 2. status-only flip keeps the pending challenge
	p.RuntimeConfig, p.Status = oldCfg, definition.DomainStatusActive
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	if record := domainRecordOf(t, z, 1); record.Status != definition.DomainStatusActive {
		t.Fatalf("expected ACTIVE, got %+v", record)
	}
	if got := challengeHash(t, z, scope); got != h {
		t.Fatalf("expected challenge hash %v to be kept, got %v", h, got)
	}

	// 3. premature completion fails and rolls its status back
	p.RuntimeConfig, p.Status = newCfg, definition.DomainStatusPaused
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), constants.ErrTimeChallengeNotDue)
	if record := domainRecordOf(t, z, 1); record.Status != definition.DomainStatusActive {
		t.Fatalf("expected ACTIVE after rolled-back call, got %+v", record)
	}

	// 4. completion applies the runtimeConfig and its own status
	advanceMomentums(t, z, p.RuntimeUpgradeDelay)
	p.RuntimeConfig, p.Status = newCfg, definition.DomainStatusActive
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	record = domainRecordOf(t, z, 1)
	if record.Status != definition.DomainStatusActive || record.StfSpecHash != newHash || !bytes.Equal(record.RuntimeConfig, newCfg) {
		t.Fatalf("expected ACTIVE with new runtimeConfig, got %+v", record)
	}
}

func TestSettlement_RegisterDomain_RuntimeConfigChangeUsesRuntimeUpgradeDelay(t *testing.T) {
	z := newSettlementZenon(t)
	savedMin := constants.WithdrawalDelayMin
	constants.WithdrawalDelayMin = 10
	constants.MinRuntimeUpgradeDelay = 10
	t.Cleanup(func() { constants.WithdrawalDelayMin = savedMin })

	p := phase1Domain(1)
	p.RuntimeUpgradeDelay = 40
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	stored := domainRecordOf(t, z, 1)

	bumped := encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas-- })
	p.RuntimeConfig = bumped
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	if h := domainRecordOf(t, z, 1).StfSpecHash; h != stored.StfSpecHash {
		t.Fatalf("expected old hash while pending, got %v", h)
	}

	advanceMomentums(t, z, 20)
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), constants.ErrTimeChallengeNotDue)

	advanceMomentums(t, z, 40)
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	record := domainRecordOf(t, z, 1)
	if record.StfSpecHash != derivedSpecHash(stored, bumped) || !bytes.Equal(record.RuntimeConfig, bumped) {
		t.Fatalf("expected bumped runtimeConfig, got %+v", record)
	}
}

func hashFromByteForTest(b byte) types.Hash {
	var h types.Hash
	for i := range h {
		h[i] = b
	}
	return h
}

func TestSettlement_SetDomainConfig_Bounds(t *testing.T) {
	z := newSettlementZenon(t)
	d := constants.WithdrawalDelayMin

	settlementRejectedAtSend(z, setDomainConfigStep(g.User5.Address, 1, d-1, constants.WithdrawalDelayMax))
	settlementRejectedAtSend(z, setDomainConfigStep(g.User5.Address, 1, constants.WithdrawalDelayMax+1, constants.WithdrawalDelayMax+1))
	settlementRejectedAtSend(z, setDomainConfigStep(g.User5.Address, 1, d+100, d+99))
	settlementRejectedAtSend(z, setDomainConfigStep(g.User5.Address, 1, d, math.MaxUint64))

	settlementCall(t, z, setDomainConfigStep(g.User5.Address, 1, d, phase1Domain(1).RuntimeUpgradeDelay), constants.ErrForbiddenParam)
}

func TestSettlement_SetDomainConfig_TimeChallenge(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	d := constants.WithdrawalDelayMin
	r := phase1Domain(1).RuntimeUpgradeDelay
	registerDomains(t, z, 1)

	settlementCall(t, z, setDomainConfigStep(g.User5.Address, 1, d+5, r+6), nil)
	if got := domainConfigOf(t, z, 1); got.WithdrawalDelay != d || got.RuntimeUpgradeDelay != r {
		t.Fatalf("expected unchanged config while pending, got %+v", got)
	}

	settlementCall(t, z, setDomainConfigStep(g.User5.Address, 1, d+5, r+6), constants.ErrTimeChallengeNotDue)

	advanceMomentums(t, z, constants.MinSoftDelay)
	settlementCall(t, z, setDomainConfigStep(g.User5.Address, 1, d+5, r+6), nil)
	if got := domainConfigOf(t, z, 1); got.WithdrawalDelay != d+5 || got.RuntimeUpgradeDelay != r+6 {
		t.Fatalf("expected new config, got %+v", got)
	}

	// later reconfigurations must carry the new delays
	p := phase1Domain(1)
	p.Status = definition.DomainStatusPaused
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), constants.ErrForbiddenParam)
	p.WithdrawalDelay, p.RuntimeUpgradeDelay = d+5, r+6
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	if record := domainRecordOf(t, z, 1); record.Status != definition.DomainStatusPaused {
		t.Fatalf("expected PAUSED, got %+v", record)
	}
}

func TestSettlement_SetAssetConfig_NeverFalls(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	constants.MinAdministratorDelay = 20
	registerDomains(t, z, 1, 2)
	assetA := assetIdFor(types.ZnnTokenStandard)
	assetB := assetIdFor(types.QsrTokenStandard)

	maxOf := func(domainId uint32, assetId types.Hash) *big.Int {
		config, err := definition.GetAssetConfig(settlementStorage(t, z), domainId, assetId)
		common.FailIfErr(t, err)
		return config.MaxBatchWithdrawal
	}
	set := func(domainId uint32, assetId types.Hash, v int64, want error) {
		settlementCall(t, z, setAssetConfigStep(g.User5.Address, domainId, assetId, big.NewInt(v)), want)
	}
	setAndComplete := func(domainId uint32, assetId types.Hash, v int64) {
		set(domainId, assetId, v, nil)
		advanceMomentums(t, z, constants.MinAdministratorDelay)
		set(domainId, assetId, v, nil)
	}

	var nonCanonical types.Hash
	nonCanonical[0] = 0x01
	copy(nonCanonical[22:], types.ZnnTokenStandard.Bytes())
	settlementRejectedAtSend(z, setAssetConfigStep(g.User5.Address, 1, nonCanonical, big.NewInt(1000)))

	overCeiling := new(big.Int).Add(constants.MaxBatchWithdrawalCeiling, big.NewInt(1))
	settlementRejectedAtSend(z, setAssetConfigStep(g.User5.Address, 1, assetA, overCeiling))
	settlementRejectedAtSend(z, setAssetConfigStep(g.User5.Address, 1, assetA, big.NewInt(0)))

	setAndComplete(1, assetA, 1000)
	if maxOf(1, assetA).Cmp(big.NewInt(1000)) != 0 {
		t.Fatalf("expected 1000, got %v", maxOf(1, assetA))
	}

	set(1, assetA, 999, constants.ErrForbiddenParam)

	paused := phase1Domain(1)
	paused.Status = definition.DomainStatusPaused
	settlementCall(t, z, registerDomainStep(g.User5.Address, paused), nil)
	if domainRecordOf(t, z, 1).Status != definition.DomainStatusPaused {
		t.Fatal("expected domain 1 PAUSED")
	}
	set(1, assetA, 999, constants.ErrForbiddenParam)

	setAndComplete(1, assetA, 2000)
	if maxOf(1, assetA).Cmp(big.NewInt(2000)) != 0 {
		t.Fatalf("expected 2000, got %v", maxOf(1, assetA))
	}

	// a fresh asset and a fresh domain accept a lower value
	setAndComplete(1, assetB, 5)
	setAndComplete(2, assetA, 5)
	if maxOf(1, assetB).Cmp(big.NewInt(5)) != 0 || maxOf(2, assetA).Cmp(big.NewInt(5)) != 0 {
		t.Fatal("expected independent asset configs")
	}

	// different scopes run independently
	set(1, assetA, 3000, nil)
	set(1, assetB, 6, nil)
	advanceMomentums(t, z, constants.MinAdministratorDelay)
	set(1, assetA, 3000, nil)
	set(1, assetB, 6, nil)
	if maxOf(1, assetA).Cmp(big.NewInt(3000)) != 0 || maxOf(1, assetB).Cmp(big.NewInt(6)) != 0 {
		t.Fatalf("expected both pending changes to complete, got %v and %v", maxOf(1, assetA), maxOf(1, assetB))
	}
}

func TestSettlement_SetApprovedDAModes(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10

	settlementRejectedAtSend(z, setApprovedDAModesStep(g.User5.Address, 1, []byte{}))
	settlementRejectedAtSend(z, setApprovedDAModesStep(g.User5.Address, 1, []byte{1}))
	settlementRejectedAtSend(z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0, 0}))

	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), constants.ErrForbiddenParam)

	registerDomains(t, z, 1)
	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), nil)
	set, err := definition.GetApprovedDAModeSet(settlementStorage(t, z), 1)
	common.FailIfErr(t, err)
	if !bytes.Equal(set.Modes, []byte{definition.DAModeBestEffort}) {
		t.Fatalf("expected [0] while pending, got %v", set.Modes)
	}

	advanceMomentums(t, z, constants.MinSoftDelay)
	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), nil)
	set, err = definition.GetApprovedDAModeSet(settlementStorage(t, z), 1)
	common.FailIfErr(t, err)
	if !bytes.Equal(set.Modes, []byte{definition.DAModeBestEffort}) {
		t.Fatalf("expected [0], got %v", set.Modes)
	}
}
func TestSettlement_Pause_StateMachine(t *testing.T) {
	z := newSettlementZenon(t)
	constants.PauseCooldown = 1
	registerDomains(t, z, 1, 2)

	submitPaused := func(domainId uint32) bool {
		paused, err := definition.IsSubmitPaused(settlementStorage(t, z), domainId, frontierHeight(t, z))
		common.FailIfErr(t, err)
		return paused
	}
	relayPaused := func(domainId uint32) bool {
		paused, err := definition.IsRelayPaused(settlementStorage(t, z), domainId, frontierHeight(t, z))
		common.FailIfErr(t, err)
		return paused
	}

	// global SUBMIT pause
	settlementCall(t, z, pauseStep(g.User5.Address, 0, true, definition.PauseScopeSubmit, true), nil)
	if !submitPaused(0) {
		t.Fatal("expected SUBMIT paused globally")
	}
	if relayPaused(0) {
		t.Fatal("expected RELAY unaffected")
	}

	// global RELAY pause too (independence)
	settlementCall(t, z, pauseStep(g.User5.Address, 0, true, definition.PauseScopeRelay, true), nil)
	if !submitPaused(0) || !relayPaused(0) {
		t.Fatal("expected SUBMIT and RELAY paused")
	}

	// deactivate SUBMIT, RELAY unaffected
	settlementCall(t, z, pauseStep(g.User5.Address, 0, true, definition.PauseScopeSubmit, false), nil)
	if submitPaused(0) || !relayPaused(0) {
		t.Fatal("expected SUBMIT deactivated and RELAY still paused")
	}

	// deactivate RELAY, SUBMIT unaffected (already off)
	settlementCall(t, z, pauseStep(g.User5.Address, 0, true, definition.PauseScopeRelay, false), nil)
	if submitPaused(0) || relayPaused(0) {
		t.Fatal("expected SUBMIT and RELAY deactivated")
	}

	// per-domain SUBMIT pause only affects that domain
	settlementCall(t, z, pauseStep(g.User5.Address, 1, false, definition.PauseScopeSubmit, true), nil)
	if !submitPaused(1) {
		t.Fatal("expected SUBMIT paused for domain 1")
	}
	if submitPaused(2) {
		t.Fatal("expected SUBMIT unaffected for domain 2")
	}
}

func TestSettlement_DispatchAfterSpork(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	defer z.SaveLogs(common.EmbeddedLogger).Equals(t, `
t=2001-09-09T01:46:50+0000 lvl=dbug msg=created module=embedded contract=spork spork="&{Id:21b7a3844a8721ee4c3ebca50b299dfe749fcbb01f48296223cdd32ee3e9bf98 Name:spork-dynamic-plasma Description:spork-dynamic-plasma Activated:false EnforcementHeight:0}"
t=2001-09-09T01:46:50+0000 lvl=dbug msg=created module=embedded contract=spork spork="&{Id:2a272dd59a35c541651001111c1d96df1e0fac0cb0f2c7832e7b9469b5e4c49d Name:spork-state-root Description:spork-state-root Activated:false EnforcementHeight:0}"
t=2001-09-09T01:46:50+0000 lvl=dbug msg=created module=embedded contract=spork spork="&{Id:1b7e8ed2e0757a40a85af9e4bc726057ee1856c5052c9d7d648f780017c92eb9 Name:spork-offchain-execution Description:spork-offchain-execution Activated:false EnforcementHeight:0}"
t=2001-09-09T01:47:00+0000 lvl=dbug msg=activated module=embedded contract=spork spork="&{Id:21b7a3844a8721ee4c3ebca50b299dfe749fcbb01f48296223cdd32ee3e9bf98 Name:spork-dynamic-plasma Description:spork-dynamic-plasma Activated:true EnforcementHeight:9}"
t=2001-09-09T01:47:00+0000 lvl=dbug msg=activated module=embedded contract=spork spork="&{Id:2a272dd59a35c541651001111c1d96df1e0fac0cb0f2c7832e7b9469b5e4c49d Name:spork-state-root Description:spork-state-root Activated:true EnforcementHeight:9}"
t=2001-09-09T01:47:00+0000 lvl=dbug msg=activated module=embedded contract=spork spork="&{Id:1b7e8ed2e0757a40a85af9e4bc726057ee1856c5052c9d7d648f780017c92eb9 Name:spork-offchain-execution Description:spork-offchain-execution Activated:true EnforcementHeight:9}"
t=2001-09-09T01:50:00+0000 lvl=dbug msg=created module=embedded contract=spork spork="&{Id:56a867f0ddaaf65e157d7232c3982a9e78be373f455df86e8a786ef6afe189e4 Name:embedded-refund Description:Refund failed contract-to-contract sends Activated:false EnforcementHeight:0}"
t=2001-09-09T01:50:10+0000 lvl=dbug msg=activated module=embedded contract=spork spork="&{Id:56a867f0ddaaf65e157d7232c3982a9e78be373f455df86e8a786ef6afe189e4 Name:embedded-refund Description:Refund failed contract-to-contract sends Activated:true EnforcementHeight:28}"
`)
	activateOffchainExecution(t, z)

	defer z.CallContract(&nom.AccountBlock{
		Address:       g.User1.Address,
		ToAddress:     types.SettlementContract,
		Data:          definition.ABISettlement.PackMethodPanic(definition.SettlementReleaseWithdrawalsMethodName, uint32(0)),
		TokenStandard: types.ZnnTokenStandard,
		Amount:        big.NewInt(0),
	}).Error(t, constants.ErrNothingToWithdraw)
	z.InsertNewMomentum()
	z.InsertNewMomentum()
}

// Update and ReleaseWithdrawals carry no payment of their own, so an
// attached amount is always a mistake and is rejected at send validation.
func TestSettlement_Update_RejectsAttachedAmount(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	activateOffchainExecution(t, z)
	defer z.SaveLogs(common.EmbeddedLogger).Equals(t, ``)

	z.InsertSendBlock(&nom.AccountBlock{
		Address:       g.User1.Address,
		ToAddress:     types.SettlementContract,
		Data:          definition.ABISettlement.PackMethodPanic(definition.SettlementUpdateMethodName),
		TokenStandard: types.ZnnTokenStandard,
		Amount:        big.NewInt(1),
	}, constants.ErrInvalidTokenOrAmount, mock.SkipVmChanges)
	z.InsertNewMomentum()
}

func TestSettlement_ReleaseWithdrawals_RejectsAttachedAmount(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	activateOffchainExecution(t, z)
	defer z.SaveLogs(common.EmbeddedLogger).Equals(t, ``)

	z.InsertSendBlock(&nom.AccountBlock{
		Address:       g.User1.Address,
		ToAddress:     types.SettlementContract,
		Data:          definition.ABISettlement.PackMethodPanic(definition.SettlementReleaseWithdrawalsMethodName, uint32(0)),
		TokenStandard: types.ZnnTokenStandard,
		Amount:        big.NewInt(1),
	}, constants.ErrInvalidTokenOrAmount, mock.SkipVmChanges)
	z.InsertNewMomentum()
}

func TestSettlement_CollectReward_RejectsAttachedAmount(t *testing.T) {
	z := newSettlementZenon(t)
	block := settlementStep(g.User1.Address, definition.SettlementCollectRewardMethodName)
	block.Amount = big.NewInt(1)
	z.InsertSendBlock(block, constants.ErrInvalidTokenOrAmount, mock.SkipVmChanges)
	z.InsertNewMomentum()
}

func registerExecutorStep(producer, executor types.Address) *nom.AccountBlock {
	return settlementStep(producer, definition.SettlementRegisterExecutorMethodName, executor)
}

func setPeripheryConfigStep(admin types.Address, payload, state *big.Int, fallbackDelay uint64) *nom.AccountBlock {
	return settlementStep(admin, definition.SettlementSetPeripheryConfigMethodName, payload, state, fallbackDelay)
}

func TestSettlement_RegisterExecutor_ProducerRegistersAndReplaces(t *testing.T) {
	z := newSettlementZenon(t)

	settlementCall(t, z, registerExecutorStep(g.User1.Address, g.User1.Address), constants.ErrPermissionDenied)
	settlementCall(t, z, registerExecutorStep(g.User5.Address, g.User1.Address), constants.ErrPermissionDenied)
	if set, err := definition.GetExecutorSet(settlementStorage(t, z)); err != nil || len(set) != 0 {
		t.Fatalf("expected an empty executor set, got %v err %v", set, err)
	}

	settlementCall(t, z, registerExecutorStep(g.Pillar1.Address, g.User1.Address), nil)
	set, err := definition.GetExecutorSet(settlementStorage(t, z))
	common.FailIfErr(t, err)
	if len(set) != 1 || set[0].PillarName != g.Pillar1Name || set[0].ExecutorAddress != g.User1.Address ||
		set[0].Status != definition.ExecutorStatusActive || set[0].RegistrationHeight == 0 || set[0].TimedOut {
		t.Fatalf("expected one active unmarked member for pillar 1, got %+v", set)
	}

	rotationHeight := func() uint64 {
		changed, err := definition.GetRotationChangedHeight(settlementStorage(t, z))
		common.FailIfErr(t, err)
		return changed
	}
	firstHeight := set[0].RegistrationHeight
	if rotationHeight() != firstHeight {
		t.Fatalf("a new member left the rotation height at %d want %d", rotationHeight(), firstHeight)
	}
	settlementCall(t, z, registerExecutorStep(g.Pillar1.Address, g.User1.Address), nil)
	if got := rotationHeight(); got != firstHeight {
		t.Fatalf("an unchanged re-registration moved the rotation height to %d want %d", got, firstHeight)
	}
	settlementCall(t, z, registerExecutorStep(g.Pillar1.Address, g.User2.Address), nil)
	set, err = definition.GetExecutorSet(settlementStorage(t, z))
	common.FailIfErr(t, err)
	if len(set) != 1 || set[0].ExecutorAddress != g.User2.Address {
		t.Fatalf("expected one member with the new address, got %+v", set)
	}
	if changed, err := definition.GetRotationChangedHeight(settlementStorage(t, z)); err != nil || changed != firstHeight {
		t.Fatalf("an address change moved the rotation height to %d (%v) want %d", changed, err, firstHeight)
	}

	settlementCall(t, z, registerExecutorStep(g.Pillar2.Address, g.User2.Address), constants.ErrForbiddenParam)
	settlementCall(t, z, registerExecutorStep(g.Pillar2.Address, g.User3.Address), nil)
	set, err = definition.GetExecutorSet(settlementStorage(t, z))
	common.FailIfErr(t, err)
	if len(set) != 2 {
		t.Fatalf("expected two members, got %+v", set)
	}
	if got := rotationHeight(); got <= firstHeight {
		t.Fatalf("a new member left the rotation height at %d", got)
	}
}

func TestSettlement_SetPeripheryConfig_BoundsAndAdminGate(t *testing.T) {
	z := newSettlementZenon(t)
	floor := constants.ZnnPerByteOfPayloadFloor
	ceiling := constants.ZnnPerByteOfPayloadCeiling
	ok := big.NewInt(5)

	settlementRejectedAtSend(z, setPeripheryConfigStep(g.User5.Address, new(big.Int).Sub(floor, big.NewInt(1)), ok, constants.FallbackDelayMin))
	settlementRejectedAtSend(z, setPeripheryConfigStep(g.User5.Address, ok, new(big.Int).Sub(constants.ZnnPerByteOfStateFloor, big.NewInt(1)), constants.FallbackDelayMin))
	settlementRejectedAtSend(z, setPeripheryConfigStep(g.User5.Address, new(big.Int).Add(ceiling, big.NewInt(1)), ok, constants.FallbackDelayMin))
	settlementRejectedAtSend(z, setPeripheryConfigStep(g.User5.Address, ok, new(big.Int).Add(constants.ZnnPerByteOfStateCeiling, big.NewInt(1)), constants.FallbackDelayMin))

	settlementRejectedAtSend(z, setPeripheryConfigStep(g.User5.Address, ok, ok, constants.FallbackDelayMin-1))
	settlementRejectedAtSend(z, setPeripheryConfigStep(g.User5.Address, ok, ok, constants.FallbackDelayMax+1))

	settlementCall(t, z, setPeripheryConfigStep(g.User1.Address, ok, ok, constants.FallbackDelayMin), constants.ErrPermissionDenied)
}

func TestSettlement_SetPeripheryConfig_TimeChallenge(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	payload, state := big.NewInt(5), big.NewInt(9)
	delay := constants.FallbackDelayMin + 7

	settlementCall(t, z, setPeripheryConfigStep(g.User5.Address, payload, state, delay), nil)
	if _, err := definition.GetPeripheryConfig(settlementStorage(t, z)); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no config while pending, got err %v", err)
	}
	settlementCall(t, z, setPeripheryConfigStep(g.User5.Address, payload, state, delay), constants.ErrTimeChallengeNotDue)

	advanceMomentums(t, z, constants.MinSoftDelay)
	// a different fallbackDelay is a different challenge: it does not apply
	settlementCall(t, z, setPeripheryConfigStep(g.User5.Address, payload, state, delay+1), nil)
	if _, err := definition.GetPeripheryConfig(settlementStorage(t, z)); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no config after a changed fallbackDelay, got err %v", err)
	}
	advanceMomentums(t, z, constants.MinSoftDelay)
	settlementCall(t, z, setPeripheryConfigStep(g.User5.Address, payload, state, delay+1), nil)
	config, err := definition.GetPeripheryConfig(settlementStorage(t, z))
	common.FailIfErr(t, err)
	if config.ZnnPerByteOfPayload.Cmp(payload) != 0 || config.ZnnPerByteOfState.Cmp(state) != 0 || config.FallbackDelay != delay+1 {
		t.Fatalf("expected the new config, got %+v", config)
	}
}

func TestSettlement_CollectReward_NothingToWithdraw(t *testing.T) {
	z := newSettlementZenon(t)
	settlementCall(t, z, settlementStep(g.User1.Address, definition.SettlementCollectRewardMethodName), constants.ErrNothingToWithdraw)

	// a SUBMIT-only pause does not block collection
	registerDomains(t, z, 1)
	settlementCall(t, z, pauseStep(g.User5.Address, 1, false, definition.PauseScopeSubmit, true), nil)
	settlementCall(t, z, settlementStep(g.User1.Address, definition.SettlementCollectRewardMethodName), constants.ErrNothingToWithdraw)
}

func TestSettlement_CollectReward_BlockedByGlobalRelayPauseOnly(t *testing.T) {
	z := newSettlementZenon(t)
	registerDomains(t, z, 1)
	collect := func() *nom.AccountBlock {
		return settlementStep(g.User1.Address, definition.SettlementCollectRewardMethodName)
	}

	// a domain RELAY pause does not block collection
	settlementCall(t, z, pauseStep(g.User5.Address, 1, false, definition.PauseScopeRelay, true), nil)
	settlementCall(t, z, collect(), constants.ErrNothingToWithdraw)

	settlementCall(t, z, pauseStep(g.User5.Address, 0, true, definition.PauseScopeRelay, true), nil)
	settlementCall(t, z, collect(), constants.ErrSettlementRelayPaused)

	settlementCall(t, z, pauseStep(g.User5.Address, 0, true, definition.PauseScopeRelay, false), nil)
	settlementCall(t, z, collect(), constants.ErrNothingToWithdraw)
}

// activateSporkByName creates and activates a spork, then registers its id
// on target.
func activateSporkByName(t *testing.T, z mock.MockZenon, name string, target *types.ImplementedSpork) {
	t.Helper()
	sporkAPI := embedded.NewSporkApi(z)
	z.InsertSendBlock(&nom.AccountBlock{
		Address:   g.Spork.Address,
		ToAddress: types.SporkContract,
		Data:      definition.ABISpork.PackMethodPanic(definition.SporkCreateMethodName, name, name),
	}, nil, mock.SkipVmChanges)
	z.InsertNewMomentum()

	sporkList, err := sporkAPI.GetAll(0, 10)
	common.FailIfErr(t, err)
	var id types.Hash
	for _, spork := range sporkList.List {
		if spork.Name == name {
			id = spork.Id
		}
	}
	if id.IsZero() {
		t.Fatalf("spork %s not created", name)
	}
	z.InsertSendBlock(&nom.AccountBlock{
		Address:   g.Spork.Address,
		ToAddress: types.SporkContract,
		Data:      definition.ABISpork.PackMethodPanic(definition.SporkActivateMethodName, id),
	}, nil, mock.SkipVmChanges)
	z.InsertNewMomentum()
	target.SporkId = id
	types.ImplementedSporksMap[id] = true
}

// The pillar worker cranks Update automatically once the rate limit allows
// it, so a manual Update sent straight after is too recent.
func TestSettlement_Update_AutomaticCrankConsumesRateLimit(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	activateOffchainExecution(t, z)
	activateSporkByName(t, z, "spork-accelerator", types.AcceleratorSpork)
	activateSporkByName(t, z, "spork-bridge-liquidity", types.BridgeAndLiquiditySpork)

	before, err := definition.GetLastUpdate(settlementStorage(t, z))
	common.FailIfErr(t, err)
	if before.Height != 0 {
		t.Fatalf("expected no update before the crank, got height %d", before.Height)
	}

	advanceMomentums(t, z, constants.UpdateMinNumMomentums+10)
	advanceMomentums(t, z, 5)

	after, err := definition.GetLastUpdate(settlementStorage(t, z))
	common.FailIfErr(t, err)
	if after.Height == 0 {
		t.Fatal("expected a pillar to have cranked Update")
	}

	settlementCall(t, z, settlementStep(g.User1.Address, definition.SettlementUpdateMethodName), constants.ErrUpdateTooRecent)
}

// Unless the Settlement sporks (offchain-execution, state-root and
// embedded-refund) are all active, the worker skips Settlement
// silently.
func TestSettlement_Update_WorkerSkipsBeforeSpork(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, z mock.MockZenon)
	}{
		{"no spork", func(t *testing.T, z mock.MockZenon) {}},
		{"offchain execution without state root", func(t *testing.T, z mock.MockZenon) {
			activateSporkByName(t, z, "spork-offchain-execution", types.OffchainExecutionSpork)
		}},
		{"state root without offchain execution", func(t *testing.T, z mock.MockZenon) {
			activateSporkByName(t, z, "spork-state-root", types.StateRootSpork)
		}},
		{"offchain execution and state root without embedded refund", func(t *testing.T, z mock.MockZenon) {
			activateOffchainExecutionSporks(t, z)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			z := mock.NewMockZenon(t)
			defer z.StopPanic()
			saveSporkState(t)
			logs := new(bytes.Buffer)
			common.PillarLogger.SetHandler(log15.StreamHandler(logs, log15.LogfmtFormat()))
			activateSporkByName(t, z, "spork-accelerator", types.AcceleratorSpork)
			activateSporkByName(t, z, "spork-bridge-liquidity", types.BridgeAndLiquiditySpork)
			tc.prepare(t, z)

			advanceMomentums(t, z, constants.UpdateMinNumMomentums+10)

			out := logs.String()
			if !strings.Contains(out, "contract-address="+types.AcceleratorContract.String()) {
				t.Fatal("expected the worker to reach the Accelerator update")
			}
			if strings.Contains(out, "contract-address="+types.SettlementContract.String()) {
				t.Fatal("worker produced an Update block for Settlement before the sporks")
			}
			if strings.Contains(out, "failed to update") {
				t.Fatal("worker failed while updating contracts before the sporks")
			}
			last, err := definition.GetLastUpdate(settlementStorage(t, z))
			common.FailIfErr(t, err)
			if last.Height != 0 {
				t.Fatalf("expected no Settlement update before the sporks, got height %d", last.Height)
			}
		})
	}
}

// With the Settlement sporks active the pillars crank Settlement along
// with the other embedded contracts.
func TestSettlement_Update_WorkerCranksWithSettlementSporks(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	saveSporkState(t)
	logs := new(bytes.Buffer)
	common.PillarLogger.SetHandler(log15.StreamHandler(logs, log15.LogfmtFormat()))
	activateSporkByName(t, z, "spork-accelerator", types.AcceleratorSpork)
	activateSporkByName(t, z, "spork-bridge-liquidity", types.BridgeAndLiquiditySpork)
	activateSporkByName(t, z, "spork-state-root", types.StateRootSpork)
	activateSporkByName(t, z, "spork-offchain-execution", types.OffchainExecutionSpork)
	activateEmbeddedRefundSpork(t, z)

	advanceMomentums(t, z, constants.UpdateMinNumMomentums+10)

	if !strings.Contains(logs.String(), "contract-address="+types.SettlementContract.String()) {
		t.Fatal("expected the worker to produce an Update block for Settlement")
	}
	last, err := definition.GetLastUpdate(settlementStorage(t, z))
	common.FailIfErr(t, err)
	if last.Height == 0 {
		t.Fatal("expected the Settlement update height to advance")
	}
}

// A contract whose update fails does not stop the worker before
// Settlement. The Accelerator's Update does not resolve before its
// spork.
func TestSettlement_Update_WorkerCranksPastAFailingContract(t *testing.T) {
	z := mock.NewMockZenon(t)
	defer z.StopPanic()
	saveSporkState(t)
	logs := new(bytes.Buffer)
	common.PillarLogger.SetHandler(log15.StreamHandler(logs, log15.LogfmtFormat()))
	activateSporkByName(t, z, "spork-state-root", types.StateRootSpork)
	activateSporkByName(t, z, "spork-offchain-execution", types.OffchainExecutionSpork)
	activateEmbeddedRefundSpork(t, z)

	advanceMomentums(t, z, constants.UpdateMinNumMomentums+10)

	out := logs.String()
	failed := "failed to update embedded-contract"
	if !strings.Contains(out, failed) || !strings.Contains(out, "contract-address="+types.AcceleratorContract.String()) {
		t.Fatal("expected the worker to log the Accelerator update failure")
	}
	if !strings.Contains(out, "producing block to update embedded-contract") || !strings.Contains(out, "contract-address="+types.SettlementContract.String()) {
		t.Fatal("expected the worker to produce an Update block for Settlement")
	}
	last, err := definition.GetLastUpdate(settlementStorage(t, z))
	common.FailIfErr(t, err)
	if last.Height == 0 {
		t.Fatal("expected the Settlement update height to advance")
	}
}

func TestSettlement_RegisterDomain_StatusCallWithOtherRuntimeConfigRestartsChallenge(t *testing.T) {
	z := newSettlementZenon(t)
	scope := "RegisterDomain/1"

	p := phase1Domain(1)
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	stored := domainRecordOf(t, z, 1)

	p.RuntimeConfig = encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas-- })
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	h := challengeHash(t, z, scope)
	if h.IsZero() {
		t.Fatal("expected a pending challenge")
	}

	// a status change carrying a runtimeConfig other than the stored one is a
	// different change: it applies its status and replaces the pending challenge
	p.RuntimeConfig = encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas -= 2 })
	p.Status = definition.DomainStatusPaused
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	if record := domainRecordOf(t, z, 1); record.Status != definition.DomainStatusPaused || record.StfSpecHash != stored.StfSpecHash {
		t.Fatalf("expected PAUSED with the stored spec hash, got %+v", record)
	}
	if got := challengeHash(t, z, scope); got.IsZero() || got == h {
		t.Fatalf("expected a restarted challenge, old %v new %v", h, got)
	}
}

func depositStep(from types.Address, zts types.ZenonTokenStandard, amount int64, domainId uint32, target types.Hash, plasmaLimit uint64) *nom.AccountBlock {
	block := settlementStep(from, definition.SettlementDepositMethodName, domainId, target, plasmaLimit)
	block.TokenStandard = zts
	block.Amount = big.NewInt(amount)
	return block
}

// configureAsset runs the two SetAssetConfig calls that complete the
// time challenge.
func configureAsset(t *testing.T, z mock.MockZenon, domainId uint32, assetId types.Hash) {
	t.Helper()
	step := setAssetConfigStep(g.User5.Address, domainId, assetId, big.NewInt(1000))
	settlementCall(t, z, step, nil)
	advanceMomentums(t, z, constants.MinSoftDelay)
	settlementCall(t, z, setAssetConfigStep(g.User5.Address, domainId, assetId, big.NewInt(1000)), nil)
}

func inputCounterOf(t *testing.T, z mock.MockZenon) uint64 {
	t.Helper()
	counter, err := definition.GetReceivedInputCounter(settlementStorage(t, z))
	common.FailIfErr(t, err)
	return counter.Count
}

func totalDepositedOf(t *testing.T, z mock.MockZenon, domainId uint32, assetId types.Hash) *big.Int {
	t.Helper()
	counters, err := definition.GetConservationCounters(settlementStorage(t, z), domainId, assetId)
	common.FailIfErr(t, err)
	return counters.TotalDeposited
}

func balanceOf(t *testing.T, z mock.MockZenon, address types.Address, zts types.ZenonTokenStandard) int64 {
	t.Helper()
	amount, err := z.Chain().GetFrontierAccountStore(address).GetBalance(zts)
	common.FailIfErr(t, err)
	if amount == nil {
		return 0
	}
	return amount.Int64()
}

func TestSettlement_Deposit_Custody(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)
	znnAsset := assetIdFor(types.ZnnTokenStandard)
	configureAsset(t, z, 1, znnAsset)
	target := types.Hash{0x07}
	user := g.User1.Address
	start := balanceOf(t, z, user, types.ZnnTokenStandard)

	settlementCall(t, z, depositStep(user, types.ZnnTokenStandard, 100, 1, target, 5000), nil)
	z.ExpectBalance(user, types.ZnnTokenStandard, start-100)
	if got := totalDepositedOf(t, z, 1, znnAsset); got.Cmp(big.NewInt(100)) != 0 {
		t.Fatalf("expected TotalDeposited 100, got %v", got)
	}
	first := expectInputRecord(t, z, 1, 0, types.ZeroHash, definition.InputKindDeposit, depositTail(target, 5000, znnAsset, 100), 0)
	total, err := definition.GetCumulativeDepositTotal(settlementStorage(t, z), 1, znnAsset)
	common.FailIfErr(t, err)
	if total.CumulativeDeposited.Cmp(big.NewInt(100)) != 0 {
		t.Fatalf("expected cumulative 100, got %v", total.CumulativeDeposited)
	}
	if got := inputCounterOf(t, z); got != 1 {
		t.Fatalf("expected counter 1, got %d", got)
	}

	// accepted, rejected, accepted: indices stay consecutive
	settlementCall(t, z, depositStep(user, types.QsrTokenStandard, 7, 1, target, 5000), constants.ErrInvalidToken)
	autoreceive(t, z, user)
	settlementCall(t, z, depositStep(user, types.ZnnTokenStandard, 5, 1, target, 5000), nil)
	if got := inputCounterOf(t, z); got != 2 {
		t.Fatalf("expected counter 2, got %d", got)
	}
	expectInputRecord(t, z, 1, 1, first, definition.InputKindDeposit, depositTail(target, 5000, znnAsset, 5), 0)
	if _, err := definition.GetDomainInputOrdinal(settlementStorage(t, z), 1, 2); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record at ordinal 2, got %v", err)
	}
}

func TestSettlement_Deposit_Rejections(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1, 2)
	znnAsset := assetIdFor(types.ZnnTokenStandard)
	configureAsset(t, z, 1, znnAsset)
	target := types.Hash{0x07}
	user := g.User1.Address
	start := balanceOf(t, z, user, types.ZnnTokenStandard)
	startQsr := balanceOf(t, z, user, types.QsrTokenStandard)

	expectUntouched := func() {
		t.Helper()
		autoreceive(t, z, user)
		z.ExpectBalance(user, types.ZnnTokenStandard, start)
		z.ExpectBalance(user, types.QsrTokenStandard, startQsr)
		if got := inputCounterOf(t, z); got != 0 {
			t.Fatalf("expected counter 0, got %d", got)
		}
		if got := totalDepositedOf(t, z, 1, znnAsset); got.Sign() != 0 {
			t.Fatalf("expected TotalDeposited 0, got %v", got)
		}
		if _, err := definition.GetDomainInputOrdinal(settlementStorage(t, z), 1, 0); err != constants.ErrDataNonExistent {
			t.Fatalf("expected no record, got %v", err)
		}
	}

	// unconfigured asset
	settlementCall(t, z, depositStep(user, types.QsrTokenStandard, 7, 1, target, 5000), constants.ErrInvalidToken)
	expectUntouched()

	// unregistered domain
	settlementCall(t, z, depositStep(user, types.ZnnTokenStandard, 7, 9, target, 5000), constants.ErrForbiddenParam)
	expectUntouched()

	// an asset configured for domain 1 only
	settlementCall(t, z, depositStep(user, types.ZnnTokenStandard, 7, 2, target, 5000), constants.ErrInvalidToken)
	expectUntouched()

	// a SetAssetConfig challenge that has started but not completed
	qsrAsset := assetIdFor(types.QsrTokenStandard)
	settlementCall(t, z, setAssetConfigStep(g.User5.Address, 1, qsrAsset, big.NewInt(1000)), nil)
	settlementCall(t, z, depositStep(user, types.QsrTokenStandard, 7, 1, target, 5000), constants.ErrInvalidToken)
	expectUntouched()

	// a paused domain
	paused := phase1Domain(1)
	paused.Status = definition.DomainStatusPaused
	settlementCall(t, z, registerDomainStep(g.User5.Address, paused), nil)
	settlementCall(t, z, depositStep(user, types.ZnnTokenStandard, 7, 1, target, 5000), constants.ErrForbiddenParam)
	expectUntouched()

	settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(1)), nil)
	settlementCall(t, z, depositStep(user, types.ZnnTokenStandard, 7, 1, target, 5000), nil)
	if got := inputCounterOf(t, z); got != 1 {
		t.Fatalf("expected counter 1, got %d", got)
	}
	expectInputRecord(t, z, 1, 0, types.ZeroHash, definition.InputKindDeposit, depositTail(target, 5000, znnAsset, 7), 0)
}

func TestSettlement_Deposit_SendValidation(t *testing.T) {
	z := newSettlementZenon(t)
	target := types.Hash{0x07}

	z.InsertSendBlock(depositStep(g.User1.Address, types.ZnnTokenStandard, 0, 1, target, 5000), constants.ErrInvalidTokenOrAmount, mock.SkipVmChanges)
	z.InsertNewMomentum()

	z.InsertSendBlock(depositStep(g.User1.Address, types.ZnnTokenStandard, 1, 1, target, math.MaxInt64), constants.ErrForbiddenParam, mock.SkipVmChanges)
	z.InsertNewMomentum()
}

// issueUserToken issues a token owned by g.User1 and returns its ZTS.
func issueUserToken(t *testing.T, z mock.MockZenon) types.ZenonTokenStandard {
	t.Helper()
	z.SaveLogs(common.EmbeddedLogger)
	settlementCall(t, z, issue(g.User1.Address, "test.tok3n_na-m3", "TEST", "", big.NewInt(100), big.NewInt(1000), 1, true, true, false), nil)
	autoreceive(t, z, g.User1.Address)
	list, err := embedded.NewTokenApi(z).GetByOwner(g.User1.Address, 0, 10)
	common.FailIfErr(t, err)
	if list.Count != 1 {
		t.Fatalf("expected 1 issued token, got %d", list.Count)
	}
	return list.List[0].ZenonTokenStandard
}

// moveTokenToBridge transfers the ownership of zts from g.User1 to an
// embedded contract.
func moveTokenToBridge(t *testing.T, z mock.MockZenon, zts types.ZenonTokenStandard) {
	t.Helper()
	settlementCall(t, z, &nom.AccountBlock{
		Address:   g.User1.Address,
		ToAddress: types.TokenContract,
		Data: definition.ABIToken.PackMethodPanic(definition.UpdateTokenMethodName,
			zts, types.BridgeContract, true, true),
	}, nil)
}

func assetConfigOf(t *testing.T, z mock.MockZenon, domainId uint32, assetId types.Hash) (*definition.AssetConfig, error) {
	t.Helper()
	return definition.GetAssetConfig(settlementStorage(t, z), domainId, assetId)
}

func TestSettlement_Deposit_UserTokenWritesUncappedConfig(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1, 2)
	zts := issueUserToken(t, z)
	asset := assetIdFor(zts)
	target := types.Hash{0x07}
	user := g.User1.Address

	settlementCall(t, z, setAssetConfigStep(g.User5.Address, 1, asset, big.NewInt(1000)), constants.ErrForbiddenParam)
	if _, err := assetConfigOf(t, z, 1, asset); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record, got %v", err)
	}

	paused := phase1Domain(1)
	paused.Status = definition.DomainStatusPaused
	settlementCall(t, z, registerDomainStep(g.User5.Address, paused), nil)
	settlementCall(t, z, depositStep(user, zts, 10, 1, target, 5000), constants.ErrForbiddenParam)
	autoreceive(t, z, user)
	if _, err := assetConfigOf(t, z, 1, asset); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record in a paused domain, got %v", err)
	}
	settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(1)), nil)

	settlementCall(t, z, depositStep(user, zts, 10, 1, target, 5000), nil)
	config, err := assetConfigOf(t, z, 1, asset)
	common.FailIfErr(t, err)
	if config.MaxBatchWithdrawal.Cmp(common.BigP256m1) != 0 {
		t.Fatalf("expected uncapped record, got %v", config.MaxBatchWithdrawal)
	}
	if got := totalDepositedOf(t, z, 1, asset); got.Cmp(big.NewInt(10)) != 0 {
		t.Fatalf("expected TotalDeposited 10, got %v", got)
	}
	if _, err := assetConfigOf(t, z, 2, asset); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record in domain 2, got %v", err)
	}

	moveTokenToBridge(t, z, zts)
	settlementCall(t, z, depositStep(user, zts, 5, 1, target, 5000), nil)
	config, err = assetConfigOf(t, z, 1, asset)
	common.FailIfErr(t, err)
	if config.MaxBatchWithdrawal.Cmp(common.BigP256m1) != 0 {
		t.Fatalf("expected record to stay uncapped, got %v", config.MaxBatchWithdrawal)
	}
	if got := totalDepositedOf(t, z, 1, asset); got.Cmp(big.NewInt(15)) != 0 {
		t.Fatalf("expected TotalDeposited 15, got %v", got)
	}
	settlementCall(t, z, setAssetConfigStep(g.User5.Address, 1, asset, big.NewInt(1000)), constants.ErrForbiddenParam)

	settlementCall(t, z, depositStep(user, zts, 5, 2, target, 5000), constants.ErrInvalidToken)
	autoreceive(t, z, user)
	if _, err := assetConfigOf(t, z, 2, asset); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record in domain 2, got %v", err)
	}
}

func TestSettlement_CallL2_UserTokenWritesUncappedConfig(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)
	zts := issueUserToken(t, z)
	asset := assetIdFor(zts)

	settlementCall(t, z, callL2Step(g.User1.Address, zts, 10, 1, types.Hash{0x07}, 5000, []byte{0x01}), nil)
	config, err := assetConfigOf(t, z, 1, asset)
	common.FailIfErr(t, err)
	if config.MaxBatchWithdrawal.Cmp(common.BigP256m1) != 0 {
		t.Fatalf("expected uncapped record, got %v", config.MaxBatchWithdrawal)
	}
	if got := totalDepositedOf(t, z, 1, asset); got.Cmp(big.NewInt(10)) != 0 {
		t.Fatalf("expected TotalDeposited 10, got %v", got)
	}
}

func TestSettlement_EmbeddedOwnedAssetsStayAdminCapped(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)
	userToken := issueUserToken(t, z)
	moveTokenToBridge(t, z, userToken)
	user := g.User1.Address
	target := types.Hash{0x07}

	for _, zts := range []types.ZenonTokenStandard{types.ZnnTokenStandard, types.QsrTokenStandard, userToken} {
		asset := assetIdFor(zts)
		settlementCall(t, z, depositStep(user, zts, 5, 1, target, 5000), constants.ErrInvalidToken)
		autoreceive(t, z, user)
		if _, err := assetConfigOf(t, z, 1, asset); err != constants.ErrDataNonExistent {
			t.Fatalf("expected no record for %v, got %v", zts, err)
		}
		configureAsset(t, z, 1, asset)
		config, err := assetConfigOf(t, z, 1, asset)
		common.FailIfErr(t, err)
		if config.MaxBatchWithdrawal.Cmp(big.NewInt(1000)) != 0 {
			t.Fatalf("expected cap 1000 for %v, got %v", zts, config.MaxBatchWithdrawal)
		}
		settlementCall(t, z, depositStep(user, zts, 5, 1, target, 5000), nil)
	}
}

func TestSettlement_Deposit_RelayPauseIgnoredSubmitPauseRejects(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)
	configureAsset(t, z, 1, assetIdFor(types.ZnnTokenStandard))

	settlementCall(t, z, pauseStep(g.User5.Address, 0, true, definition.PauseScopeRelay, true), nil)
	settlementCall(t, z, depositStep(g.User1.Address, types.ZnnTokenStandard, 3, 1, types.Hash{0x07}, 5000), nil)
	if got := inputCounterOf(t, z); got != 1 {
		t.Fatalf("expected counter 1, got %d", got)
	}

	settlementCall(t, z, pauseStep(g.User5.Address, 0, true, definition.PauseScopeSubmit, true), nil)
	settlementCall(t, z, depositStep(g.User1.Address, types.ZnnTokenStandard, 3, 1, types.Hash{0x07}, 5000), constants.ErrSettlementSubmitPaused)
	if got := inputCounterOf(t, z); got != 1 {
		t.Fatalf("expected counter 1, got %d", got)
	}
}

// ============================================================================
// Chunked input
// ============================================================================

const chunkedDomain = uint32(1)

// chunkedPayload returns n deterministic bytes.
func chunkedPayload(n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(i*7 + 3)
	}
	return out
}

func chunkCountOf(totalSize uint64) uint32 {
	return uint32((totalSize + constants.MaxChunkData - 1) / constants.MaxChunkData)
}

func chunkedStartStep(from types.Address, domainId uint32, target types.Hash, plasmaLimit uint64, payloadHash types.Hash, totalSize uint64, chunkCount uint32) *nom.AccountBlock {
	return settlementStep(from, definition.SettlementChunkedInputStartMethodName,
		domainId, target, plasmaLimit, payloadHash, totalSize, chunkCount)
}

func chunkedChunkStep(from types.Address, domainId uint32, payloadHash types.Hash, index uint32, data []byte) *nom.AccountBlock {
	return settlementStep(from, definition.SettlementChunkedInputChunkMethodName,
		domainId, payloadHash, index, types.NewHash(data), data)
}

func chunkedFinalizeStep(from types.Address, domainId uint32, payloadHash types.Hash, zts types.ZenonTokenStandard, amount int64) *nom.AccountBlock {
	block := settlementStep(from, definition.SettlementChunkedInputFinalizeMethodName, domainId, payloadHash)
	block.TokenStandard = zts
	block.Amount = big.NewInt(amount)
	return block
}

// startChunked runs an accepted ChunkedInputStart for a payload of
// totalSize bytes, with target {0x07} and plasma limit 5000.
func startChunked(t *testing.T, z mock.MockZenon, from types.Address, payloadHash types.Hash, totalSize uint64) {
	t.Helper()
	settlementCall(t, z, chunkedStartStep(from, chunkedDomain, types.Hash{0x07}, 5000, payloadHash, totalSize, chunkCountOf(totalSize)), nil)
}

// completeChunked starts a chunked input of 100 bytes and sends its
// chunk.
func completeChunked(t *testing.T, z mock.MockZenon, from types.Address, payloadHash types.Hash) {
	t.Helper()
	startChunked(t, z, from, payloadHash, 100)
	sendChunks(t, z, from, payloadHash, chunkedPayload(100), 0)
}

// sendChunks runs accepted ChunkedInputChunk calls for the listed
// indices of payload, in the listed order.
func sendChunks(t *testing.T, z mock.MockZenon, from types.Address, payloadHash types.Hash, payload []byte, order ...uint32) {
	t.Helper()
	for _, i := range order {
		settlementCall(t, z, chunkedChunkStep(from, chunkedDomain, payloadHash, i, chunkData(payload, i)), nil)
	}
}

func chunkData(payload []byte, index uint32) []byte {
	start := int(index) * constants.MaxChunkData
	end := start + constants.MaxChunkData
	if end > len(payload) {
		end = len(payload)
	}
	return payload[start:end]
}

func chunkedRecordOf(t *testing.T, z mock.MockZenon, caller types.Address, payloadHash types.Hash) (*definition.ChunkedInputRecord, error) {
	t.Helper()
	return definition.GetChunkedInputRecord(settlementStorage(t, z), chunkedDomain, caller, payloadHash)
}

func expectChunkedRecord(t *testing.T, z mock.MockZenon, caller types.Address, payloadHash types.Hash) *definition.ChunkedInputRecord {
	t.Helper()
	record, err := chunkedRecordOf(t, z, caller, payloadHash)
	if err != nil {
		t.Fatalf("expected a chunked-input record, got %v", err)
	}
	return record
}

func expectNoChunkedRecord(t *testing.T, z mock.MockZenon, caller types.Address, payloadHash types.Hash) {
	t.Helper()
	if _, err := chunkedRecordOf(t, z, caller, payloadHash); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no chunked-input record, got %v", err)
	}
}

// expectNoChunkedRecordIn checks that domainId holds no record for the
// key.
func expectNoChunkedRecordIn(t *testing.T, z mock.MockZenon, domainId uint32, caller types.Address, payloadHash types.Hash) {
	t.Helper()
	if _, err := definition.GetChunkedInputRecord(settlementStorage(t, z), domainId, caller, payloadHash); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no chunked-input record in domain %d, got %v", domainId, err)
	}
}

func chunkEntryOf(t *testing.T, z mock.MockZenon, caller types.Address, payloadHash types.Hash, startHeight uint64, index uint32) (*definition.ChunkedInputChunk, error) {
	t.Helper()
	key := definition.ChunkedInputChunkKey{
		ChunkedInputRecordKey: definition.ChunkedInputRecordKey{DomainId: chunkedDomain, Caller: caller, PayloadHash: payloadHash},
		StartHeight:           startHeight,
		ChunkIndex:            index,
	}
	return definition.GetChunkedInputChunk(settlementStorage(t, z), key)
}

func expectChunkEntry(t *testing.T, z mock.MockZenon, caller types.Address, payloadHash types.Hash, startHeight uint64, index uint32, want types.Hash) {
	t.Helper()
	chunk, err := chunkEntryOf(t, z, caller, payloadHash, startHeight, index)
	if err != nil {
		t.Fatalf("expected chunk entry %d at start height %d, got %v", index, startHeight, err)
	}
	if chunk.ChunkHash != want {
		t.Fatalf("chunk entry %d holds %s, want %s", index, chunk.ChunkHash, want)
	}
}

func expectNoChunkEntry(t *testing.T, z mock.MockZenon, caller types.Address, payloadHash types.Hash, startHeight uint64, index uint32) {
	t.Helper()
	if _, err := chunkEntryOf(t, z, caller, payloadHash, startHeight, index); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no chunk entry %d at start height %d, got %v", index, startHeight, err)
	}
}

func expectStartQueue(t *testing.T, z mock.MockZenon, head, tail uint64) {
	t.Helper()
	meta, err := definition.GetChunkedInputStartQueueMeta(settlementStorage(t, z))
	common.FailIfErr(t, err)
	if meta.Head != head || meta.Tail != tail {
		t.Fatalf("expected start queue head %d tail %d, got head %d tail %d", head, tail, meta.Head, meta.Tail)
	}
}

func expectCounter(t *testing.T, z mock.MockZenon, want uint64) {
	t.Helper()
	if got := inputCounterOf(t, z); got != want {
		t.Fatalf("expected input counter %d, got %d", want, got)
	}
}

func feesCollectedOf(t *testing.T, z mock.MockZenon) *big.Int {
	t.Helper()
	counters, err := definition.GetFeeCounters(settlementStorage(t, z))
	common.FailIfErr(t, err)
	return counters.TotalFeesCollected
}

func expectFeesCollected(t *testing.T, z mock.MockZenon, want int64) {
	t.Helper()
	if got := feesCollectedOf(t, z); got.Cmp(big.NewInt(want)) != 0 {
		t.Fatalf("expected TotalFeesCollected %d, got %v", want, got)
	}
}

// setPayloadPrice stores a Periphery config through both calls of its
// time challenge.
func setPayloadPrice(t *testing.T, z mock.MockZenon, price int64) {
	t.Helper()
	constants.MinSoftDelay = 10
	settlementCall(t, z, setPeripheryConfigStep(g.User5.Address, big.NewInt(price), big.NewInt(1), constants.FallbackDelayMin), nil)
	advanceMomentums(t, z, constants.MinSoftDelay)
	settlementCall(t, z, setPeripheryConfigStep(g.User5.Address, big.NewInt(price), big.NewInt(1), constants.FallbackDelayMin), nil)
}

// newChunkedZenon starts a settlement chain with domain 1 registered and
// a payload price of 3 ZNN base units per byte.
func newChunkedZenon(t *testing.T) mock.MockZenon {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, chunkedDomain)
	setPayloadPrice(t, z, 3)
	return z
}

var chunkedPayloadHash = types.Hash{0xC0, 0xDE}

func TestSettlement_ChunkedInput_MultiChunkFlow(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	total := uint64(constants.MaxChunkData + 100)
	payload := chunkedPayload(int(total))
	fee := int64(total) * 3
	znnAsset := assetIdFor(types.ZnnTokenStandard)
	startBalance := balanceOf(t, z, user, types.ZnnTokenStandard)

	startChunked(t, z, user, chunkedPayloadHash, total)
	record := expectChunkedRecord(t, z, user, chunkedPayloadHash)
	if record.TotalSize != total || record.ChunkCount != 2 || record.ReceivedCount != 0 ||
		record.TargetContract != (types.Hash{0x07}) || record.PlasmaLimit != 5000 {
		t.Fatalf("unexpected record %+v", record)
	}
	sendChunks(t, z, user, chunkedPayloadHash, payload, 1, 0)
	record = expectChunkedRecord(t, z, user, chunkedPayloadHash)
	if record.ReceivedCount != 2 {
		t.Fatalf("expected ReceivedCount 2, got %d", record.ReceivedCount)
	}
	for i := uint32(0); i < 2; i++ {
		expectChunkEntry(t, z, user, chunkedPayloadHash, record.StartHeight, i, types.NewHash(chunkData(payload, i)))
	}
	expectCounter(t, z, 0)

	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, fee), nil)
	expectNoChunkedRecord(t, z, user, chunkedPayloadHash)
	expectNoChunkEntry(t, z, user, chunkedPayloadHash, record.StartHeight, 0)
	expectNoChunkEntry(t, z, user, chunkedPayloadHash, record.StartHeight, 1)
	expectCounter(t, z, 1)
	expectInputRecord(t, z, chunkedDomain, 0, types.ZeroHash, definition.InputKindChunkedInputFinalize, chunkedFinalizeTail(types.Hash{0x07}, 5000, chunkedPayloadHash, total, chunksHashOf(chunkData(payload, 0), chunkData(payload, 1))), fee)
	expectFeesCollected(t, z, fee)
	z.ExpectBalance(user, types.ZnnTokenStandard, startBalance-fee)
	counters, err := definition.GetConservationCounters(settlementStorage(t, z), chunkedDomain, znnAsset)
	common.FailIfErr(t, err)
	if counters.TotalDeposited.Sign() != 0 || counters.PendingWithdrawalReserve.Sign() != 0 || counters.TotalReleased.Sign() != 0 {
		t.Fatalf("expected untouched conservation counters, got %+v", counters)
	}
	cumulative, err := definition.GetCumulativeDepositTotal(settlementStorage(t, z), chunkedDomain, znnAsset)
	common.FailIfErr(t, err)
	if cumulative.CumulativeDeposited.Sign() != 0 {
		t.Fatalf("expected untouched cumulative total, got %v", cumulative.CumulativeDeposited)
	}

	// a consumed record frees its key
	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, fee), constants.ErrDataNonExistent)
	startChunked(t, z, user, chunkedPayloadHash, total)
	expectChunkedRecord(t, z, user, chunkedPayloadHash)
}

func TestSettlement_ChunkedInput_SingleChunkFlow(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	payload := chunkedPayload(100)

	startChunked(t, z, user, chunkedPayloadHash, 100)
	sendChunks(t, z, user, chunkedPayloadHash, payload, 0)
	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, 300), nil)
	expectNoChunkedRecord(t, z, user, chunkedPayloadHash)
	expectCounter(t, z, 1)
	expectInputRecord(t, z, chunkedDomain, 0, types.ZeroHash, definition.InputKindChunkedInputFinalize, chunkedFinalizeTail(types.Hash{0x07}, 5000, chunkedPayloadHash, 100, chunksHashOf(payload)), 300)
	expectFeesCollected(t, z, 300)
}

func TestSettlement_ChunkedInput_FullMultipleOfChunkSize(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	total := uint64(2 * constants.MaxChunkData)
	payload := chunkedPayload(int(total))

	startChunked(t, z, user, chunkedPayloadHash, total)
	sendChunks(t, z, user, chunkedPayloadHash, payload, 0, 1)
	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, int64(total)*3), nil)
	expectNoChunkedRecord(t, z, user, chunkedPayloadHash)
}

func TestSettlement_ChunkedInput_MaxPayloadEighteenChunks(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	total := uint64(testnetRuntimeConfig().MaxChunkedPayload)
	if chunks := chunkCountOf(total); chunks != 18 {
		t.Fatalf("expected the maximum payload to take 18 chunks, got %d", chunks)
	}
	payload := chunkedPayload(int(total))

	settlementCall(t, z, chunkedStartStep(user, chunkedDomain, types.Hash{0x07}, constants.MaxInputGas, chunkedPayloadHash, total, 18), nil)
	order := make([]uint32, 18)
	for i := range order {
		order[i] = uint32(i)
	}
	sendChunks(t, z, user, chunkedPayloadHash, payload, order...)
	if got := expectChunkedRecord(t, z, user, chunkedPayloadHash).ReceivedCount; got != 18 {
		t.Fatalf("expected ReceivedCount 18, got %d", got)
	}

	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, int64(total)*3), nil)
	expectNoChunkedRecord(t, z, user, chunkedPayloadHash)
	expectCounter(t, z, 1)
	expectFeesCollected(t, z, int64(total)*3)
}

func TestSettlement_ChunkedInput_FeeRejections(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	total := uint64(100)
	fee := int64(300)
	payload := chunkedPayload(int(total))
	startChunked(t, z, user, chunkedPayloadHash, total)
	sendChunks(t, z, user, chunkedPayloadHash, payload, 0)
	startBalance := balanceOf(t, z, user, types.ZnnTokenStandard)
	startQsr := balanceOf(t, z, user, types.QsrTokenStandard)
	startHeight := expectChunkedRecord(t, z, user, chunkedPayloadHash).StartHeight

	// send validation
	z.InsertSendBlock(chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, 0), constants.ErrInvalidTokenOrAmount, mock.SkipVmChanges)
	z.InsertNewMomentum()
	z.InsertSendBlock(chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.QsrTokenStandard, fee), constants.ErrInvalidTokenOrAmount, mock.SkipVmChanges)
	z.InsertNewMomentum()

	// receive validation
	for _, amount := range []int64{fee - 1, fee + 1} {
		settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, amount), constants.ErrInvalidTokenOrAmount)
		autoreceive(t, z, user)
		z.ExpectBalance(user, types.ZnnTokenStandard, startBalance)
		z.ExpectBalance(user, types.QsrTokenStandard, startQsr)
		expectChunkedRecord(t, z, user, chunkedPayloadHash)
		expectChunkEntry(t, z, user, chunkedPayloadHash, startHeight, 0, types.NewHash(payload))
		expectCounter(t, z, 0)
		expectFeesCollected(t, z, 0)
	}

	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, fee), nil)
	expectCounter(t, z, 1)
	expectFeesCollected(t, z, fee)
}

func TestSettlement_ChunkedInput_FeeKeptWhenChunksDoNotMatchPayloadHash(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	mismatched := types.Hash{0xEE}

	startChunked(t, z, user, mismatched, 100)
	sendChunks(t, z, user, mismatched, chunkedPayload(100), 0)
	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, mismatched, types.ZnnTokenStandard, 300), nil)
	expectNoChunkedRecord(t, z, user, mismatched)
	expectFeesCollected(t, z, 300)
}

func TestSettlement_ChunkedInput_StartRejections(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	total := uint64(100)
	target := types.Hash{0x07}
	maxPayload := uint64(testnetRuntimeConfig().MaxChunkedPayload)

	// duplicate live record from the same caller
	startChunked(t, z, user, chunkedPayloadHash, total)
	expectStartQueue(t, z, 0, 1)
	settlementCall(t, z, chunkedStartStep(user, chunkedDomain, target, 5000, chunkedPayloadHash, total, 1), constants.ErrForbiddenParam)
	expectStartQueue(t, z, 0, 1)

	// unregistered domain
	settlementCall(t, z, chunkedStartStep(user, 9, target, 5000, chunkedPayloadHash, total, 1), constants.ErrForbiddenParam)
	expectNoChunkedRecordIn(t, z, 9, user, chunkedPayloadHash)

	// paused domain
	registerDomains(t, z, 2)
	paused := phase1Domain(2)
	paused.Status = definition.DomainStatusPaused
	settlementCall(t, z, registerDomainStep(g.User5.Address, paused), nil)
	settlementCall(t, z, chunkedStartStep(user, 2, target, 5000, chunkedPayloadHash, total, 1), constants.ErrForbiddenParam)
	expectNoChunkedRecordIn(t, z, 2, user, chunkedPayloadHash)

	// per-domain bounds, checked at the receive
	over := types.Hash{0xAD}
	settlementCall(t, z, chunkedStartStep(user, chunkedDomain, target, 5000, over, maxPayload+1, chunkCountOf(maxPayload+1)), constants.ErrForbiddenParam)
	expectNoChunkedRecord(t, z, user, over)
	settlementCall(t, z, chunkedStartStep(user, chunkedDomain, target, constants.MaxInputGas+1, over, total, 1), constants.ErrForbiddenParam)
	expectNoChunkedRecord(t, z, user, over)
	expectStartQueue(t, z, 0, 1)

	// send validation
	other := types.Hash{0xAB}
	for name, block := range map[string]*nom.AccountBlock{
		"zero total size":      chunkedStartStep(user, chunkedDomain, target, 5000, other, 0, 0),
		"total size above u32": chunkedStartStep(user, chunkedDomain, target, 5000, other, math.MaxUint32+1, chunkCountOf(math.MaxUint32+1)),
		"chunk count too low":  chunkedStartStep(user, chunkedDomain, target, 5000, other, constants.MaxChunkData+1, 1),
		"chunk count too high": chunkedStartStep(user, chunkedDomain, target, 5000, other, total, 2),
		"chunk count zero":     chunkedStartStep(user, chunkedDomain, target, 5000, other, total, 0),
		"plasma limit too big": chunkedStartStep(user, chunkedDomain, target, math.MaxInt64, other, total, 1),
	} {
		t.Run(name, func(t *testing.T) { settlementRejectedAtSend(z, block) })
	}
	expectNoChunkedRecord(t, z, user, other)

	withAmount := chunkedStartStep(user, chunkedDomain, target, 5000, types.Hash{0xAC}, total, 1)
	withAmount.Amount = big.NewInt(1)
	z.InsertSendBlock(withAmount, constants.ErrInvalidTokenOrAmount, mock.SkipVmChanges)
	z.InsertNewMomentum()

	// both bounds are inclusive
	settlementCall(t, z, chunkedStartStep(user, chunkedDomain, target, constants.MaxInputGas, other, maxPayload, chunkCountOf(maxPayload)), nil)
	expectChunkedRecord(t, z, user, other)
	expectStartQueue(t, z, 0, 2)
	expectCounter(t, z, 0)
}

func TestSettlement_ChunkedInput_ChunkRejections(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	total := uint64(constants.MaxChunkData + 100)
	payload := chunkedPayload(int(total))
	chunk0 := chunkData(payload, 0)
	chunk1 := chunkData(payload, 1)

	// absent record
	settlementCall(t, z, chunkedChunkStep(user, chunkedDomain, chunkedPayloadHash, 0, chunk0), constants.ErrDataNonExistent)
	expectCounter(t, z, 0)

	startChunked(t, z, user, chunkedPayloadHash, total)
	expectCounter(t, z, 0)

	// a chunk from another address looks up its own key
	settlementCall(t, z, chunkedChunkStep(g.User2.Address, chunkedDomain, chunkedPayloadHash, 0, chunk0), constants.ErrDataNonExistent)
	record := expectChunkedRecord(t, z, user, chunkedPayloadHash)
	if record.ReceivedCount != 0 {
		t.Fatalf("expected the caller's ReceivedCount 0, got %d", record.ReceivedCount)
	}
	expectNoChunkEntry(t, z, user, chunkedPayloadHash, record.StartHeight, 0)
	expectCounter(t, z, 0)

	for _, tc := range []struct {
		index uint32
		data  []byte
	}{
		{2, chunk0},                 // index equals chunk count
		{0, chunk0[:len(chunk0)-1]}, // non-last chunk too short
		{1, append(append([]byte{}, chunk1...), 0x01)}, // last chunk too long
		{1, chunk1[:len(chunk1)-1]},                    // last chunk too short
		{0, chunk1},                                    // non-last chunk with the last chunk's length
	} {
		settlementCall(t, z, chunkedChunkStep(user, chunkedDomain, chunkedPayloadHash, tc.index, tc.data), constants.ErrForbiddenParam)
		autoreceive(t, z, user)
		expectCounter(t, z, 0)
	}
	record = expectChunkedRecord(t, z, user, chunkedPayloadHash)
	if record.ReceivedCount != 0 {
		t.Fatalf("expected ReceivedCount 0, got %d", record.ReceivedCount)
	}
	expectNoChunkEntry(t, z, user, chunkedPayloadHash, record.StartHeight, 0)
	expectNoChunkEntry(t, z, user, chunkedPayloadHash, record.StartHeight, 1)

	// duplicate index
	sendChunks(t, z, user, chunkedPayloadHash, payload, 0)
	expectCounter(t, z, 0)
	settlementCall(t, z, chunkedChunkStep(user, chunkedDomain, chunkedPayloadHash, 0, chunk0), constants.ErrForbiddenParam)
	expectCounter(t, z, 0)
	if got := expectChunkedRecord(t, z, user, chunkedPayloadHash).ReceivedCount; got != 1 {
		t.Fatalf("expected ReceivedCount 1 after the rejected duplicate, got %d", got)
	}

	// send validation
	badHash := settlementStep(user, definition.SettlementChunkedInputChunkMethodName,
		chunkedDomain, chunkedPayloadHash, uint32(1), types.Hash{0x01}, chunk1)
	settlementRejectedAtSend(z, badHash)
	oversize := chunkedPayload(constants.MaxChunkData + 1)
	settlementRejectedAtSend(z, chunkedChunkStep(user, chunkedDomain, chunkedPayloadHash, 1, oversize))
	settlementRejectedAtSend(z, chunkedChunkStep(user, chunkedDomain, chunkedPayloadHash, 1, []byte{}))
	withAmount := chunkedChunkStep(user, chunkedDomain, chunkedPayloadHash, 1, chunk1)
	withAmount.Amount = big.NewInt(1)
	z.InsertSendBlock(withAmount, constants.ErrInvalidTokenOrAmount, mock.SkipVmChanges)
	z.InsertNewMomentum()
	expectCounter(t, z, 0)
}

func TestSettlement_ChunkedInput_FinalizeRejections(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	total := uint64(constants.MaxChunkData + 100)
	payload := chunkedPayload(int(total))
	fee := int64(total) * 3

	startChunked(t, z, user, chunkedPayloadHash, total)
	sendChunks(t, z, user, chunkedPayloadHash, payload, 1)
	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, fee), constants.ErrForbiddenParam)
	autoreceive(t, z, user)
	expectChunkedRecord(t, z, user, chunkedPayloadHash)
	expectCounter(t, z, 0)
	expectFeesCollected(t, z, 0)

	sendChunks(t, z, user, chunkedPayloadHash, payload, 0)
	settlementCall(t, z, chunkedFinalizeStep(g.User2.Address, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, fee), constants.ErrDataNonExistent)
	expectChunkedRecord(t, z, user, chunkedPayloadHash)
	expectCounter(t, z, 0)
	expectFeesCollected(t, z, 0)

	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, fee), nil)
	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, fee), constants.ErrDataNonExistent)
	expectCounter(t, z, 1)
	expectFeesCollected(t, z, fee)
}

func TestSettlement_ChunkedInput_FinalizeWithoutPeripheryConfig(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, chunkedDomain)
	user := g.User1.Address
	startBalance := balanceOf(t, z, user, types.ZnnTokenStandard)

	startChunked(t, z, user, chunkedPayloadHash, 100)
	sendChunks(t, z, user, chunkedPayloadHash, chunkedPayload(100), 0)
	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, 300), constants.ErrDataNonExistent)
	autoreceive(t, z, user)
	z.ExpectBalance(user, types.ZnnTokenStandard, startBalance)
	expectChunkedRecord(t, z, user, chunkedPayloadHash)
	expectCounter(t, z, 0)
	expectFeesCollected(t, z, 0)
}

// The expiry window spans enough momentums to trigger the periodic
// contract updates, whose debug logs the shared setup would reject.
func newChunkedExpiryZenon(t *testing.T) mock.MockZenon {
	z := mock.NewMockZenon(t)
	t.Cleanup(z.StopPanic)
	activateOffchainExecution(t, z)
	saveBridgeConstants(t)
	savedAdmin := types.NetworkAdmin
	types.NetworkAdmin = g.User5.Address
	t.Cleanup(func() { types.NetworkAdmin = savedAdmin })
	registerDomains(t, z, chunkedDomain)
	setPayloadPrice(t, z, 3)
	return z
}

func TestSettlement_ChunkedInput_Expiry(t *testing.T) {
	z := newChunkedExpiryZenon(t)
	user := g.User1.Address
	payload := chunkedPayload(100)

	startChunked(t, z, user, chunkedPayloadHash, 100)
	first := expectChunkedRecord(t, z, user, chunkedPayloadHash)
	sendChunks(t, z, user, chunkedPayloadHash, payload, 0)
	expectCounter(t, z, 0)

	advanceMomentums(t, z, constants.ChunkedInputExpiryWindow)
	settlementCall(t, z, chunkedChunkStep(user, chunkedDomain, chunkedPayloadHash, 0, payload), constants.ErrDataNonExistent)
	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, 300), constants.ErrDataNonExistent)
	expectCounter(t, z, 0)
	// an expired record stays stored until a start sweeps it
	expectChunkedRecord(t, z, user, chunkedPayloadHash)

	startChunked(t, z, user, chunkedPayloadHash, 100)
	second := expectChunkedRecord(t, z, user, chunkedPayloadHash)
	if second.StartHeight <= first.StartHeight+constants.ChunkedInputExpiryWindow-1 {
		t.Fatalf("expected a fresh start height, got %d after %d", second.StartHeight, first.StartHeight)
	}
	if second.ReceivedCount != 0 {
		t.Fatalf("expected ReceivedCount 0 after the restart, got %d", second.ReceivedCount)
	}
	expectNoChunkEntry(t, z, user, chunkedPayloadHash, second.StartHeight, 0)
	expectNoChunkEntry(t, z, user, chunkedPayloadHash, first.StartHeight, 0)
	expectStartQueue(t, z, 1, 2)
	expectCounter(t, z, 0)
}

func TestSettlement_ChunkedInput_ExpirySweep(t *testing.T) {
	z := newChunkedExpiryZenon(t)
	u1, u2 := g.User1.Address, g.User2.Address
	payload := chunkedPayload(100)
	chunkHash := types.NewHash(payload)
	x1, x2, f, y := types.Hash{0xA1}, types.Hash{0xA2}, types.Hash{0xA3}, types.Hash{0xA4}
	k := chunkedPayloadHash

	startChunked(t, z, u1, x1, 100)
	x1Start := expectChunkedRecord(t, z, u1, x1).StartHeight
	sendChunks(t, z, u1, x1, payload, 0)
	startChunked(t, z, u1, x2, 100)
	startChunked(t, z, u1, k, 100)
	kOld := expectChunkedRecord(t, z, u1, k).StartHeight
	sendChunks(t, z, u1, k, payload, 0)
	startChunked(t, z, u2, f, 100)
	fStart := expectChunkedRecord(t, z, u2, f).StartHeight
	sendChunks(t, z, u2, f, payload, 0)
	settlementCall(t, z, chunkedFinalizeStep(u2, chunkedDomain, f, types.ZnnTokenStandard, 300), nil)
	expectCounter(t, z, 1)
	expectStartQueue(t, z, 0, 4)

	advanceMomentums(t, z, constants.ChunkedInputExpiryWindow)
	settlementCall(t, z, chunkedStartStep(u1, 9, types.Hash{0x07}, 5000, k, 100, 1), constants.ErrForbiddenParam)
	expectStartQueue(t, z, 0, 4)
	expectChunkedRecord(t, z, u1, x1)

	startChunked(t, z, u1, k, 100)
	expectCounter(t, z, 1)
	expectNoChunkedRecord(t, z, u1, x1)
	expectNoChunkEntry(t, z, u1, x1, x1Start, 0)
	expectNoChunkedRecord(t, z, u1, x2)
	kNew := expectChunkedRecord(t, z, u1, k)
	if kNew.StartHeight <= kOld || kNew.ReceivedCount != 0 {
		t.Fatalf("unexpected restarted record %+v after start height %d", kNew, kOld)
	}
	expectChunkEntry(t, z, u1, k, kOld, 0, chunkHash)
	expectStartQueue(t, z, 2, 5)

	sendChunks(t, z, u1, k, payload, 0)
	expectCounter(t, z, 1)
	if got := expectChunkedRecord(t, z, u1, k).ReceivedCount; got != 1 {
		t.Fatalf("expected ReceivedCount 1, got %d", got)
	}

	startChunked(t, z, u2, y, 100)
	expectCounter(t, z, 1)
	kAfter := expectChunkedRecord(t, z, u1, k)
	if kAfter.StartHeight != kNew.StartHeight || kAfter.ReceivedCount != 1 {
		t.Fatalf("unexpected record %+v after the sweep of the predecessor's entry", kAfter)
	}
	expectChunkEntry(t, z, u1, k, kNew.StartHeight, 0, chunkHash)
	expectNoChunkEntry(t, z, u1, k, kOld, 0)
	expectNoChunkedRecord(t, z, u2, f)
	expectNoChunkEntry(t, z, u2, f, fStart, 0)
	expectStartQueue(t, z, 4, 6)

	settlementCall(t, z, chunkedFinalizeStep(u1, chunkedDomain, k, types.ZnnTokenStandard, 300), nil)
	expectCounter(t, z, 2)
	expectNoChunkedRecord(t, z, u1, k)
	expectNoChunkEntry(t, z, u1, k, kNew.StartHeight, 0)
}

func TestSettlement_ChunkedInput_RelayPauseIgnored(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	payload := chunkedPayload(100)

	settlementCall(t, z, pauseStep(g.User5.Address, 0, true, definition.PauseScopeRelay, true), nil)
	startChunked(t, z, user, chunkedPayloadHash, 100)
	sendChunks(t, z, user, chunkedPayloadHash, payload, 0)
	settlementCall(t, z, chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, 300), nil)
	expectCounter(t, z, 1)
}

func TestSettlement_ChunkedInput_SamePayloadHashTwoCallers(t *testing.T) {
	z := newChunkedZenon(t)
	payload := chunkedPayload(100)

	startChunked(t, z, g.User1.Address, chunkedPayloadHash, 100)
	sendChunks(t, z, g.User1.Address, chunkedPayloadHash, payload, 0)
	user1Record := expectChunkedRecord(t, z, g.User1.Address, chunkedPayloadHash)
	expectCounter(t, z, 0)

	startChunked(t, z, g.User2.Address, chunkedPayloadHash, 100)
	expectCounter(t, z, 0)

	after1 := expectChunkedRecord(t, z, g.User1.Address, chunkedPayloadHash)
	after2 := expectChunkedRecord(t, z, g.User2.Address, chunkedPayloadHash)
	if after1.StartHeight != user1Record.StartHeight {
		t.Fatalf("expected the first caller's start height to stay %d, got %d", user1Record.StartHeight, after1.StartHeight)
	}
	expectChunkEntry(t, z, g.User1.Address, chunkedPayloadHash, after1.StartHeight, 0, types.NewHash(payload))
	if after2.ReceivedCount != 0 {
		t.Fatalf("expected ReceivedCount 0 for the second caller, got %d", after2.ReceivedCount)
	}
	expectNoChunkEntry(t, z, g.User2.Address, chunkedPayloadHash, after2.StartHeight, 0)
	if after2.Caller != g.User2.Address || after1.Caller != g.User1.Address {
		t.Fatalf("records carry the wrong caller")
	}
}

func TestSettlement_ChunkedInput_PlasmaPricing(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	full := chunkedPayload(constants.MaxChunkData)

	start := z.InsertSendBlock(chunkedStartStep(user, chunkedDomain, types.Hash{0x07}, 5000, chunkedPayloadHash, 100, 1), nil, mock.SkipVmChanges)
	wantStart := uint64(constants.EmbeddedSimplePlasma) + uint64(len(start.Data)-4)*constants.ABByteDataPlasma
	if len(start.Data) != 196 || start.BasePlasma != 65556 || start.BasePlasma != wantStart {
		t.Fatalf("expected start base plasma 65556 for 196 bytes (%d from the method tier and its argument bytes), got %d for %d bytes", wantStart, start.BasePlasma, len(start.Data))
	}
	z.InsertNewMomentum()

	chunk := z.InsertSendBlock(chunkedChunkStep(user, chunkedDomain, chunkedPayloadHash, 0, full), nil, mock.SkipVmChanges)
	want := uint64(constants.EmbeddedSimplePlasma) + uint64(len(chunk.Data)-4)*constants.ABByteDataPlasma
	if len(chunk.Data) != 15556 || chunk.BasePlasma != 1110036 || chunk.BasePlasma != want {
		t.Fatalf("expected chunk base plasma 1110036 for 15556 bytes, got %d for %d bytes", chunk.BasePlasma, len(chunk.Data))
	}
	z.InsertNewMomentum()
	stored, err := z.Chain().GetFrontierMomentumStore().GetAccountBlockByHash(chunk.Hash)
	common.FailIfErr(t, err)
	got, err := vm.CanonicalBasePlasma(z.Chain(), stored)
	common.FailIfErr(t, err)
	if got != chunk.BasePlasma {
		t.Fatalf("expected canonical base plasma %d, got %d", chunk.BasePlasma, got)
	}
	z.InsertNewMomentum()
}

func TestSettlement_ChunkedInput_ChunkSendsExhaustPlasma(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	full := chunkedPayload(constants.MaxChunkData)

	z.InsertNewMomentum()
	for i := 0; i < 18; i++ {
		z.InsertSendBlock(chunkedChunkStep(user, chunkedDomain, chunkedPayloadHash, 0, full), nil, mock.SkipVmChanges)
	}
	z.InsertSendBlock(chunkedChunkStep(user, chunkedDomain, chunkedPayloadHash, 0, full), constants.ErrNotEnoughPlasma, mock.SkipVmChanges)
	z.InsertNewMomentum()
	z.InsertNewMomentum()
}

// ============================================================================
// SubmitBatch
// ============================================================================

// batchCommitment encodes a protocol_version 2 commitment with a zero
// feeTotal, the wire height 0 and the given asset flow summary.
func batchCommitment(domainId uint32, batchId, first, last uint64, pre, post types.Hash, executor types.Address, summary []byte) []byte {
	return batchCommitmentWithFee(domainId, batchId, first, last, pre, post, executor, summary, new(big.Int))
}

// batchCommitmentWithFee is batchCommitment with the given feeTotal.
func batchCommitmentWithFee(domainId uint32, batchId, first, last uint64, pre, post types.Hash, executor types.Address, summary []byte, feeTotal *big.Int) []byte {
	var out []byte
	for _, v := range []uint16{2, 1, 1} {
		out = binary.BigEndian.AppendUint16(out, v)
	}
	out = binary.BigEndian.AppendUint32(out, domainId)
	out = binary.BigEndian.AppendUint64(out, batchId)
	out = binary.BigEndian.AppendUint64(out, first)
	out = binary.BigEndian.AppendUint64(out, last)
	out = append(out, pre.Bytes()...)
	out = append(out, post.Bytes()...)
	for _, b := range []byte{0x31, 0x33, 0x34} {
		out = append(out, hashFromByteForTest(b).Bytes()...)
	}
	out = append(out, 0)
	out = append(out, executor.Bytes()...)
	out = binary.BigEndian.AppendUint64(out, 0)
	out = append(out, summary...)
	var fee [32]byte
	feeTotal.FillBytes(fee[:])
	out = append(out, fee[:]...)
	return binary.BigEndian.AppendUint32(out, 0)
}

func znnDepositSummary(amount int64) []byte {
	out := binary.BigEndian.AppendUint32(nil, 1)
	out = append(out, assetIdFor(types.ZnnTokenStandard).Bytes()...)
	for _, v := range []int64{amount, 0} {
		var word [32]byte
		big.NewInt(v).FillBytes(word[:])
		out = append(out, word[:]...)
	}
	return out
}

func submitBatchStep(from types.Address, commitment []byte) *nom.AccountBlock {
	return settlementStep(from, definition.SettlementSubmitBatchMethodName, commitment)
}

func registerExecutorFully(t *testing.T, z mock.MockZenon, producer, executor types.Address) {
	t.Helper()
	settlementCall(t, z, registerExecutorStep(producer, executor), nil)
}

func TestSettlement_SubmitBatch_AcceptanceAndChaining(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	constants.MinAdministratorDelay = 10
	savedMin := constants.WithdrawalDelayMin
	constants.WithdrawalDelayMin = 10
	constants.MinRuntimeUpgradeDelay = 10
	t.Cleanup(func() { constants.WithdrawalDelayMin = savedMin })

	registerDomains(t, z, 1)
	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), nil)
	advanceMomentums(t, z, constants.MinSoftDelay)
	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), nil)
	configureAsset(t, z, 1, assetIdFor(types.ZnnTokenStandard))
	registerExecutorFully(t, z, g.Pillar1.Address, g.User1.Address)

	target := types.Hash{0x07}
	deposit := func(amount int64) {
		settlementCall(t, z, depositStep(g.User1.Address, types.ZnnTokenStandard, amount, 1, target, 5000), nil)
	}
	root := func(b byte) types.Hash { return hashFromByteForTest(b) }
	pre1 := root(0x51)

	znnAsset := assetIdFor(types.ZnnTokenStandard)
	deposit(100)
	deposit(5)
	chain := expectInputRecord(t, z, 1, 0, types.ZeroHash, definition.InputKindDeposit, depositTail(target, 5000, znnAsset, 100), 0)
	chain = expectInputRecord(t, z, 1, 1, chain, definition.InputKindDeposit, depositTail(target, 5000, znnAsset, 5), 0)
	head, err := definition.GetInputChainHead(settlementStorage(t, z), 1)
	common.FailIfErr(t, err)
	if head.Value != chain {
		t.Fatalf("head %s want %s", head.Value, chain)
	}
	oldVersion := batchCommitment(1, 0, 0, 1, types.ZeroHash, pre1, g.User1.Address, znnDepositSummary(105))
	oldVersion[1] = 1
	settlementRejectedAtSend(z, submitBatchStep(g.User1.Address, oldVersion))
	if cursor, err := definition.GetInputSequenceCursor(settlementStorage(t, z), 1); err != nil || cursor.NextBatchId != 0 {
		t.Fatalf("expected NextBatchId 0 after a protocol_version 1 submission, got %+v (%v)", cursor, err)
	}
	settlementCall(t, z, submitBatchStep(g.User1.Address, batchCommitment(1, 0, 0, 1, types.ZeroHash, pre1, g.User1.Address, znnDepositSummary(105))), nil)
	for ordinal := uint64(0); ordinal < 2; ordinal++ {
		if _, err := definition.GetDomainInputOrdinal(settlementStorage(t, z), 1, ordinal); err != constants.ErrDataNonExistent {
			t.Fatalf("ordinal %d: expected ErrDataNonExistent after acceptance, got %v", ordinal, err)
		}
	}
	head, err = definition.GetInputChainHead(settlementStorage(t, z), 1)
	common.FailIfErr(t, err)
	if head.Value != chain {
		t.Fatalf("head changed to %s want %s", head.Value, chain)
	}

	entry, err := definition.GetBatchEntry(settlementStorage(t, z), 1, 0)
	common.FailIfErr(t, err)
	if entry.ExecutorPillar != g.Pillar1Name || entry.State != definition.BatchStateSubmitted || entry.PostStateRoot != pre1 || entry.SubmittedAtHeight == 0 {
		t.Fatalf("unexpected entry %+v", entry)
	}
	if entry.FinalizeAtHeight-entry.SubmittedAtHeight != 10 {
		t.Fatalf("expected a delay of 10, got %d", entry.FinalizeAtHeight-entry.SubmittedAtHeight)
	}
	cursor, err := definition.GetInputSequenceCursor(settlementStorage(t, z), 1)
	common.FailIfErr(t, err)
	if cursor.ConsumedInputCount != 2 || cursor.NextBatchId != 1 {
		t.Fatalf("unexpected cursor %+v", cursor)
	}

	deposit(1)
	expectInputRecord(t, z, 1, 2, head.Value, definition.InputKindDeposit, depositTail(target, 5000, znnAsset, 1), 0)
	pre2 := root(0x52)
	settlementCall(t, z, submitBatchStep(g.User1.Address, batchCommitment(1, 1, 2, 2, pre1, pre2, g.User1.Address, znnDepositSummary(1))), nil)

	registerExecutorFully(t, z, g.Pillar2.Address, g.User2.Address)
	deposit(2)
	set, err := definition.GetExecutorSet(settlementStorage(t, z))
	common.FailIfErr(t, err)
	pillars, err := z.Chain().GetFrontierMomentumStore().GetActivePillars()
	common.FailIfErr(t, err)
	h := rpcFrontierHeight(t, z)
	if h/constants.FeeEpochMomentums != (h+6)/constants.FeeEpochMomentums {
		t.Fatalf("height %d is too close to an epoch boundary", h)
	}
	primary := implementation.ProposerPrimary(set, pillars, 1, h/constants.FeeEpochMomentums)
	primaryAddr, otherAddr := g.User1.Address, g.User2.Address
	if primary.PillarName == g.Pillar2Name {
		primaryAddr, otherAddr = g.User2.Address, g.User1.Address
	}
	settlementCall(t, z, submitBatchStep(primaryAddr, batchCommitment(1, 2, 3, 3, root(0x99), root(0x53), primaryAddr, znnDepositSummary(2))), constants.ErrForbiddenParam)
	settlementCall(t, z, submitBatchStep(otherAddr, batchCommitment(1, 2, 3, 3, pre2, root(0x53), otherAddr, znnDepositSummary(2))), constants.ErrPermissionDenied)
	settlementCall(t, z, submitBatchStep(primaryAddr, batchCommitment(1, 2, 3, 3, pre2, root(0x53), primaryAddr, znnDepositSummary(2))), nil)
	entry, err = definition.GetBatchEntry(settlementStorage(t, z), 1, 2)
	common.FailIfErr(t, err)
	if entry.ExecutorPillar != primary.PillarName {
		t.Fatalf("expected pillar %q, got %q", primary.PillarName, entry.ExecutorPillar)
	}

	deposit(3)
	settlementCall(t, z, pauseStep(g.User5.Address, 1, false, definition.PauseScopeSubmit, true), nil)
	settlementCall(t, z, submitBatchStep(primaryAddr, batchCommitment(1, 3, 4, 4, root(0x53), root(0x54), primaryAddr, znnDepositSummary(3))), constants.ErrSettlementSubmitPaused)
}

// ============================================================================
// RelayMessage and ReleaseWithdrawals
// ============================================================================

// outboxMessageOf encodes a 133-byte kind 1 outbox message of asset
// with an empty payload. A zero source marks a runtime-emitted refund.
func outboxMessageOf(asset, source types.Hash, input uint64, outbox uint32, to types.Address, amount int64) []byte {
	out := append([]byte{}, source.Bytes()...)
	out = binary.BigEndian.AppendUint64(out, input)
	out = binary.BigEndian.AppendUint32(out, outbox)
	out = append(out, 1)
	out = append(out, to.Bytes()...)
	out = append(out, asset.Bytes()...)
	var word [32]byte
	big.NewInt(amount).FillBytes(word[:])
	out = append(out, word[:]...)
	return binary.BigEndian.AppendUint32(out, 0)
}

// outboxMessage is outboxMessageOf for ZNN.
func outboxMessage(source types.Hash, input uint64, outbox uint32, to types.Address, amount int64) []byte {
	return outboxMessageOf(assetIdFor(types.ZnnTokenStandard), source, input, outbox, to, amount)
}

// outboxBurnOf encodes a 113-byte kind 2 outbox message burning asset
// with an empty payload.
func outboxBurnOf(asset, source types.Hash, input uint64, outbox uint32, amount int64) []byte {
	out := append([]byte{}, source.Bytes()...)
	out = binary.BigEndian.AppendUint64(out, input)
	out = binary.BigEndian.AppendUint32(out, outbox)
	out = append(out, 2)
	out = append(out, asset.Bytes()...)
	var word [32]byte
	big.NewInt(amount).FillBytes(word[:])
	out = append(out, word[:]...)
	return binary.BigEndian.AppendUint32(out, 0)
}

// outboxBurn is outboxBurnOf for ZNN.
func outboxBurn(source types.Hash, input uint64, outbox uint32, amount int64) []byte {
	return outboxBurnOf(assetIdFor(types.ZnnTokenStandard), source, input, outbox, amount)
}

// outboxTree builds the three-leaf batch-root Merkle tree: the third leaf is
// promoted past the first level and carries a one-step proof.
func outboxTree(leaves [][]byte) (root types.Hash, proofs [][]byte) {
	h := func(prefix byte, parts ...[]byte) []byte {
		return crypto.Hash(append([][]byte{{prefix}}, parts...)...)
	}
	l0, l1, l2 := h(0, leaves[0]), h(0, leaves[1]), h(0, leaves[2])
	n01 := h(1, l0, l1)
	rootBytes := h(1, n01, l2)
	step := func(side byte, sibling []byte) []byte { return append([]byte{side}, sibling...) }
	proof := func(steps ...[]byte) []byte {
		out := binary.BigEndian.AppendUint32(nil, uint32(len(steps)))
		for _, s := range steps {
			out = append(out, s...)
		}
		return out
	}
	return types.BytesToHashPanic(rootBytes), [][]byte{
		proof(step(1, l1), step(1, l2)),
		proof(step(0, l0), step(1, l2)),
		proof(step(0, n01)),
	}
}

func relayMessageStep(from types.Address, domainId uint32, batchId uint64, message, proof []byte) *nom.AccountBlock {
	return settlementStep(from, definition.SettlementRelayMessageMethodName, domainId, batchId, message, proof)
}

func releaseWithdrawalsStep(from types.Address, domainId uint32) *nom.AccountBlock {
	return settlementStep(from, definition.SettlementReleaseWithdrawalsMethodName, domainId)
}

// withdrawalFlowSummaryOf is the asset summary of a batch that credits
// deposits and debits the withdrawals its outbox carries.
func withdrawalFlowSummaryOf(asset types.Hash, credit, debit int64) []byte {
	out := binary.BigEndian.AppendUint32(nil, 1)
	out = append(out, asset.Bytes()...)
	for _, v := range []int64{credit, debit} {
		var word [32]byte
		big.NewInt(v).FillBytes(word[:])
		out = append(out, word[:]...)
	}
	return out
}

// withdrawalFlowSummary is withdrawalFlowSummaryOf for ZNN.
func withdrawalFlowSummary(credit, debit int64) []byte {
	return withdrawalFlowSummaryOf(assetIdFor(types.ZnnTokenStandard), credit, debit)
}

type withdrawalSetup struct {
	z      mock.MockZenon
	leaves [][]byte
	proofs [][]byte
}

// newWithdrawalZenon registers domain 1 with ZNN (cap 1000) and an
// executor, takes deposits of 100 ZNN from User2 (input 0) and 50 ZNN
// from User3 (input 1), and submits batch 0 over both with an outbox of
// three messages: a full refund of 100 to User2, a contract withdrawal
// of 10 to User4 and a partial refund of 30 to User3.
func newWithdrawalZenon(t *testing.T) *withdrawalSetup {
	return newOutboxZenon(t, [][]byte{
		outboxMessage(types.ZeroHash, 0, 0, g.User2.Address, 100),
		outboxMessage(hashFromByteForTest(0x77), 1, 0, g.User4.Address, 10),
		outboxMessage(types.ZeroHash, 1, 1, g.User3.Address, 30),
	})
}

// newOutboxZenon runs the newWithdrawalZenon setup over the given three
// outbox leaves.
func newOutboxZenon(t *testing.T, leaves [][]byte) *withdrawalSetup {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	constants.MinAdministratorDelay = 10
	savedMin := constants.WithdrawalDelayMin
	constants.WithdrawalDelayMin = 10
	constants.MinRuntimeUpgradeDelay = 10
	t.Cleanup(func() { constants.WithdrawalDelayMin = savedMin })

	registerDomains(t, z, 1)
	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), nil)
	advanceMomentums(t, z, constants.MinSoftDelay)
	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), nil)
	configureAsset(t, z, 1, assetIdFor(types.ZnnTokenStandard))
	registerExecutorFully(t, z, g.Pillar1.Address, g.User1.Address)

	target := types.Hash{0x07}
	settlementCall(t, z, depositStep(g.User2.Address, types.ZnnTokenStandard, 100, 1, target, 5000), nil)
	settlementCall(t, z, depositStep(g.User3.Address, types.ZnnTokenStandard, 50, 1, target, 5000), nil)

	root, proofs := outboxTree(leaves)
	commitment := batchCommitment(1, 0, 0, 1, types.ZeroHash, hashFromByteForTest(0x51), g.User1.Address, withdrawalFlowSummary(150, 140))
	copy(commitment[130:162], root.Bytes())
	settlementCall(t, z, submitBatchStep(g.User1.Address, commitment), nil)
	return &withdrawalSetup{z: z, leaves: leaves, proofs: proofs}
}

func (w *withdrawalSetup) relay(t *testing.T, i int, want error) {
	t.Helper()
	settlementCall(t, w.z, relayMessageStep(g.User1.Address, 1, 0, w.leaves[i], w.proofs[i]), want)
}

func (w *withdrawalSetup) finalize(t *testing.T) {
	t.Helper()
	entry, err := definition.GetBatchEntry(settlementStorage(t, w.z), 1, 0)
	common.FailIfErr(t, err)
	frMom, err := w.z.Chain().GetFrontierMomentumStore().GetFrontierMomentum()
	common.FailIfErr(t, err)
	if frMom.Height < entry.FinalizeAtHeight {
		advanceMomentums(t, w.z, entry.FinalizeAtHeight-frMom.Height)
	}
}

func (w *withdrawalSetup) counters(t *testing.T) *definition.ConservationCounters {
	t.Helper()
	c, err := definition.GetConservationCounters(settlementStorage(t, w.z), 1, assetIdFor(types.ZnnTokenStandard))
	common.FailIfErr(t, err)
	return c
}

func (w *withdrawalSetup) queued(t *testing.T) uint64 {
	t.Helper()
	meta, err := definition.GetReleaseQueueMeta(settlementStorage(t, w.z), 1)
	common.FailIfErr(t, err)
	return meta.Tail - meta.Head
}

func TestSettlement_RelayMessage_RegistersAndReleasesRefundsAndWithdrawals(t *testing.T) {
	w := newWithdrawalZenon(t)
	z := w.z

	// A batch that is still SUBMITTED cannot be relayed.
	w.relay(t, 0, constants.ErrForbiddenParam)
	if w.queued(t) != 0 {
		t.Fatal("a relay against a SUBMITTED batch queued a withdrawal")
	}

	w.finalize(t)
	for i := range w.leaves {
		w.relay(t, i, nil)
	}
	if w.queued(t) != 3 {
		t.Fatalf("expected 3 queued withdrawals, got %d", w.queued(t))
	}
	if c := w.counters(t); c.PendingWithdrawalReserve.Int64() != 140 || c.TotalReleased.Int64() != 0 || c.TotalDeposited.Int64() != 150 {
		t.Fatalf("counters after registration: %+v", c)
	}
	for i := range w.leaves {
		w.relay(t, i, constants.ErrSettlementOutboxProcessed)
	}
	if w.queued(t) != 3 {
		t.Fatal("a replay changed the queue")
	}

	// PAUSE_SUBMIT does not stop the release of a finalized batch.
	settlementCall(t, z, pauseStep(g.User5.Address, 1, false, definition.PauseScopeSubmit, true), nil)
	before := map[types.Address]int64{
		g.User2.Address: balanceOf(t, z, g.User2.Address, types.ZnnTokenStandard),
		g.User3.Address: balanceOf(t, z, g.User3.Address, types.ZnnTokenStandard),
		g.User4.Address: balanceOf(t, z, g.User4.Address, types.ZnnTokenStandard),
	}
	settlementCall(t, z, releaseWithdrawalsStep(g.User1.Address, 1), nil)
	for _, user := range []types.Address{g.User2.Address, g.User3.Address, g.User4.Address} {
		autoreceive(t, z, user)
	}
	z.InsertNewMomentum()
	for user, want := range map[types.Address]int64{g.User2.Address: 100, g.User3.Address: 30, g.User4.Address: 10} {
		if got := balanceOf(t, z, user, types.ZnnTokenStandard) - before[user]; got != want {
			t.Fatalf("balance delta of %s: got %d want %d", user, got, want)
		}
	}
	if c := w.counters(t); c.PendingWithdrawalReserve.Sign() != 0 || c.TotalReleased.Int64() != 140 {
		t.Fatalf("counters after release: %+v", c)
	}
	if w.queued(t) != 0 {
		t.Fatal("the queue is not drained")
	}

	// The empty queue fails before the rate limit applies, and a
	// registered message stays registered.
	settlementCall(t, z, releaseWithdrawalsStep(g.User1.Address, 1), constants.ErrNothingToWithdraw)
	w.relay(t, 0, constants.ErrSettlementOutboxProcessed)
}

func TestSettlement_RelayMessage_BurnsAtRelay(t *testing.T) {
	w := newOutboxZenon(t, [][]byte{
		outboxMessage(types.ZeroHash, 0, 0, g.User2.Address, 100),
		outboxBurn(hashFromByteForTest(0x77), 1, 0, 10),
		outboxMessage(types.ZeroHash, 1, 1, g.User3.Address, 30),
	})
	z := w.z
	w.finalize(t)
	supply := func() *big.Int {
		info, err := z.Chain().GetFrontierMomentumStore().GetTokenInfoByTs(types.ZnnTokenStandard)
		common.FailIfErr(t, err)
		return info.TotalSupply
	}
	before := supply()

	// The Token contract logs the burn.
	z.SaveLogs(common.EmbeddedLogger)
	w.relay(t, 1, nil)
	advanceMomentums(t, z, 2)

	if c := w.counters(t); c.TotalReleased.Int64() != 10 || c.PendingWithdrawalReserve.Sign() != 0 {
		t.Fatalf("counters after burn relay: %+v", c)
	}
	if w.queued(t) != 0 {
		t.Fatal("a burn joined the release queue")
	}
	if fell := new(big.Int).Sub(before, supply()); fell.Int64() != 10 {
		t.Fatalf("ZNN total supply fell by %s, want 10", fell)
	}
	w.relay(t, 1, constants.ErrSettlementOutboxProcessed)
}

func TestSettlement_RelayMessage_RelayPauseHaltsRegistrationAndRelease(t *testing.T) {
	w := newWithdrawalZenon(t)
	z := w.z
	w.finalize(t)
	w.relay(t, 0, nil)
	w.relay(t, 1, nil)

	settlementCall(t, z, pauseStep(g.User5.Address, 1, false, definition.PauseScopeRelay, true), nil)
	w.relay(t, 2, constants.ErrSettlementRelayPaused)
	settlementCall(t, z, releaseWithdrawalsStep(g.User1.Address, 1), constants.ErrSettlementRelayPaused)
	if w.queued(t) != 2 {
		t.Fatalf("expected 2 queued withdrawals, got %d", w.queued(t))
	}

	settlementCall(t, z, pauseStep(g.User5.Address, 1, false, definition.PauseScopeRelay, false), nil)
	// The rejected relay left its id free.
	w.relay(t, 2, nil)

	order := []types.Address{g.User2.Address, g.User4.Address, g.User3.Address}
	call := z.CallContract(releaseWithdrawalsStep(g.User1.Address, 1))
	z.InsertNewMomentum()
	z.InsertNewMomentum()
	call.Error(t, nil)

	// The descendant sends appear in registration order.
	sends := 0
	var heights []uint64
	for i, user := range order {
		unreceived, err := api.NewLedgerApi(z).GetUnreceivedBlocksByAddress(user, 0, 50)
		common.FailIfErr(t, err)
		for _, b := range unreceived.List {
			if b.AccountBlock.Address == types.SettlementContract {
				sends++
				heights = append(heights, b.AccountBlock.Height)
				want := []int64{100, 10, 30}[i]
				if b.AccountBlock.Amount.Int64() != want {
					t.Fatalf("send to %s: amount %v want %d", user, b.AccountBlock.Amount, want)
				}
			}
		}
	}
	if sends != 3 {
		t.Fatalf("expected 3 sends, got %d", sends)
	}
	if !(heights[0] < heights[1] && heights[1] < heights[2]) {
		t.Fatalf("send heights %v do not rise in registration order", heights)
	}
	if c := w.counters(t); c.PendingWithdrawalReserve.Sign() != 0 || c.TotalReleased.Int64() != 140 {
		t.Fatalf("counters after release: %+v", c)
	}
}

func TestSettlement_RelayMessage_RejectsBadInputs(t *testing.T) {
	w := newWithdrawalZenon(t)
	z := w.z
	w.finalize(t)

	// Unregistrable messages are rejected at send validation.
	embedded := outboxMessage(hashFromByteForTest(0x77), 5, 0, types.SettlementContract, 5)
	zero := outboxMessage(hashFromByteForTest(0x77), 6, 0, g.User4.Address, 0)
	for _, m := range [][]byte{embedded, zero, embedded[:132]} {
		settlementRejectedAtSend(z, relayMessageStep(g.User1.Address, 1, 0, m, []byte{0, 0, 0, 0}))
	}
	attached := relayMessageStep(g.User1.Address, 1, 0, w.leaves[0], w.proofs[0])
	attached.Amount = big.NewInt(1)
	z.InsertSendBlock(attached, constants.ErrInvalidTokenOrAmount, mock.SkipVmChanges)
	z.InsertNewMomentum()

	// A valid proof relayed under another batch or domain, a wrong
	// sibling and a count above the maximum depth are rejected.
	settlementCall(t, z, relayMessageStep(g.User1.Address, 1, 1, w.leaves[0], w.proofs[0]), constants.ErrForbiddenParam)
	settlementCall(t, z, relayMessageStep(g.User1.Address, 2, 0, w.leaves[0], w.proofs[0]), constants.ErrForbiddenParam)
	wrong := append([]byte{}, w.proofs[0]...)
	wrong[10] ^= 1
	settlementCall(t, z, relayMessageStep(g.User1.Address, 1, 0, w.leaves[0], wrong), constants.ErrForbiddenParam)
	settlementCall(t, z, relayMessageStep(g.User1.Address, 1, 0, w.leaves[0], append(append([]byte{}, w.proofs[0]...), 0)), constants.ErrForbiddenParam)
	settlementCall(t, z, relayMessageStep(g.User1.Address, 1, 0, w.leaves[0], binary.BigEndian.AppendUint32(nil, 33)), constants.ErrForbiddenParam)
	if w.queued(t) != 0 {
		t.Fatal("a rejected relay queued a withdrawal")
	}
	w.relay(t, 0, nil)
}

func TestSettlement_ReleaseWithdrawals_EmptyQueueIsRejected(t *testing.T) {
	w := newWithdrawalZenon(t)
	settlementCall(t, w.z, releaseWithdrawalsStep(g.User1.Address, 1), constants.ErrNothingToWithdraw)
	settlementCall(t, w.z, releaseWithdrawalsStep(g.User1.Address, 2), constants.ErrNothingToWithdraw)
}

// ============================================================================
// CallL2 and BuyStorage
// ============================================================================

func callL2Step(from types.Address, zts types.ZenonTokenStandard, amount int64, domainId uint32, target types.Hash, plasmaLimit uint64, payload []byte) *nom.AccountBlock {
	block := settlementStep(from, definition.SettlementCallL2MethodName, domainId, target, plasmaLimit, payload)
	block.TokenStandard = zts
	block.Amount = big.NewInt(amount)
	return block
}

func buyStorageStep(from types.Address, domainId uint32, contractId types.Hash, size uint64, zts types.ZenonTokenStandard, amount int64) *nom.AccountBlock {
	block := settlementStep(from, definition.SettlementBuyStorageMethodName, domainId, contractId, size)
	block.TokenStandard = zts
	block.Amount = big.NewInt(amount)
	return block
}

func pauseDomain(t *testing.T, z mock.MockZenon, domainId uint32) {
	t.Helper()
	paused := phase1Domain(domainId)
	paused.Status = definition.DomainStatusPaused
	settlementCall(t, z, registerDomainStep(g.User5.Address, paused), nil)
}

func ordinalOf(t *testing.T, z mock.MockZenon, domainId uint32, ordinal uint64) *definition.DomainInputOrdinal {
	t.Helper()
	o, err := definition.GetDomainInputOrdinal(settlementStorage(t, z), domainId, ordinal)
	common.FailIfErr(t, err)
	return o
}

// expectInputRecord is expectInputRecordWith for an input that is the
// only one of its domain in its momentum, with the runtime config the
// domain stores now.
func expectInputRecord(t *testing.T, z mock.MockZenon, domainId uint32, ordinal uint64, prev types.Hash, kind byte, tail []byte, fee int64) types.Hash {
	t.Helper()
	return expectInputRecordWith(t, z, domainId, ordinal, prev, kind, tail, fee, 0, types.NewHash(domainRecordOf(t, z, domainId).RuntimeConfig))
}

// expectInputRecordWith checks that the record at (domainId, ordinal)
// holds SHA3-256(prev ‖ InputRecord) for the send it names, rebuilt
// from L1 through the ledger API with the record's global index and the
// given momentum ordinal and runtime config hash, and returns that
// chain value.
func expectInputRecordWith(t *testing.T, z mock.MockZenon, domainId uint32, ordinal uint64, prev types.Hash, kind byte, tail []byte, fee int64, momentumOrdinal uint32, configHash types.Hash) types.Hash {
	t.Helper()
	o := ordinalOf(t, z, domainId, ordinal)
	send, err := api.NewLedgerApi(z).GetAccountBlockByHash(o.SourceAccountBlockHash)
	common.FailIfErr(t, err)
	if send.ConfirmationDetail == nil || send.PairedAccountBlock == nil {
		t.Fatalf("ordinal %d: send %s has no confirmation detail or paired receive", ordinal, o.SourceAccountBlockHash)
	}
	detail := send.ConfirmationDetail
	if got := send.PairedAccountBlock.MomentumAcknowledged.Height; got != detail.MomentumHeight {
		t.Fatalf("ordinal %d: receive acknowledges momentum %d, send confirmed at %d", ordinal, got, detail.MomentumHeight)
	}
	want := definition.NextInputChainValue(prev, &definition.InputRecord{
		InputEncoding:        common.JoinBytes([]byte{kind}, o.SourceAccountBlockHash.Bytes(), tail),
		GlobalInputIndex:     o.GlobalInputIndex,
		MomentumInputOrdinal: momentumOrdinal,
		MomentumHeight:       detail.MomentumHeight,
		MomentumTime:         uint64(detail.MomentumTimestamp),
		MomentumHash:         detail.MomentumHash,
		L1Sender:             send.Address,
		UsedPlasma:           send.TotalPlasma,
		Fee:                  big.NewInt(fee),
		RuntimeConfigHash:    configHash,
	})
	if o.InputChainValueAfter != want {
		t.Fatalf("ordinal %d: chain value %s want %s", ordinal, o.InputChainValueAfter, want)
	}
	return want
}

func u64be(v uint64) []byte { return binary.BigEndian.AppendUint64(nil, v) }

func u256be(v int64) []byte {
	var word [32]byte
	big.NewInt(v).FillBytes(word[:])
	return word[:]
}

// depositTail is the Deposit input encoding after its kind and source
// hash.
func depositTail(target types.Hash, plasmaLimit uint64, asset types.Hash, amount int64) []byte {
	return common.JoinBytes(target.Bytes(), u64be(plasmaLimit), asset.Bytes(), u256be(amount))
}

// callL2Tail is the CallL2 input encoding after its kind and source
// hash.
func callL2Tail(target types.Hash, plasmaLimit uint64, asset types.Hash, amount int64, payload []byte) []byte {
	return common.JoinBytes(depositTail(target, plasmaLimit, asset, amount), binary.BigEndian.AppendUint32(nil, uint32(len(payload))), payload)
}

// buyStorageTail is the BuyStorage input encoding after its kind and
// source hash.
func buyStorageTail(contractId types.Hash, size uint64) []byte {
	return common.JoinBytes(contractId.Bytes(), u64be(size))
}

// chunkedFinalizeTail is the ChunkedInputFinalize input encoding after
// its kind and source hash.
func chunkedFinalizeTail(target types.Hash, plasmaLimit uint64, payloadHash types.Hash, totalSize uint64, chunksHash types.Hash) []byte {
	return common.JoinBytes(target.Bytes(), u64be(plasmaLimit), payloadHash.Bytes(), u64be(totalSize), chunksHash.Bytes())
}

// chunksHashOf returns SHA3-256 over the SHA3-256 of each chunk, in
// order.
func chunksHashOf(chunks ...[]byte) types.Hash {
	var hashes []byte
	for _, chunk := range chunks {
		hashes = append(hashes, types.NewHash(chunk).Bytes()...)
	}
	return types.NewHash(hashes)
}

func TestSettlement_CallL2_WithAndWithoutValue(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)
	znnAsset := assetIdFor(types.ZnnTokenStandard)
	configureAsset(t, z, 1, znnAsset)
	target := types.Hash{0x07}
	user := g.User1.Address
	start := balanceOf(t, z, user, types.ZnnTokenStandard)

	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, 1, target, 5000, []byte("call")), nil)
	expectCounter(t, z, 1)
	valueLess := expectInputRecord(t, z, 1, 0, types.ZeroHash, definition.InputKindCallL2, callL2Tail(target, 5000, types.ZeroHash, 0, []byte("call")), 0)
	if got := totalDepositedOf(t, z, 1, znnAsset); got.Sign() != 0 {
		t.Fatalf("expected TotalDeposited 0, got %v", got)
	}
	z.ExpectBalance(user, types.ZnnTokenStandard, start)

	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 100, 1, target, 5000, []byte("call")), nil)
	expectCounter(t, z, 2)
	expectInputRecord(t, z, 1, 1, valueLess, definition.InputKindCallL2, callL2Tail(target, 5000, znnAsset, 100, []byte("call")), 0)
	z.ExpectBalance(user, types.ZnnTokenStandard, start-100)
	if got := totalDepositedOf(t, z, 1, znnAsset); got.Cmp(big.NewInt(100)) != 0 {
		t.Fatalf("expected TotalDeposited 100, got %v", got)
	}
	total, err := definition.GetCumulativeDepositTotal(settlementStorage(t, z), 1, znnAsset)
	common.FailIfErr(t, err)
	if total.CumulativeDeposited.Cmp(big.NewInt(100)) != 0 {
		t.Fatalf("expected cumulative 100, got %v", total.CumulativeDeposited)
	}
}

func TestSettlement_CallL2_ValueLessSkipsAssetConfig(t *testing.T) {
	z := newSettlementZenon(t)
	registerDomains(t, z, 1)

	// no asset is configured, and a QSR token standard carries no value
	settlementCall(t, z, callL2Step(g.User1.Address, types.QsrTokenStandard, 0, 1, types.Hash{0x07}, 0, nil), nil)
	expectCounter(t, z, 1)
	expectInputRecord(t, z, 1, 0, types.ZeroHash, definition.InputKindCallL2, callL2Tail(types.Hash{0x07}, 0, types.ZeroHash, 0, nil), 0)
}

func TestSettlement_CallL2_Rejections(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)
	znnAsset := assetIdFor(types.ZnnTokenStandard)
	configureAsset(t, z, 1, znnAsset)
	target := types.Hash{0x07}
	user := g.User1.Address
	start := balanceOf(t, z, user, types.ZnnTokenStandard)
	startQsr := balanceOf(t, z, user, types.QsrTokenStandard)

	expectUntouched := func() {
		t.Helper()
		autoreceive(t, z, user)
		z.ExpectBalance(user, types.ZnnTokenStandard, start)
		z.ExpectBalance(user, types.QsrTokenStandard, startQsr)
		expectCounter(t, z, 0)
		if got := totalDepositedOf(t, z, 1, znnAsset); got.Sign() != 0 {
			t.Fatalf("expected TotalDeposited 0, got %v", got)
		}
		if _, err := definition.GetDomainInputOrdinal(settlementStorage(t, z), 1, 0); err != constants.ErrDataNonExistent {
			t.Fatalf("expected no record, got %v", err)
		}
	}

	settlementCall(t, z, callL2Step(user, types.QsrTokenStandard, 7, 1, target, 5000, nil), constants.ErrInvalidToken)
	expectUntouched()

	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, 9, target, 5000, nil), constants.ErrForbiddenParam)
	expectUntouched()

	pauseDomain(t, z, 1)
	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 7, 1, target, 5000, nil), constants.ErrForbiddenParam)
	expectUntouched()
	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, 1, target, 5000, nil), nil)
	expectCounter(t, z, 1)
}

func TestSettlement_CallL2_SendValidation(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)
	user := g.User1.Address
	target := types.Hash{0x07}

	settlementRejectedAtSend(z, callL2Step(user, types.ZnnTokenStandard, 0, 1, target, 5000, make([]byte, constants.MaxOnChainCommitmentSize+1)))
	settlementRejectedAtSend(z, callL2Step(user, types.ZnnTokenStandard, 0, 1, target, math.MaxInt64, nil))
	expectCounter(t, z, 0)

	exact := z.InsertSendBlock(callL2Step(user, types.ZnnTokenStandard, 0, 1, target, 0, make([]byte, constants.MaxCallPayload)), nil, mock.SkipVmChanges)
	want := uint64(constants.EmbeddedSimplePlasma) + uint64(len(exact.Data)-4)*constants.ABByteDataPlasma
	if len(exact.Data) != 8356 || exact.BasePlasma != 620436 || exact.BasePlasma != want {
		t.Fatalf("expected base plasma 620436 for 8356 bytes (%d from the method tier and its argument bytes), got %d for %d bytes", want, exact.BasePlasma, len(exact.Data))
	}
	z.InsertNewMomentum()
	z.InsertNewMomentum()

	// an empty payload and the maximum plasma limit are accepted
	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, 1, target, constants.MaxInputGas, nil), nil)
	expectCounter(t, z, 2)
}

func TestSettlement_CallL2_RelayPauseIgnoredSubmitPauseRejects(t *testing.T) {
	z := newSettlementZenon(t)
	registerDomains(t, z, 1)

	settlementCall(t, z, pauseStep(g.User5.Address, 0, true, definition.PauseScopeRelay, true), nil)
	settlementCall(t, z, callL2Step(g.User1.Address, types.ZnnTokenStandard, 0, 1, types.Hash{0x07}, 1, nil), nil)
	expectCounter(t, z, 1)

	settlementCall(t, z, pauseStep(g.User5.Address, 0, true, definition.PauseScopeSubmit, true), nil)
	settlementCall(t, z, callL2Step(g.User1.Address, types.ZnnTokenStandard, 0, 1, types.Hash{0x07}, 1, nil), constants.ErrSettlementSubmitPaused)
	expectCounter(t, z, 1)
}

func TestSettlement_BuyStorage(t *testing.T) {
	z := newChunkedZenon(t)
	user := g.User1.Address
	contractId := types.Hash{0x77}
	znnAsset := assetIdFor(types.ZnnTokenStandard)
	start := balanceOf(t, z, user, types.ZnnTokenStandard)
	startQsr := balanceOf(t, z, user, types.QsrTokenStandard)

	settlementCall(t, z, buyStorageStep(user, chunkedDomain, contractId, 50, types.ZnnTokenStandard, 50), nil)
	expectCounter(t, z, 1)
	expectInputRecord(t, z, chunkedDomain, 0, types.ZeroHash, definition.InputKindBuyStorage, buyStorageTail(contractId, 50), 50)
	expectFeesCollected(t, z, 50)
	z.ExpectBalance(user, types.ZnnTokenStandard, start-50)
	if got := totalDepositedOf(t, z, chunkedDomain, znnAsset); got.Sign() != 0 {
		t.Fatalf("expected TotalDeposited 0, got %v", got)
	}

	// the payload price is not the state price
	settlementCall(t, z, buyStorageStep(user, chunkedDomain, contractId, 50, types.ZnnTokenStandard, 150), constants.ErrInvalidTokenOrAmount)
	autoreceive(t, z, user)
	z.ExpectBalance(user, types.ZnnTokenStandard, start-50)
	expectCounter(t, z, 1)
	expectFeesCollected(t, z, 50)

	// send validation
	z.InsertSendBlock(buyStorageStep(user, chunkedDomain, contractId, 50, types.QsrTokenStandard, 50), constants.ErrInvalidTokenOrAmount, mock.SkipVmChanges)
	z.InsertNewMomentum()
	z.InsertSendBlock(buyStorageStep(user, chunkedDomain, contractId, 50, types.ZnnTokenStandard, 0), constants.ErrInvalidTokenOrAmount, mock.SkipVmChanges)
	z.InsertNewMomentum()
	z.InsertSendBlock(buyStorageStep(user, chunkedDomain, contractId, 0, types.ZnnTokenStandard, 50), constants.ErrForbiddenParam, mock.SkipVmChanges)
	z.InsertNewMomentum()
	z.ExpectBalance(user, types.QsrTokenStandard, startQsr)
	expectCounter(t, z, 1)

	// an unregistered domain
	settlementCall(t, z, buyStorageStep(user, 9, contractId, 50, types.ZnnTokenStandard, 50), constants.ErrForbiddenParam)
	expectCounter(t, z, 1)

	pauseDomain(t, z, chunkedDomain)
	settlementCall(t, z, buyStorageStep(user, chunkedDomain, contractId, 50, types.ZnnTokenStandard, 50), constants.ErrForbiddenParam)
	autoreceive(t, z, user)
	z.ExpectBalance(user, types.ZnnTokenStandard, start-50)
	expectCounter(t, z, 1)
	expectFeesCollected(t, z, 50)
}

func TestSettlement_BuyStorage_WithoutPeripheryConfig(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, chunkedDomain)
	user := g.User1.Address
	start := balanceOf(t, z, user, types.ZnnTokenStandard)

	settlementCall(t, z, buyStorageStep(user, chunkedDomain, types.Hash{0x77}, 50, types.ZnnTokenStandard, 50), constants.ErrDataNonExistent)
	autoreceive(t, z, user)
	z.ExpectBalance(user, types.ZnnTokenStandard, start)
	expectCounter(t, z, 0)
	expectFeesCollected(t, z, 0)
}

// sendSettlementInput inserts the send block, lets Settlement receive
// it, and returns the hash of the inserted send.
func sendSettlementInput(t *testing.T, z mock.MockZenon, block *nom.AccountBlock) types.Hash {
	t.Helper()
	sent := z.InsertSendBlock(block, nil, mock.SkipVmChanges)
	z.InsertNewMomentum()
	z.InsertNewMomentum()
	return sent.Hash
}

func TestSettlement_OrdinalEntryNamesSend(t *testing.T) {
	z := newChunkedZenon(t)
	configureAsset(t, z, chunkedDomain, assetIdFor(types.ZnnTokenStandard))
	user := g.User1.Address
	target := types.Hash{0x07}
	payloadA := types.Hash{0xA1}

	var hashes []types.Hash
	send := func(block *nom.AccountBlock) {
		hashes = append(hashes, sendSettlementInput(t, z, block))
	}
	send(depositStep(user, types.ZnnTokenStandard, 100, chunkedDomain, target, 5000))
	send(callL2Step(user, types.ZnnTokenStandard, 50, chunkedDomain, target, 5000, []byte("call")))
	send(callL2Step(user, types.QsrTokenStandard, 0, chunkedDomain, target, 0, nil))
	settlementCall(t, z, chunkedStartStep(user, chunkedDomain, target, 5000, payloadA, 100, 1), nil)
	settlementCall(t, z, chunkedChunkStep(user, chunkedDomain, payloadA, 0, chunkedPayload(100)), nil)
	send(chunkedFinalizeStep(user, chunkedDomain, payloadA, types.ZnnTokenStandard, 300))
	send(buyStorageStep(user, chunkedDomain, types.Hash{0x77}, 50, types.ZnnTokenStandard, 50))

	seen := map[types.Hash]bool{}
	for _, h := range hashes {
		if seen[h] {
			t.Fatalf("send hash %s repeats", h)
		}
		seen[h] = true
	}
	for k, want := range hashes {
		o := ordinalOf(t, z, chunkedDomain, uint64(k))
		if o.GlobalInputIndex != uint64(k) {
			t.Fatalf("ordinal %d: global index %d want %d", k, o.GlobalInputIndex, k)
		}
		if o.SourceAccountBlockHash != want {
			t.Fatalf("ordinal %d: send hash %s want %s", k, o.SourceAccountBlockHash, want)
		}
	}

	znnAsset := assetIdFor(types.ZnnTokenStandard)
	chain := expectInputRecord(t, z, chunkedDomain, 0, types.ZeroHash, definition.InputKindDeposit, depositTail(target, 5000, znnAsset, 100), 0)
	chain = expectInputRecord(t, z, chunkedDomain, 1, chain, definition.InputKindCallL2, callL2Tail(target, 5000, znnAsset, 50, []byte("call")), 0)
	chain = expectInputRecord(t, z, chunkedDomain, 2, chain, definition.InputKindCallL2, callL2Tail(target, 0, types.ZeroHash, 0, nil), 0)
	chain = expectInputRecord(t, z, chunkedDomain, 3, chain, definition.InputKindChunkedInputFinalize, chunkedFinalizeTail(target, 5000, payloadA, 100, chunksHashOf(chunkedPayload(100))), 300)
	chain = expectInputRecord(t, z, chunkedDomain, 4, chain, definition.InputKindBuyStorage, buyStorageTail(types.Hash{0x77}, 50), 50)

	head, err := definition.GetInputChainHead(settlementStorage(t, z), chunkedDomain)
	common.FailIfErr(t, err)
	if head.Value != chain {
		t.Fatalf("head %s want %s", head.Value, chain)
	}
	info, err := embedded.NewSettlementApi(z).GetDomainInfo(chunkedDomain)
	common.FailIfErr(t, err)
	if info.InputChainHead != chain {
		t.Fatalf("domain info head %s want %s", info.InputChainHead, chain)
	}

	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, 9, target, 0, nil), constants.ErrForbiddenParam)
	if _, err := definition.GetDomainInputOrdinal(settlementStorage(t, z), 9, 0); err != constants.ErrDataNonExistent {
		t.Fatalf("rejected send: expected ErrDataNonExistent for domain 9, got %v", err)
	}
	if _, err := definition.GetDomainInputOrdinal(settlementStorage(t, z), chunkedDomain, uint64(len(hashes))); err != constants.ErrDataNonExistent {
		t.Fatalf("rejected send: expected ErrDataNonExistent past the last ordinal, got %v", err)
	}
}

func TestSettlement_GetProofVerifiesOrdinalEntry(t *testing.T) {
	z := mock.NewMockZenon(t)
	t.Cleanup(z.StopPanic)
	activateStateRoot(t, z)
	activateSporkByName(t, z, "spork-offchain-execution", types.OffchainExecutionSpork)
	activateEmbeddedRefundSpork(t, z)
	advanceMomentums(t, z, 10)

	savedAdmin := types.NetworkAdmin
	types.NetworkAdmin = g.User5.Address
	t.Cleanup(func() { types.NetworkAdmin = savedAdmin })

	registerDomains(t, z, 1)
	h := sendSettlementInput(t, z, callL2Step(g.User1.Address, types.ZnnTokenStandard, 0, 1, types.Hash{0x07}, 0, nil))

	ledgerApi := api.NewLedgerApi(z)
	m, err := ledgerApi.GetFrontierMomentum()
	common.FailIfErr(t, err)
	if m.Version != nom.StateRootMomentumVersion {
		t.Fatalf("frontier momentum version %d want %d", m.Version, nom.StateRootMomentumVersion)
	}

	rawKey := common.JoinBytes([]byte{0x03}, types.SettlementContract.Bytes(), []byte{0x04}, definition.DomainInputOrdinalKey(1, 0))
	resp, err := ledgerApi.GetProof(m.Height, rawKey)
	common.FailIfErr(t, err)
	if resp.Root != m.StateRoot {
		t.Fatalf("proof root %s != header StateRoot %s", resp.Root, m.StateRoot)
	}
	if len(resp.Value) == 0 {
		t.Fatalf("proof carries no value")
	}
	ok, err := trie.VerifyProofByPath(m.StateRoot, trie.Path(types.NewHash(rawKey)), resp.Value, resp.Proof)
	common.FailIfErr(t, err)
	if !ok {
		t.Fatalf("proof does not verify against the header StateRoot")
	}

	o := new(definition.DomainInputOrdinal)
	common.FailIfErr(t, definition.ABISettlement.UnpackVariable(o, definition.DomainInputOrdinalVariableName, resp.Value))
	if o.GlobalInputIndex != 0 || o.SourceAccountBlockHash != h {
		t.Fatalf("decoded entry %+v, want global index 0 and send hash %s", o, h)
	}

	tampered := append([]byte(nil), resp.Value...)
	tampered[len(tampered)-1] ^= 0x01
	if ok, _ := trie.VerifyProofByPath(m.StateRoot, trie.Path(types.NewHash(rawKey)), tampered, resp.Proof); ok {
		t.Fatalf("proof verifies a tampered value")
	}
}

// ============================================================================
// Domain record v2: runtimeConfig and genesisStateRoot
// ============================================================================

func TestSettlement_RegisterDomain_RejectsRuntimeConfigOutOfBounds(t *testing.T) {
	z := newSettlementZenon(t)
	cfg := func(mutate func(*definition.RuntimeConfig)) []byte { return encodedRuntimeConfig(mutate) }
	withBytes := func(b []byte) func(*domainParams) {
		return func(p *domainParams) { p.RuntimeConfig = b }
	}
	withConfig := func(mutate func(*definition.RuntimeConfig)) func(*domainParams) {
		return withBytes(cfg(mutate))
	}
	good := cfg(nil)
	badVersion := func(v byte) []byte {
		b := append([]byte{}, good...)
		b[1] = v
		return b
	}

	cases := []struct {
		name   string
		mutate func(*domainParams)
	}{
		{"empty runtimeConfig", withBytes([]byte{})},
		{"39 bytes", withBytes(good[:39])},
		{"41 bytes", withBytes(append(append([]byte{}, good...), 0))},
		{"version 0", withBytes(badVersion(0))},
		{"version 2", withBytes(badVersion(2))},
		{"maxCallPayload 0", withConfig(func(c *definition.RuntimeConfig) { c.MaxCallPayload = 0 })},
		{"maxInputGas 0", withConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas = 0 })},
		{"maxReturnData 0", withConfig(func(c *definition.RuntimeConfig) { c.MaxReturnData = 0 })},
		// also trips maxReturnData <= maxExecutionResult
		{"maxExecutionResult 0", withConfig(func(c *definition.RuntimeConfig) { c.MaxExecutionResult = 0 })},
		{"maxStateValueSize 0", withConfig(func(c *definition.RuntimeConfig) { c.MaxStateValueSize = 0 })},
		{"maxEventsPerExecution 0", withConfig(func(c *definition.RuntimeConfig) { c.MaxEventsPerExecution = 0 })},
		{"maxEventDataSize 0", withConfig(func(c *definition.RuntimeConfig) { c.MaxEventDataSize = 0 })},
		{"maxTopicsPerEvent 0", withConfig(func(c *definition.RuntimeConfig) { c.MaxTopicsPerEvent = 0 })},
		{"maxOutboxPerExecution 0", withConfig(func(c *definition.RuntimeConfig) { c.MaxOutboxPerExecution = 0 })},
		{"maxChunkedPayload 0", withConfig(func(c *definition.RuntimeConfig) { c.MaxChunkedPayload = 0 })},
		{"maxOutboxPerExecution 256", withConfig(func(c *definition.RuntimeConfig) { c.MaxOutboxPerExecution = 256 })},
		{"maxCallPayload above on-chain commitment size", withConfig(func(c *definition.RuntimeConfig) {
			c.MaxCallPayload = constants.MaxOnChainCommitmentSize + 1
		})},
		{"maxInputGas 2^63-1", withConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas = math.MaxInt64 })},
		{"maxReturnData above maxExecutionResult", withConfig(func(c *definition.RuntimeConfig) {
			c.MaxReturnData = c.MaxExecutionResult + 1
		})},
		{"maxExecutionResult above ceiling", withConfig(func(c *definition.RuntimeConfig) {
			c.MaxExecutionResult = constants.MaxRuntimeValueCeiling + 1
		})},
		{"maxStateValueSize above ceiling", withConfig(func(c *definition.RuntimeConfig) {
			c.MaxStateValueSize = constants.MaxRuntimeValueCeiling + 1
		})},
		{"maxEventDataSize above ceiling", withConfig(func(c *definition.RuntimeConfig) {
			c.MaxEventDataSize = constants.MaxRuntimeValueCeiling + 1
		})},
		{"storageFees 2", withConfig(func(c *definition.RuntimeConfig) { c.StorageFees = 2 })},
		{"runtimeKind 2", func(p *domainParams) { p.RuntimeKind = 2 }},
	}
	for _, c := range cases {
		p := phase1Domain(1)
		c.mutate(&p)
		settlementRejectedAtSend(z, registerDomainStep(g.User5.Address, p))
	}

	accepted := []struct {
		name   string
		mutate func(*definition.RuntimeConfig)
	}{
		{"maxInputGas 2^63-2", func(c *definition.RuntimeConfig) { c.MaxInputGas = math.MaxInt64 - 1 }},
		{"maxCallPayload at on-chain commitment size", func(c *definition.RuntimeConfig) { c.MaxCallPayload = constants.MaxOnChainCommitmentSize }},
		{"maxReturnData equals maxExecutionResult", func(c *definition.RuntimeConfig) { c.MaxReturnData = c.MaxExecutionResult }},
		{"byte-size fields at ceiling", func(c *definition.RuntimeConfig) {
			c.MaxExecutionResult = constants.MaxRuntimeValueCeiling
			c.MaxStateValueSize = constants.MaxRuntimeValueCeiling
			c.MaxEventDataSize = constants.MaxRuntimeValueCeiling
		}},
		{"storageFees runtime", func(c *definition.RuntimeConfig) { c.StorageFees = definition.StorageFeesRuntime }},
		{"maxOutboxPerExecution 255", func(c *definition.RuntimeConfig) { c.MaxOutboxPerExecution = 255 }},
	}
	for i, c := range accepted {
		id := uint32(i + 1)
		p := phase1Domain(id)
		p.RuntimeConfig = cfg(c.mutate)
		settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
		if got := domainRecordOf(t, z, id); !bytes.Equal(got.RuntimeConfig, p.RuntimeConfig) {
			t.Fatalf("%s: runtimeConfig not stored", c.name)
		}
	}
}

func TestSettlement_RegisterDomain_EVMWithGenesisRoot(t *testing.T) {
	z := newSettlementZenon(t)
	root := hashFromByteForTest(5)

	p := phase1Domain(1)
	p.RuntimeKind = definition.RuntimeKindEVM
	p.GenesisStateRoot = root
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)

	record := domainRecordOf(t, z, 1)
	if record.RuntimeKind != definition.RuntimeKindEVM || record.GenesisStateRoot != root {
		t.Fatalf("expected EVM record with genesis root, got %+v", record)
	}

	changed := p
	changed.GenesisStateRoot = hashFromByteForTest(6)
	settlementCall(t, z, registerDomainStep(g.User5.Address, changed), constants.ErrForbiddenParam)
	if h := challengeHash(t, z, "RegisterDomain/1"); !h.IsZero() {
		t.Fatalf("expected no pending challenge, got %v", h)
	}
	if got := domainRecordOf(t, z, 1); got.GenesisStateRoot != root {
		t.Fatalf("expected genesis root kept, got %v", got.GenesisStateRoot)
	}
}

func TestSettlement_InputAdmission_DomainBounds(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)
	narrow := phase1Domain(2)
	narrow.RuntimeConfig = encodedRuntimeConfig(func(c *definition.RuntimeConfig) {
		c.MaxCallPayload = 100
		c.MaxInputGas = 1000
	})
	settlementCall(t, z, registerDomainStep(g.User5.Address, narrow), nil)
	user := g.User1.Address
	target := types.Hash{0x07}
	start := balanceOf(t, z, user, types.ZnnTokenStandard)

	// domain 2 rejects at receive, writes nothing and refunds the value
	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, 2, target, 5000, make([]byte, 101)), constants.ErrForbiddenParam)
	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, 2, target, 1001, nil), constants.ErrForbiddenParam)
	settlementCall(t, z, depositStep(user, types.ZnnTokenStandard, 100, 2, target, 1001), constants.ErrForbiddenParam)
	autoreceive(t, z, user)
	z.ExpectBalance(user, types.ZnnTokenStandard, start)
	expectCounter(t, z, 0)

	// domain 2 admits the exact limits
	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, 2, target, 1000, make([]byte, 100)), nil)
	expectCounter(t, z, 1)

	// domain 1 admits what domain 2 rejects, and rejects above its own limits
	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, 1, target, 5000, make([]byte, 101)), nil)
	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, 1, target, 1001, nil), nil)
	expectCounter(t, z, 3)
	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, 1, target, 5000, make([]byte, constants.MaxCallPayload+1)), constants.ErrForbiddenParam)
	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, 1, target, constants.MaxInputGas+1, nil), constants.ErrForbiddenParam)
	expectCounter(t, z, 3)
}

func TestSettlement_BuyStorage_RejectsRuntimeStorageFees(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	p := phase1Domain(chunkedDomain)
	p.RuntimeConfig = encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.StorageFees = definition.StorageFeesRuntime })
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	setPayloadPrice(t, z, 3)
	user := g.User1.Address
	start := balanceOf(t, z, user, types.ZnnTokenStandard)

	settlementCall(t, z, buyStorageStep(user, chunkedDomain, types.Hash{0x77}, 50, types.ZnnTokenStandard, 50), constants.ErrForbiddenParam)
	autoreceive(t, z, user)
	z.ExpectBalance(user, types.ZnnTokenStandard, start)
	expectCounter(t, z, 0)
	expectFeesCollected(t, z, 0)
}

func TestSettlement_RegisterDomain_StoresDerivedHashPerRuntimeConfig(t *testing.T) {
	z := newSettlementZenon(t)
	a := phase1Domain(1)
	b := phase1Domain(2)
	b.RuntimeConfig = encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxChunkedPayload++ })
	settlementCall(t, z, registerDomainStep(g.User5.Address, a), nil)
	settlementCall(t, z, registerDomainStep(g.User5.Address, b), nil)

	ra, rb := domainRecordOf(t, z, 1), domainRecordOf(t, z, 2)
	if ra.StfSpecHash == rb.StfSpecHash {
		t.Fatalf("domains with different runtimeConfig share stfSpecHash %v", ra.StfSpecHash)
	}
	if ra.StfSpecHash != ra.ComputeStfSpecHash() || rb.StfSpecHash != rb.ComputeStfSpecHash() {
		t.Fatalf("stored stfSpecHash is not the derived hash")
	}
}

func TestSettlement_RegisterDomain_Phase1RuntimeConfigValues(t *testing.T) {
	z := newSettlementZenon(t)
	settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(1)), nil)
	got, err := definition.DecodeRuntimeConfig(domainRecordOf(t, z, 1).RuntimeConfig)
	common.FailIfErr(t, err)
	want := definition.RuntimeConfig{
		MaxCallPayload: 8192, MaxInputGas: 100_000_000, MaxReturnData: 4096,
		MaxExecutionResult: 32768, MaxStateValueSize: 16384, MaxEventsPerExecution: 64,
		MaxEventDataSize: 1024, MaxTopicsPerEvent: 4, MaxOutboxPerExecution: 32,
		MaxChunkedPayload: 262144, StorageFees: definition.StorageFeesSettlementQuota,
	}
	if *got != want {
		t.Fatalf("got %+v want %+v", *got, want)
	}
}

func TestSettlement_SetAssetConfig_RejectsAssetsWithoutAnEmbeddedOwner(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)

	unknown := assetIdFor(types.ZenonTokenStandard{9, 9, 9})
	settlementCall(t, z, setAssetConfigStep(g.User5.Address, 1, unknown, big.NewInt(1000)), constants.ErrForbiddenParam)
	if _, err := assetConfigOf(t, z, 1, unknown); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record, got %v", err)
	}

	notAZts := types.Hash{0x01}
	settlementRejectedAtSend(z, setAssetConfigStep(g.User5.Address, 1, notAZts, big.NewInt(1000)))
}

func TestSettlement_SetAssetConfig_AcceptsUserTokenOnceOwnedByEmbeddedContract(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)
	zts := issueUserToken(t, z)
	asset := assetIdFor(zts)

	settlementCall(t, z, setAssetConfigStep(g.User5.Address, 1, asset, big.NewInt(1000)), constants.ErrForbiddenParam)
	moveTokenToBridge(t, z, zts)
	configureAsset(t, z, 1, asset)
	config, err := assetConfigOf(t, z, 1, asset)
	common.FailIfErr(t, err)
	if config.MaxBatchWithdrawal.Cmp(big.NewInt(1000)) != 0 {
		t.Fatalf("expected cap 1000, got %v", config.MaxBatchWithdrawal)
	}
}

func TestSettlement_Deposit_ClassifiesEachDomainSeparately(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1, 2)
	zts := issueUserToken(t, z)
	asset := assetIdFor(zts)
	target := types.Hash{0x07}
	user := g.User1.Address

	settlementCall(t, z, depositStep(user, zts, 10, 2, target, 5000), nil)
	moveTokenToBridge(t, z, zts)

	settlementCall(t, z, depositStep(user, zts, 5, 1, target, 5000), constants.ErrInvalidToken)
	autoreceive(t, z, user)
	if _, err := assetConfigOf(t, z, 1, asset); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record in domain 1, got %v", err)
	}
	settlementCall(t, z, depositStep(user, zts, 5, 2, target, 5000), nil)
	config, err := assetConfigOf(t, z, 2, asset)
	common.FailIfErr(t, err)
	if config.MaxBatchWithdrawal.Cmp(common.BigP256m1) != 0 {
		t.Fatalf("expected record to stay uncapped, got %v", config.MaxBatchWithdrawal)
	}
	if got := totalDepositedOf(t, z, 2, asset); got.Cmp(big.NewInt(15)) != 0 {
		t.Fatalf("expected TotalDeposited 15, got %v", got)
	}
}

func TestSettlement_Deposit_UserTokenRejectedInputsWriteNoConfig(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)
	zts := issueUserToken(t, z)
	asset := assetIdFor(zts)
	target := types.Hash{0x07}
	user := g.User1.Address

	settlementCall(t, z, depositStep(user, zts, 10, 9, target, 5000), constants.ErrForbiddenParam)
	autoreceive(t, z, user)
	if _, err := assetConfigOf(t, z, 9, asset); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record, got %v", err)
	}
	if got := inputCounterOf(t, z); got != 0 {
		t.Fatalf("expected counter 0, got %d", got)
	}
	if got := totalDepositedOf(t, z, 9, asset); got.Sign() != 0 {
		t.Fatalf("expected TotalDeposited 0, got %v", got)
	}
}

func TestSettlement_CallL2_ValuelessCallWritesNoConfig(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)
	zts := issueUserToken(t, z)
	asset := assetIdFor(zts)

	settlementCall(t, z, callL2Step(g.User1.Address, zts, 0, 1, types.Hash{0x07}, 5000, []byte{0x01}), nil)
	if _, err := assetConfigOf(t, z, 1, asset); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record, got %v", err)
	}
}

func TestSettlement_CallL2_EmbeddedOwnedTokenStaysAdminCapped(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	registerDomains(t, z, 1)
	zts := issueUserToken(t, z)
	moveTokenToBridge(t, z, zts)
	asset := assetIdFor(zts)
	user := g.User1.Address

	settlementCall(t, z, callL2Step(user, zts, 10, 1, types.Hash{0x07}, 5000, []byte{0x01}), constants.ErrInvalidToken)
	autoreceive(t, z, user)
	if _, err := assetConfigOf(t, z, 1, asset); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no record, got %v", err)
	}
}

// ============================================================================
// Time-challenge validity window and pause lifecycle
// ============================================================================

// callAt advances the chain so the call's receive sees height h, then
// runs the call and checks its receive error. The chain must be at most
// h-1.
func callAt(t *testing.T, z mock.MockZenon, h uint64, block *nom.AccountBlock, want error) {
	t.Helper()
	if frontier := frontierHeight(t, z); frontier+1 > h {
		t.Fatalf("frontier %d is too high for a call at %d", frontier, h)
	}
	z.InsertMomentumsTo(h - 1)
	settlementCall(t, z, block, want)
}

func pauseRecord(t *testing.T, z mock.MockZenon, domainId uint32, isGlobal bool) *definition.PauseState {
	t.Helper()
	var state *definition.PauseState
	var err error
	if isGlobal {
		state, err = definition.GetGlobalPauseState(settlementStorage(t, z))
	} else {
		state, err = definition.GetDomainPauseState(settlementStorage(t, z), domainId)
	}
	common.FailIfErr(t, err)
	return state
}

// pauseAt sends a Pause whose receive sees height h. An accepted call
// must stamp h on the scope's height.
func pauseAt(t *testing.T, z mock.MockZenon, h uint64, domainId uint32, isGlobal bool, scope uint8, active bool, want error) {
	t.Helper()
	callAt(t, z, h, pauseStep(g.User5.Address, domainId, isGlobal, scope, active), want)
	if want != nil {
		return
	}
	state := pauseRecord(t, z, domainId, isGlobal)
	stamped := state.SubmitHeight
	if scope == definition.PauseScopeRelay {
		stamped = state.RelayHeight
	}
	if stamped != h {
		t.Fatalf("expected the pause stamped at %d, got %d", h, stamped)
	}
}

func submitPausedAt(t *testing.T, z mock.MockZenon, domainId uint32, h uint64) bool {
	t.Helper()
	paused, err := definition.IsSubmitPaused(settlementStorage(t, z), domainId, h)
	common.FailIfErr(t, err)
	return paused
}

// newPauseZenon returns a chain with domains 1 and 2 registered, a
// pause that lasts 30 momenta and a cooldown of 10.
func newPauseZenon(t *testing.T) mock.MockZenon {
	z := newSettlementZenon(t)
	constants.MaxPauseDuration = 30
	constants.PauseCooldown = 10
	registerDomains(t, z, 1, 2)
	return z
}

const (
	pauseSubmit = definition.PauseScopeSubmit
	pauseRelay  = definition.PauseScopeRelay
	pauseBase   = uint64(100)
)

func TestSettlement_TimeChallenge_ValidityWindow(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	constants.ChallengeValidityWindow = 7
	D, W := constants.MinSoftDelay, constants.ChallengeValidityWindow
	a := embedded.NewSettlementApi(z)
	scope := definition.SettlementSetPeripheryConfigMethodName

	step := func(payload int64) *nom.AccountBlock {
		return setPeripheryConfigStep(g.User5.Address, big.NewInt(payload), big.NewInt(1), constants.FallbackDelayMin)
	}
	payloadOf := func() int64 {
		config, err := definition.GetPeripheryConfig(settlementStorage(t, z))
		if err == constants.ErrDataNonExistent {
			return 0
		}
		common.FailIfErr(t, err)
		return config.ZnnPerByteOfPayload.Int64()
	}
	challenge := func() *definition.SettlementChallenge {
		c, err := definition.GetSettlementChallenge(settlementStorage(t, z), scope)
		common.FailIfErr(t, err)
		return c
	}

	// 1. not due at s + D - 1, completes at s + D
	s := uint64(100)
	callAt(t, z, s, step(5), nil)
	callAt(t, z, s+D-1, step(5), constants.ErrTimeChallengeNotDue)
	if payloadOf() != 0 {
		t.Fatal("expected no config before the challenge completes")
	}
	callAt(t, z, s+D+2, step(5), nil)
	if payloadOf() != 5 {
		t.Fatalf("expected payload 5, got %d", payloadOf())
	}

	// 2. a second challenge completes at s + D + W
	s2 := uint64(140)
	callAt(t, z, s2, step(6), nil)
	callAt(t, z, s2+D+W, step(6), nil)
	if payloadOf() != 6 {
		t.Fatalf("expected payload 6, got %d", payloadOf())
	}

	// 3. called one momentum later it restarts
	s3 := uint64(180)
	callAt(t, z, s3, step(7), nil)
	callAt(t, z, s3+D+W+1, step(7), nil)
	if payloadOf() != 6 {
		t.Fatalf("expected the lapsed challenge not to apply, got payload %d", payloadOf())
	}
	if c := challenge(); c.StartHeight != s3+D+W+1 || c.Delay != D {
		t.Fatalf("expected a restart at %d with delay %d, got %+v", s3+D+W+1, D, c)
	}
	restart := challenge().StartHeight
	callAt(t, z, restart+D, step(7), nil)
	if payloadOf() != 7 {
		t.Fatalf("expected payload 7, got %d", payloadOf())
	}

	// 4. the RPC reports a live and a lapsed record
	s4 := uint64(250)
	callAt(t, z, s4, step(8), nil)
	live := timeChallengeByPrefix(t, a, scope)
	if live == nil || live.DueHeight != s4+D || live.ExpiresAtHeight != s4+D+W+1 || live.IsExpired {
		t.Fatalf("unexpected live challenge %+v", live)
	}
	z.InsertMomentumsTo(s4 + D + W + 1)
	lapsed := timeChallengeByPrefix(t, a, scope)
	if lapsed == nil || lapsed.DueHeight != s4+D || lapsed.ExpiresAtHeight != s4+D+W+1 || !lapsed.IsExpired {
		t.Fatalf("unexpected lapsed challenge %+v", lapsed)
	}
}

func TestSettlement_Pause_LapsesWithoutCall(t *testing.T) {
	z := newPauseZenon(t)
	M := constants.MaxPauseDuration

	pauseAt(t, z, pauseBase, 1, false, pauseSubmit, true, nil)
	if !submitPausedAt(t, z, 1, pauseBase+M-1) || submitPausedAt(t, z, 1, pauseBase+M) {
		t.Fatal("expected the pause in force until set + MaxPauseDuration - 1")
	}
	pauseAt(t, z, pauseBase+10, 1, false, pauseSubmit, true, constants.ErrForbiddenParam)
	pauseAt(t, z, pauseBase+M+2, 1, false, pauseSubmit, false, constants.ErrForbiddenParam)
	if got := pauseRecord(t, z, 1, false).EndHeight(pauseSubmit); got != pauseBase+M {
		t.Fatalf("expected the end height to stay %d, got %d", pauseBase+M, got)
	}
}

func TestSettlement_Pause_CooldownPerScope(t *testing.T) {
	C := uint64(10)
	// setUp ends a pause of scope on domain 1 (or on the global scope)
	// at the returned height, by a lift or by lapsing.
	setUp := func(z mock.MockZenon, isGlobal, lifted bool, scope uint8) uint64 {
		pauseAt(t, z, pauseBase, 1, isGlobal, scope, true, nil)
		if lifted {
			pauseAt(t, z, pauseBase+5, 1, isGlobal, scope, false, nil)
			return pauseBase + 5
		}
		return pauseBase + constants.MaxPauseDuration
	}

	for _, lifted := range []bool{true, false} {
		name := map[bool]string{true: "lifted", false: "lapsed"}[lifted]

		t.Run("domain "+name+" rejects the same domain inside the cooldown", func(t *testing.T) {
			z := newPauseZenon(t)
			e := setUp(z, false, lifted, pauseSubmit)
			pauseAt(t, z, e+C-3, 2, false, pauseSubmit, true, nil)
			pauseAt(t, z, e+C-1, 1, false, pauseSubmit, true, constants.ErrForbiddenParam)
		})
		t.Run("domain "+name+" accepts the same domain after the cooldown", func(t *testing.T) {
			z := newPauseZenon(t)
			e := setUp(z, false, lifted, pauseSubmit)
			pauseAt(t, z, e+C, 1, false, pauseSubmit, true, nil)
		})
		t.Run("domain "+name+" leaves the other scope free", func(t *testing.T) {
			z := newPauseZenon(t)
			e := setUp(z, false, lifted, pauseSubmit)
			pauseAt(t, z, e+2, 1, false, pauseRelay, true, nil)
		})
		t.Run("domain relay "+name+" leaves the submit scope free", func(t *testing.T) {
			z := newPauseZenon(t)
			e := setUp(z, false, lifted, pauseRelay)
			pauseAt(t, z, e+2, 1, false, pauseSubmit, true, nil)
		})

		for _, domainId := range []uint32{1, 2} {
			t.Run(fmt.Sprintf("global %s rejects domain %d inside the cooldown", name, domainId), func(t *testing.T) {
				z := newPauseZenon(t)
				e := setUp(z, true, lifted, pauseSubmit)
				pauseAt(t, z, e+C-1, domainId, false, pauseSubmit, true, constants.ErrForbiddenParam)
			})
			t.Run(fmt.Sprintf("global %s accepts domain %d after the cooldown", name, domainId), func(t *testing.T) {
				z := newPauseZenon(t)
				e := setUp(z, true, lifted, pauseSubmit)
				pauseAt(t, z, e+C, domainId, false, pauseSubmit, true, nil)
			})
		}

		t.Run("global "+name+" rejects a global set inside the cooldown", func(t *testing.T) {
			z := newPauseZenon(t)
			e := setUp(z, true, lifted, pauseSubmit)
			pauseAt(t, z, e+C-1, 0, true, pauseSubmit, true, constants.ErrForbiddenParam)
		})
		t.Run("global "+name+" accepts a global set after the cooldown", func(t *testing.T) {
			z := newPauseZenon(t)
			e := setUp(z, true, lifted, pauseSubmit)
			pauseAt(t, z, e+C, 0, true, pauseSubmit, true, nil)
		})
	}
}

func TestSettlement_Pause_GlobalInForce(t *testing.T) {
	z := newPauseZenon(t)
	pauseAt(t, z, pauseBase, 0, true, pauseSubmit, true, nil)
	pauseAt(t, z, pauseBase+10, 0, true, pauseSubmit, true, constants.ErrForbiddenParam)
	pauseAt(t, z, pauseBase+12, 1, false, pauseSubmit, true, constants.ErrForbiddenParam)
	pauseAt(t, z, pauseBase+14, 2, false, pauseSubmit, true, constants.ErrForbiddenParam)
}

func TestSettlement_Pause_EscalationKeepsDomainRecord(t *testing.T) {
	t.Run("domain in force", func(t *testing.T) {
		z := newPauseZenon(t)
		M := constants.MaxPauseDuration
		pauseAt(t, z, pauseBase, 1, false, pauseSubmit, true, nil)
		before := pauseRecord(t, z, 1, false)

		pauseAt(t, z, pauseBase+5, 0, true, pauseSubmit, true, nil)
		if after := pauseRecord(t, z, 1, false); *after != *before {
			t.Fatalf("expected the domain record unchanged, got %+v want %+v", after, before)
		}
		pauseAt(t, z, pauseBase+10, 0, true, pauseSubmit, false, nil)
		if !submitPausedAt(t, z, 1, pauseBase+M-1) {
			t.Fatal("expected domain 1 in force until its own end after a global lift")
		}
		if submitPausedAt(t, z, 1, pauseBase+M) {
			t.Fatal("expected domain 1 to lapse at its own end")
		}
	})

	t.Run("domain cooling down", func(t *testing.T) {
		z := newPauseZenon(t)
		pauseAt(t, z, pauseBase, 1, false, pauseSubmit, true, nil)
		pauseAt(t, z, pauseBase+5, 1, false, pauseSubmit, false, nil)
		before := pauseRecord(t, z, 1, false)

		pauseAt(t, z, pauseBase+7, 0, true, pauseSubmit, true, nil)
		after := pauseRecord(t, z, 1, false)
		if *after != *before || after.EndHeight(pauseSubmit) != pauseBase+5 {
			t.Fatalf("expected the domain end height unchanged, got %+v want %+v", after, before)
		}
	})
}

func TestSettlement_Pause_LiftChecksOwnRecord(t *testing.T) {
	t.Run("a domain lift is accepted while the global scope covers the domain", func(t *testing.T) {
		z := newPauseZenon(t)
		M := constants.MaxPauseDuration
		pauseAt(t, z, pauseBase, 1, false, pauseSubmit, true, nil)
		q := pauseBase + 5
		pauseAt(t, z, q, 0, true, pauseSubmit, true, nil)

		h := pauseBase + 10
		pauseAt(t, z, h, 1, false, pauseSubmit, false, nil)
		if got := pauseRecord(t, z, 1, false).EndHeight(pauseSubmit); got != h {
			t.Fatalf("expected the domain end height %d, got %d", h, got)
		}
		if !submitPausedAt(t, z, 1, q+M-1) || submitPausedAt(t, z, 1, q+M) {
			t.Fatal("expected the global pause to keep covering the lifted domain until its own end")
		}
		if global := pauseRecord(t, z, 0, true); global.SubmitHeight != q || !global.SubmitPaused {
			t.Fatalf("expected the global record untouched, got %+v", global)
		}
	})

	t.Run("a lapsed domain record cannot be lifted under a global pause", func(t *testing.T) {
		z := newPauseZenon(t)
		M := constants.MaxPauseDuration
		pauseAt(t, z, pauseBase, 1, false, pauseSubmit, true, nil)
		pauseAt(t, z, pauseBase+5, 0, true, pauseSubmit, true, nil)

		pauseAt(t, z, pauseBase+M, 1, false, pauseSubmit, false, constants.ErrForbiddenParam)
		if got := pauseRecord(t, z, 1, false).EndHeight(pauseSubmit); got != pauseBase+M {
			t.Fatalf("expected the end height to stay %d, got %d", pauseBase+M, got)
		}
	})

	t.Run("a global lift carrying a domain id needs the global scope in force", func(t *testing.T) {
		z := newPauseZenon(t)
		pauseAt(t, z, pauseBase, 1, false, pauseSubmit, true, nil)
		before := pauseRecord(t, z, 0, true)
		pauseAt(t, z, pauseBase+5, 1, true, pauseSubmit, false, constants.ErrForbiddenParam)
		if after := pauseRecord(t, z, 0, true); *after != *before {
			t.Fatalf("expected the global record unchanged, got %+v want %+v", after, before)
		}
	})

	t.Run("a global lift is rejected after the global pause ended and a domain is in force", func(t *testing.T) {
		z := newPauseZenon(t)
		pauseAt(t, z, pauseBase, 0, true, pauseSubmit, true, nil)
		pauseAt(t, z, pauseBase+5, 0, true, pauseSubmit, false, nil)
		e := pauseBase + 5
		pauseAt(t, z, e+constants.PauseCooldown, 1, false, pauseSubmit, true, nil)
		before := pauseRecord(t, z, 0, true)

		pauseAt(t, z, e+constants.PauseCooldown+3, 1, true, pauseSubmit, false, constants.ErrForbiddenParam)
		if after := pauseRecord(t, z, 0, true); *after != *before {
			t.Fatalf("expected the global record unchanged, got %+v want %+v", after, before)
		}
	})
}

func TestSettlement_Pause_RejectsUnregisteredDomain(t *testing.T) {
	z := newPauseZenon(t)
	pauseAt(t, z, pauseBase, 7, false, pauseSubmit, true, constants.ErrForbiddenParam)
	pauseAt(t, z, pauseBase+2, 7, false, pauseRelay, true, constants.ErrForbiddenParam)
	pauseAt(t, z, pauseBase+4, 7, false, pauseSubmit, false, constants.ErrForbiddenParam)
	if records, err := definition.GetDomainPauseStates(settlementStorage(t, z)); err != nil || len(records) != 0 {
		t.Fatalf("expected no stored pause record, got %v err %v", records, err)
	}
}

// ============================================================================
// PAUSE_SUBMIT and PAUSED reject inputs
// ============================================================================

func TestSettlement_SubmitPauseRejectsEveryInputMethod(t *testing.T) {
	for _, global := range []bool{true, false} {
		name := map[bool]string{true: "global", false: "domain"}[global]
		t.Run(name, func(t *testing.T) {
			z := newChunkedZenon(t)
			configureAsset(t, z, chunkedDomain, assetIdFor(types.ZnnTokenStandard))
			user := g.User1.Address
			payload := chunkedPayload(100)
			target := types.Hash{0x07}

			startChunked(t, z, user, chunkedPayloadHash, 100)
			start := balanceOf(t, z, user, types.ZnnTokenStandard)
			settlementCall(t, z, pauseStep(g.User5.Address, chunkedDomain, global, pauseSubmit, true), nil)

			cases := []struct {
				name  string
				block func() *nom.AccountBlock
			}{
				{"Deposit", func() *nom.AccountBlock {
					return depositStep(user, types.ZnnTokenStandard, 3, chunkedDomain, target, 5000)
				}},
				{"CallL2", func() *nom.AccountBlock {
					return callL2Step(user, types.ZnnTokenStandard, 7, chunkedDomain, target, 5000, nil)
				}},
				{"BuyStorage", func() *nom.AccountBlock {
					return buyStorageStep(user, chunkedDomain, types.Hash{0x77}, 50, types.ZnnTokenStandard, 50)
				}},
				{"ChunkedInputStart", func() *nom.AccountBlock {
					return chunkedStartStep(user, chunkedDomain, target, 5000, types.Hash{0xAA}, 100, 1)
				}},
				{"ChunkedInputChunk", func() *nom.AccountBlock {
					return chunkedChunkStep(user, chunkedDomain, chunkedPayloadHash, 0, payload)
				}},
				{"ChunkedInputFinalize", func() *nom.AccountBlock {
					return chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, 300)
				}},
			}
			for _, c := range cases {
				settlementCall(t, z, c.block(), constants.ErrSettlementSubmitPaused)
				autoreceive(t, z, user)
				z.ExpectBalance(user, types.ZnnTokenStandard, start)
				expectCounter(t, z, 0)
				if record := expectChunkedRecord(t, z, user, chunkedPayloadHash); record.ReceivedCount != 0 {
					t.Fatalf("%s: expected the chunked record untouched, got %+v", c.name, record)
				}
			}
		})
	}
}

func TestSettlement_PausedDomainAdmitsOnlyValuelessCallL2(t *testing.T) {
	z := newChunkedZenon(t)
	configureAsset(t, z, chunkedDomain, assetIdFor(types.ZnnTokenStandard))
	user := g.User1.Address
	payload := chunkedPayload(100)
	target := types.Hash{0x07}
	a := embedded.NewSettlementApi(z)

	startChunked(t, z, user, chunkedPayloadHash, 100)
	pauseDomain(t, z, chunkedDomain)

	info, err := a.GetPauseState()
	common.FailIfErr(t, err)
	if len(info.Domains) != 1 || info.Domains[0].DomainId != chunkedDomain || info.Domains[0].Status != definition.DomainStatusPaused ||
		info.Domains[0].SubmitPaused || info.Domains[0].RelayPaused {
		t.Fatalf("expected the PAUSED domain listed without a pause record, got %+v", info.Domains)
	}

	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, chunkedDomain, target, 5000, nil), nil)
	expectCounter(t, z, 1)
	start := balanceOf(t, z, user, types.ZnnTokenStandard)

	rejected := []struct {
		name  string
		block func() *nom.AccountBlock
	}{
		{"CallL2 with value", func() *nom.AccountBlock {
			return callL2Step(user, types.ZnnTokenStandard, 7, chunkedDomain, target, 5000, nil)
		}},
		{"Deposit", func() *nom.AccountBlock {
			return depositStep(user, types.ZnnTokenStandard, 3, chunkedDomain, target, 5000)
		}},
		{"BuyStorage", func() *nom.AccountBlock {
			return buyStorageStep(user, chunkedDomain, types.Hash{0x77}, 50, types.ZnnTokenStandard, 50)
		}},
		{"ChunkedInputStart", func() *nom.AccountBlock {
			return chunkedStartStep(user, chunkedDomain, target, 5000, types.Hash{0xAA}, 100, 1)
		}},
		{"ChunkedInputChunk", func() *nom.AccountBlock {
			return chunkedChunkStep(user, chunkedDomain, chunkedPayloadHash, 0, payload)
		}},
		{"ChunkedInputFinalize", func() *nom.AccountBlock {
			return chunkedFinalizeStep(user, chunkedDomain, chunkedPayloadHash, types.ZnnTokenStandard, 300)
		}},
	}
	for _, c := range rejected {
		settlementCall(t, z, c.block(), constants.ErrForbiddenParam)
		autoreceive(t, z, user)
		z.ExpectBalance(user, types.ZnnTokenStandard, start)
		expectCounter(t, z, 1)
	}

	// a PAUSE_SUBMIT in force rejects the value-less call as well
	settlementCall(t, z, pauseStep(g.User5.Address, chunkedDomain, false, pauseSubmit, true), nil)
	settlementCall(t, z, callL2Step(user, types.ZnnTokenStandard, 0, chunkedDomain, target, 5000, nil), constants.ErrSettlementSubmitPaused)
	expectCounter(t, z, 1)
}

// ============================================================================
// Runtime-upgrade delay, withdrawal delay and challenge scopes
// ============================================================================

// newDelayZenon returns a chain with short delays and domain 1
// registered with every delay at 10 momenta.
func newDelayZenon(t *testing.T) mock.MockZenon {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	constants.MinAdministratorDelay = 20
	constants.MinRuntimeUpgradeDelay = 10
	constants.ChallengeValidityWindow = 15
	savedMin := constants.WithdrawalDelayMin
	constants.WithdrawalDelayMin = 10
	t.Cleanup(func() { constants.WithdrawalDelayMin = savedMin })
	registerDomains(t, z, 1)
	return z
}

func TestSettlement_RuntimeUpgradeDelay_SendFloor(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinRuntimeUpgradeDelay = constants.WithdrawalDelayMin + 10
	below := constants.MinRuntimeUpgradeDelay - 1

	p := phase1Domain(1)
	p.RuntimeUpgradeDelay = below
	settlementRejectedAtSend(z, registerDomainStep(g.User5.Address, p))
	settlementRejectedAtSend(z, setDomainConfigStep(g.User5.Address, 1, constants.WithdrawalDelayMin, below))

	p.RuntimeUpgradeDelay = constants.MinRuntimeUpgradeDelay
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
}

func TestSettlement_SetDomainConfig_LoweringWaitsForOldDelays(t *testing.T) {
	step := func(wd, ru uint64) *nom.AccountBlock { return setDomainConfigStep(g.User5.Address, 1, wd, ru) }
	// newChain registers domain 1 with the given delays. A rejected
	// call leaves the frontier two momenta higher, so each boundary
	// check needs its own chain.
	newChain := func(t *testing.T, wd, ru uint64) mock.MockZenon {
		z := newSettlementZenon(t)
		constants.MinSoftDelay = 10
		constants.MinRuntimeUpgradeDelay = 10
		savedMin := constants.WithdrawalDelayMin
		constants.WithdrawalDelayMin = 10
		t.Cleanup(func() { constants.WithdrawalDelayMin = savedMin })
		p := phase1Domain(1)
		p.WithdrawalDelay, p.RuntimeUpgradeDelay = wd, ru
		settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
		return z
	}

	t.Run("runtimeUpgradeDelay lowered", func(t *testing.T) {
		z := newChain(t, 10, 40)
		callAt(t, z, 100, step(10, 20), nil)
		callAt(t, z, 110, step(10, 20), constants.ErrTimeChallengeNotDue)
		callAt(t, z, 140, step(10, 20), nil)
		if got := domainConfigOf(t, z, 1); got.RuntimeUpgradeDelay != 20 {
			t.Fatalf("expected runtimeUpgradeDelay 20, got %+v", got)
		}

		// a raise waits for the soft delay only
		callAt(t, z, 150, step(10, 60), nil)
		callAt(t, z, 160, step(10, 60), nil)
		if got := domainConfigOf(t, z, 1); got.RuntimeUpgradeDelay != 60 {
			t.Fatalf("expected runtimeUpgradeDelay 60, got %+v", got)
		}
	})

	t.Run("runtimeUpgradeDelay lowered, not due at the old delay minus one", func(t *testing.T) {
		z := newChain(t, 10, 40)
		callAt(t, z, 100, step(10, 20), nil)
		callAt(t, z, 139, step(10, 20), constants.ErrTimeChallengeNotDue)
	})

	t.Run("withdrawalDelay lowered", func(t *testing.T) {
		z := newChain(t, 30, 30)
		callAt(t, z, 100, step(20, 30), nil)
		callAt(t, z, 110, step(20, 30), constants.ErrTimeChallengeNotDue)
		callAt(t, z, 130, step(20, 30), nil)
		if got := domainConfigOf(t, z, 1); got.WithdrawalDelay != 20 {
			t.Fatalf("expected withdrawalDelay 20, got %+v", got)
		}
	})

	t.Run("withdrawalDelay lowered, not due at the old delay minus one", func(t *testing.T) {
		z := newChain(t, 30, 30)
		callAt(t, z, 100, step(20, 30), nil)
		callAt(t, z, 129, step(20, 30), constants.ErrTimeChallengeNotDue)
	})

	t.Run("one delay lowered and the other raised", func(t *testing.T) {
		z := newChain(t, 30, 30)
		callAt(t, z, 100, step(20, 50), nil)
		callAt(t, z, 110, step(20, 50), constants.ErrTimeChallengeNotDue)
		callAt(t, z, 130, step(20, 50), nil)
		if got := domainConfigOf(t, z, 1); got.WithdrawalDelay != 20 || got.RuntimeUpgradeDelay != 50 {
			t.Fatalf("expected delays 20 and 50, got %+v", got)
		}
	})

	t.Run("one delay lowered and the other raised, not due at the old delay minus one", func(t *testing.T) {
		z := newChain(t, 30, 30)
		callAt(t, z, 100, step(20, 50), nil)
		callAt(t, z, 129, step(20, 50), constants.ErrTimeChallengeNotDue)
	})
}

func TestSettlement_RegisterDomain_AndSetDomainConfig_BlockEachOther(t *testing.T) {
	z := newDelayZenon(t)
	stored := domainRecordOf(t, z, 1)
	cfg1 := encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas-- })
	cfg2 := encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas -= 2 })
	p := phase1Domain(1)

	// 1. a pending runtimeConfig change rejects SetDomainConfig and
	// completes at its delay
	p.RuntimeConfig = cfg1
	callAt(t, z, 100, registerDomainStep(g.User5.Address, p), nil)
	callAt(t, z, 105, setDomainConfigStep(g.User5.Address, 1, 10, 20), constants.ErrForbiddenParam)
	if _, err := definition.GetSettlementChallenge(settlementStorage(t, z), "SetDomainConfig/1"); err != constants.ErrDataNonExistent {
		t.Fatalf("expected no SetDomainConfig challenge, got %v", err)
	}
	callAt(t, z, 110, registerDomainStep(g.User5.Address, p), nil)
	if record := domainRecordOf(t, z, 1); record.StfSpecHash != derivedSpecHash(stored, cfg1) {
		t.Fatalf("expected the runtimeConfig applied, got %+v", record)
	}

	// 2. a pending SetDomainConfig rejects a runtimeConfig change and
	// admits a status-only call
	callAt(t, z, 130, setDomainConfigStep(g.User5.Address, 1, 10, 11), nil)
	p.RuntimeConfig = cfg2
	callAt(t, z, 135, registerDomainStep(g.User5.Address, p), constants.ErrForbiddenParam)
	p.RuntimeConfig, p.Status = cfg1, definition.DomainStatusPaused
	callAt(t, z, 137, registerDomainStep(g.User5.Address, p), nil)
	if record := domainRecordOf(t, z, 1); record.Status != definition.DomainStatusPaused {
		t.Fatalf("expected the status applied, got %+v", record)
	}

	// 3. once the SetDomainConfig lapses the change starts
	lapse := uint64(130) + constants.MinSoftDelay + constants.ChallengeValidityWindow + 1
	p.RuntimeConfig = cfg2
	callAt(t, z, lapse, registerDomainStep(g.User5.Address, p), nil)
	if h := challengeHash(t, z, "RegisterDomain/1"); h.IsZero() {
		t.Fatal("expected a RegisterDomain challenge after the SetDomainConfig lapsed")
	}
}

func TestSettlement_SetAssetConfig_RaisingTheCapWaitsForTheAdministratorDelay(t *testing.T) {
	z := newDelayZenon(t)
	asset := assetIdFor(types.ZnnTokenStandard)
	maxOf := func() int64 {
		config, err := definition.GetAssetConfig(settlementStorage(t, z), 1, asset)
		common.FailIfErr(t, err)
		return config.MaxBatchWithdrawal.Int64()
	}
	step := func(v int64) *nom.AccountBlock { return setAssetConfigStep(g.User5.Address, 1, asset, big.NewInt(v)) }

	// a first config waits for the soft delay
	callAt(t, z, 100, step(1000), nil)
	callAt(t, z, 110, step(1000), nil)
	if maxOf() != 1000 {
		t.Fatalf("expected 1000, got %d", maxOf())
	}

	// a raise waits for the administrator delay
	callAt(t, z, 130, step(2000), nil)
	callAt(t, z, 140, step(2000), constants.ErrTimeChallengeNotDue)
	callAt(t, z, 150, step(2000), nil)
	if maxOf() != 2000 {
		t.Fatalf("expected 2000, got %d", maxOf())
	}
}

func TestSettlement_ChallengeScopesAreIndependent(t *testing.T) {
	cfgA := encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas-- })
	cfgB := encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas -= 2 })
	znn, qsr := assetIdFor(types.ZnnTokenStandard), assetIdFor(types.QsrTokenStandard)
	assetCap := func(z mock.MockZenon, domainId uint32, asset types.Hash) *big.Int {
		config, err := definition.GetAssetConfig(settlementStorage(t, z), domainId, asset)
		if err == constants.ErrDataNonExistent {
			return big.NewInt(0)
		}
		common.FailIfErr(t, err)
		return config.MaxBatchWithdrawal
	}

	cases := []struct {
		name    string
		a, b    func() *nom.AccountBlock
		bScope  string
		applied func(z mock.MockZenon) bool
	}{
		{"RegisterDomain",
			func() *nom.AccountBlock {
				p := phase1Domain(1)
				p.RuntimeConfig = cfgA
				return registerDomainStep(g.User5.Address, p)
			},
			func() *nom.AccountBlock {
				p := phase1Domain(2)
				p.RuntimeConfig = cfgB
				return registerDomainStep(g.User5.Address, p)
			},
			"RegisterDomain/2",
			func(z mock.MockZenon) bool { return bytes.Equal(domainRecordOf(t, z, 1).RuntimeConfig, cfgA) }},
		{"SetDomainConfig",
			func() *nom.AccountBlock { return setDomainConfigStep(g.User5.Address, 1, 10, 11) },
			func() *nom.AccountBlock { return setDomainConfigStep(g.User5.Address, 2, 10, 12) },
			"SetDomainConfig/2",
			func(z mock.MockZenon) bool { return domainConfigOf(t, z, 1).RuntimeUpgradeDelay == 11 }},
		{"SetApprovedDAModes",
			func() *nom.AccountBlock { return setApprovedDAModesStep(g.User5.Address, 1, []byte{0}) },
			func() *nom.AccountBlock { return setApprovedDAModesStep(g.User5.Address, 2, []byte{0}) },
			"SetApprovedDAModes/2",
			// The set is {0} from registration, so completion shows as the
			// challenge record leaving storage.
			func(z mock.MockZenon) bool {
				_, err := definition.GetSettlementChallenge(settlementStorage(t, z), "SetApprovedDAModes/1")
				return err == constants.ErrDataNonExistent
			}},
		{"SetAssetConfig other domain",
			func() *nom.AccountBlock { return setAssetConfigStep(g.User5.Address, 1, znn, big.NewInt(1000)) },
			func() *nom.AccountBlock { return setAssetConfigStep(g.User5.Address, 2, znn, big.NewInt(1000)) },
			"SetAssetConfig/2/" + znn.String(),
			func(z mock.MockZenon) bool { return assetCap(z, 1, znn).Int64() == 1000 }},
		{"SetAssetConfig other asset",
			func() *nom.AccountBlock { return setAssetConfigStep(g.User5.Address, 1, znn, big.NewInt(1000)) },
			func() *nom.AccountBlock { return setAssetConfigStep(g.User5.Address, 1, qsr, big.NewInt(1000)) },
			"SetAssetConfig/1/" + qsr.String(),
			func(z mock.MockZenon) bool { return assetCap(z, 1, znn).Int64() == 1000 }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			z := newDelayZenon(t)
			registerDomains(t, z, 2)

			callAt(t, z, 100, c.a(), nil)
			callAt(t, z, 103, c.b(), nil)
			if c.applied(z) {
				t.Fatal("expected the change pending")
			}
			callAt(t, z, 110, c.a(), nil)
			if !c.applied(z) {
				t.Fatal("expected the first subject's change applied at its own due height")
			}
			if _, err := definition.GetSettlementChallenge(settlementStorage(t, z), c.bScope); err != nil {
				t.Fatalf("expected the other subject's challenge to stay: %v", err)
			}
		})
	}
}

func TestSettlement_RegisterDomain_ReconfigurationRules(t *testing.T) {
	cfg := encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas-- })
	cfg2 := encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas -= 2 })

	t.Run("fixed fields and delays are rejected", func(t *testing.T) {
		z := newDelayZenon(t)
		base := phase1Domain(1)
		base.RuntimeUpgradeDelay = 20
		settlementCall(t, z, setDomainConfigStep(g.User5.Address, 1, 10, 20), nil)
		advanceMomentums(t, z, constants.MinSoftDelay)
		settlementCall(t, z, setDomainConfigStep(g.User5.Address, 1, 10, 20), nil)
		cases := []struct {
			name   string
			mutate func(*domainParams)
		}{
			{"runtimeKind", func(p *domainParams) { p.RuntimeKind = definition.RuntimeKindEVM }},
			{"genesisStateRoot", func(p *domainParams) { p.GenesisStateRoot = hashFromByteForTest(0x44) }},
			{"proposerPolicy", func(p *domainParams) { p.ProposerPolicy = definition.ProposerPolicyRoundRobin }},
			{"withdrawalDelay", func(p *domainParams) { p.WithdrawalDelay++ }},
			{"runtimeUpgradeDelay", func(p *domainParams) { p.RuntimeUpgradeDelay++ }},
		}
		for _, c := range cases {
			p := base
			c.mutate(&p)
			settlementCall(t, z, registerDomainStep(g.User5.Address, p), constants.ErrForbiddenParam)
		}
	})

	t.Run("an exact repeat is rejected", func(t *testing.T) {
		z := newDelayZenon(t)
		settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(1)), constants.ErrForbiddenParam)
	})

	t.Run("a status-only call applies at once and writes no challenge", func(t *testing.T) {
		z := newDelayZenon(t)
		p := phase1Domain(1)
		p.Status = definition.DomainStatusPaused
		settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
		if domainRecordOf(t, z, 1).Status != definition.DomainStatusPaused {
			t.Fatal("expected PAUSED")
		}
		if h := challengeHash(t, z, "RegisterDomain/1"); !h.IsZero() {
			t.Fatalf("expected no challenge, got %v", h)
		}
	})

	t.Run("a runtimeConfig change applies at completion and ignores the status", func(t *testing.T) {
		z := newDelayZenon(t)
		p := phase1Domain(1)
		p.RuntimeConfig = cfg
		callAt(t, z, 100, registerDomainStep(g.User5.Address, p), nil)
		if bytes.Equal(domainRecordOf(t, z, 1).RuntimeConfig, cfg) {
			t.Fatal("expected the runtimeConfig pending")
		}
		p.Status = definition.DomainStatusPaused
		callAt(t, z, 110, registerDomainStep(g.User5.Address, p), nil)
		record := domainRecordOf(t, z, 1)
		if !bytes.Equal(record.RuntimeConfig, cfg) || record.Status != definition.DomainStatusPaused {
			t.Fatalf("expected the runtimeConfig and the confirming status applied, got %+v", record)
		}
		if h := challengeHash(t, z, "RegisterDomain/1"); !h.IsZero() {
			t.Fatalf("expected the completed challenge removed, got %v", h)
		}
	})

	t.Run("a different runtimeConfig restarts the challenge", func(t *testing.T) {
		z := newDelayZenon(t)
		p := phase1Domain(1)
		p.RuntimeConfig = cfg
		callAt(t, z, 100, registerDomainStep(g.User5.Address, p), nil)
		first := challengeHash(t, z, "RegisterDomain/1")
		p.RuntimeConfig = cfg2
		callAt(t, z, 105, registerDomainStep(g.User5.Address, p), nil)
		c, err := definition.GetSettlementChallenge(settlementStorage(t, z), "RegisterDomain/1")
		common.FailIfErr(t, err)
		if c.ParamsHash == first || c.StartHeight != 105 {
			t.Fatalf("expected a restart at 105 with new params, got %+v", c)
		}
		callAt(t, z, 110, registerDomainStep(g.User5.Address, p), constants.ErrTimeChallengeNotDue)
	})
}

func TestSettlement_RegisterDomain_StatusFlipWhileDomainConfigPendingStampsActivation(t *testing.T) {
	z := newDelayZenon(t)
	p := phase1Domain(1)
	scope := "SetDomainConfig/1"

	callAt(t, z, 100, setDomainConfigStep(g.User5.Address, 1, 10, 11), nil)
	pending := challengeHash(t, z, scope)
	if pending.IsZero() {
		t.Fatal("expected a pending SetDomainConfig challenge")
	}
	before := domainRecordOf(t, z, 1)

	// PAUSED applies at once and leaves the activation height alone.
	p.Status = definition.DomainStatusPaused
	callAt(t, z, 102, registerDomainStep(g.User5.Address, p), nil)
	record := domainRecordOf(t, z, 1)
	if record.Status != definition.DomainStatusPaused || record.ActivationHeight != before.ActivationHeight {
		t.Fatalf("expected PAUSED with activation %d, got %+v", before.ActivationHeight, record)
	}

	// The flip back to ACTIVE stamps the receive height and keeps the
	// pending challenge and its delays.
	p.Status = definition.DomainStatusActive
	callAt(t, z, 105, registerDomainStep(g.User5.Address, p), nil)
	record = domainRecordOf(t, z, 1)
	if record.Status != definition.DomainStatusActive || record.ActivationHeight != 105 {
		t.Fatalf("expected ACTIVE with activation 105, got %+v", record)
	}
	if got := challengeHash(t, z, scope); got != pending {
		t.Fatalf("expected challenge %v kept, got %v", pending, got)
	}
	if config := domainConfigOf(t, z, 1); config.WithdrawalDelay != 10 || config.RuntimeUpgradeDelay != 10 {
		t.Fatalf("expected the delays unchanged, got %+v", config)
	}

	// The SetDomainConfig still completes at its own due height.
	callAt(t, z, 110, setDomainConfigStep(g.User5.Address, 1, 10, 11), nil)
	if config := domainConfigOf(t, z, 1); config.RuntimeUpgradeDelay != 11 {
		t.Fatalf("expected runtimeUpgradeDelay 11, got %+v", config)
	}
}

func TestSettlement_RelayPause_LapsesForRelayAndRelease(t *testing.T) {
	calls := map[string]func(w *withdrawalSetup) *nom.AccountBlock{
		"relay": func(w *withdrawalSetup) *nom.AccountBlock {
			return relayMessageStep(g.User1.Address, 1, 0, w.leaves[2], w.proofs[2])
		},
		"release": func(w *withdrawalSetup) *nom.AccountBlock {
			return releaseWithdrawalsStep(g.User1.Address, 1)
		},
	}
	for name, call := range calls {
		// setUp relays two messages, pauses the domain and returns the
		// height at which the pause ends.
		setUp := func(t *testing.T) (*withdrawalSetup, uint64) {
			w := newWithdrawalZenon(t)
			w.finalize(t)
			w.relay(t, 0, nil)
			w.relay(t, 1, nil)
			constants.MaxPauseDuration = 12
			p := frontierHeight(t, w.z) + 2
			pauseAt(t, w.z, p, 1, false, definition.PauseScopeRelay, true, nil)
			return w, p + constants.MaxPauseDuration
		}
		t.Run(name+" rejected one momentum before the end", func(t *testing.T) {
			w, end := setUp(t)
			callAt(t, w.z, end-1, call(w), constants.ErrSettlementRelayPaused)
		})
		t.Run(name+" accepted at the end without a lift", func(t *testing.T) {
			w, end := setUp(t)
			callAt(t, w.z, end, call(w), nil)
		})
	}
}

func TestSettlement_SetPeripheryConfig_AcceptsTheFallbackDelayCeiling(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	one := big.NewInt(1)
	settlementCall(t, z, setPeripheryConfigStep(g.User5.Address, one, one, constants.FallbackDelayMax), nil)
	if h := challengeHash(t, z, definition.SettlementSetPeripheryConfigMethodName); h.IsZero() {
		t.Fatal("expected a pending challenge for T at the ceiling")
	}
}

func TestSettlement_RegisterDomain_ApprovesBestEffortFromRegistration(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	constants.MinAdministratorDelay = 10
	savedMin := constants.WithdrawalDelayMin
	constants.WithdrawalDelayMin = 10
	constants.MinRuntimeUpgradeDelay = 10
	t.Cleanup(func() { constants.WithdrawalDelayMin = savedMin })

	registerDomains(t, z, 1)
	set, err := definition.GetApprovedDAModeSet(settlementStorage(t, z), 1)
	common.FailIfErr(t, err)
	if !bytes.Equal(set.Modes, []byte{definition.DAModeBestEffort}) {
		t.Fatalf("expected [0] right after registration, got %v", set.Modes)
	}

	configureAsset(t, z, 1, assetIdFor(types.ZnnTokenStandard))
	registerExecutorFully(t, z, g.Pillar1.Address, g.User1.Address)
	settlementCall(t, z, depositStep(g.User2.Address, types.ZnnTokenStandard, 100, 1, types.Hash{0x07}, 5000), nil)
	commitment := batchCommitment(1, 0, 0, 0, types.ZeroHash, hashFromByteForTest(0x51), g.User1.Address, withdrawalFlowSummary(100, 0))
	settlementCall(t, z, submitBatchStep(g.User1.Address, commitment), nil)
	if _, err := definition.GetBatchEntry(settlementStorage(t, z), 1, 0); err != nil {
		t.Fatalf("expected the batch to be accepted without SetApprovedDAModes: %v", err)
	}
}

// reconfigureRuntime sends the RegisterDomain call that starts a
// runtimeConfig change of domainId, waits out its delay and sends the
// call that completes it. The domain keeps the delays it registered
// with, which phase1Domain reads from the current constants.
func reconfigureRuntime(t *testing.T, z mock.MockZenon, domainId uint32, mutate func(*definition.RuntimeConfig)) {
	t.Helper()
	p := phase1Domain(domainId)
	p.RuntimeConfig = encodedRuntimeConfig(mutate)
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	advanceMomentums(t, z, p.RuntimeUpgradeDelay)
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
}

func TestSettlement_RelayMessage_OutboxIndexBoundIsThePeak(t *testing.T) {
	w := newOutboxZenon(t, [][]byte{
		outboxMessage(hashFromByteForTest(0x77), 1, 20, g.User4.Address, 10),
		outboxMessage(hashFromByteForTest(0x77), 1, 41, g.User4.Address, 10),
		outboxMessage(types.ZeroHash, 0, 0, g.User2.Address, 100),
	})
	z := w.z
	peak := func() uint16 {
		t.Helper()
		got, err := definition.GetPeakMaxOutboxPerExecution(settlementStorage(t, z), 1)
		common.FailIfErr(t, err)
		return got
	}
	if got := peak(); got != 32 {
		t.Fatalf("expected a peak of 32 from registration, got %d", got)
	}

	// A challenge that lowers the field and never completes changes nothing.
	p := phase1Domain(1)
	p.RuntimeConfig = encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxOutboxPerExecution = 8 })
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	if got := peak(); got != 32 {
		t.Fatalf("expected a pending lowering to leave the peak at 32, got %d", got)
	}

	// The lowering completes: the peak stays, so the batch accepted under
	// 32 keeps its outbox-20 leaf relayable.
	advanceMomentums(t, z, p.RuntimeUpgradeDelay)
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	if got := domainRecordOf(t, z, 1).RuntimeConfig; !bytes.Equal(got, p.RuntimeConfig) {
		t.Fatal("expected the lowering to complete")
	}
	if got := peak(); got != 32 {
		t.Fatalf("expected the peak to stay at 32 after the lowering, got %d", got)
	}
	w.finalize(t)
	w.relay(t, 0, nil)

	// Raising the field raises the peak; a leaf above it stays rejected.
	reconfigureRuntime(t, z, 1, func(c *definition.RuntimeConfig) { c.MaxOutboxPerExecution = 40 })
	if got := peak(); got != 40 {
		t.Fatalf("expected the peak to reach 40, got %d", got)
	}
	w.relay(t, 1, constants.ErrForbiddenParam)
}

func TestSettlement_RegisterDomain_MaxStateValueSizeNeverLowered(t *testing.T) {
	constants.MinRuntimeUpgradeDelay = 10
	savedMin := constants.WithdrawalDelayMin
	constants.WithdrawalDelayMin = 10
	t.Cleanup(func() { constants.WithdrawalDelayMin = savedMin })
	scope := "RegisterDomain/1"
	stored := testnetRuntimeConfig().MaxStateValueSize

	start := func(t *testing.T, mutate func(*definition.RuntimeConfig), status uint8, want error) mock.MockZenon {
		z := newSettlementZenon(t)
		registerDomains(t, z, 1)
		p := phase1Domain(1)
		p.RuntimeConfig, p.Status = encodedRuntimeConfig(mutate), status
		settlementCall(t, z, registerDomainStep(g.User5.Address, p), want)
		return z
	}

	for _, status := range []uint8{definition.DomainStatusActive, definition.DomainStatusPaused} {
		t.Run(fmt.Sprintf("lowered by 1 with status %d", status), func(t *testing.T) {
			z := start(t, func(c *definition.RuntimeConfig) { c.MaxStateValueSize = stored - 1 }, status, constants.ErrForbiddenParam)
			if h := challengeHash(t, z, scope); !h.IsZero() {
				t.Fatalf("expected no challenge for a lowering, got %v", h)
			}
			if got := domainRecordOf(t, z, 1).Status; got != definition.DomainStatusActive {
				t.Fatalf("expected the rejected call to leave the status ACTIVE, got %d", got)
			}
		})
	}
	t.Run("raised", func(t *testing.T) {
		z := start(t, func(c *definition.RuntimeConfig) { c.MaxStateValueSize = stored + 1 }, definition.DomainStatusActive, nil)
		if h := challengeHash(t, z, scope); h.IsZero() {
			t.Fatal("expected a pending challenge for a raise")
		}
	})
	t.Run("other field lowered", func(t *testing.T) {
		z := start(t, func(c *definition.RuntimeConfig) { c.MaxOutboxPerExecution-- }, definition.DomainStatusActive, nil)
		if h := challengeHash(t, z, scope); h.IsZero() {
			t.Fatal("expected a pending challenge for another field")
		}
	})
}

func TestSettlement_RegisterDomain_OutboxCeilingOnReconfiguration(t *testing.T) {
	constants.MinRuntimeUpgradeDelay = 10
	savedMin := constants.WithdrawalDelayMin
	constants.WithdrawalDelayMin = 10
	t.Cleanup(func() { constants.WithdrawalDelayMin = savedMin })
	scope := "RegisterDomain/1"

	z := newSettlementZenon(t)
	registerDomains(t, z, 1)
	stored := append([]byte{}, domainRecordOf(t, z, 1).RuntimeConfig...)

	p := phase1Domain(1)
	p.RuntimeConfig = encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxOutboxPerExecution = 256 })
	settlementRejectedAtSend(z, registerDomainStep(g.User5.Address, p))
	if got := domainRecordOf(t, z, 1).RuntimeConfig; !bytes.Equal(got, stored) {
		t.Fatal("expected the refused call to leave the stored runtimeConfig unchanged")
	}
	if h := challengeHash(t, z, scope); !h.IsZero() {
		t.Fatalf("expected no challenge for a refused call, got %v", h)
	}

	p.RuntimeConfig = encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxOutboxPerExecution = 255 })
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	if h := challengeHash(t, z, scope); h.IsZero() {
		t.Fatal("expected a pending challenge for a ceiling-sized value")
	}
}

// sendMomentumHeight returns the height of the momentum that confirmed
// the send.
func sendMomentumHeight(t *testing.T, z mock.MockZenon, hash types.Hash) uint64 {
	t.Helper()
	send, err := api.NewLedgerApi(z).GetAccountBlockByHash(hash)
	common.FailIfErr(t, err)
	if send.ConfirmationDetail == nil {
		t.Fatalf("send %s is unconfirmed", hash)
	}
	return send.ConfirmationDetail.MomentumHeight
}

// Inputs of one domain confirmed by one momentum take consecutive
// ordinals, whichever domains the other inputs of that momentum belong
// to.
func TestSettlement_InputRecord_MomentumOrdinals(t *testing.T) {
	z := newSettlementZenon(t)
	registerDomains(t, z, 1, 2)

	senders := []types.Address{g.User1.Address, g.User2.Address, g.User3.Address, g.User4.Address}
	sort.Slice(senders, func(i, j int) bool { return bytes.Compare(senders[i].Bytes(), senders[j].Bytes()) < 0 })
	s0, s1, s2 := senders[0], senders[1], senders[2]
	target := types.Hash{0x07}
	send := func(from types.Address, domainId uint32) *common.Expecter {
		return z.CallContract(callL2Step(from, types.ZnnTokenStandard, 0, domainId, target, 0, nil))
	}

	first := []*common.Expecter{send(s0, 1), send(s1, 2), send(s2, 1)}
	z.InsertNewMomentum()
	z.InsertNewMomentum()
	for _, call := range first {
		call.Error(t, nil)
	}
	second := []*common.Expecter{send(s0, 2), send(s1, 1)}
	z.InsertNewMomentum()
	z.InsertNewMomentum()
	for _, call := range second {
		call.Error(t, nil)
	}

	d1 := []*definition.DomainInputOrdinal{ordinalOf(t, z, 1, 0), ordinalOf(t, z, 1, 1), ordinalOf(t, z, 1, 2)}
	d2 := []*definition.DomainInputOrdinal{ordinalOf(t, z, 2, 0), ordinalOf(t, z, 2, 1)}
	h := func(o *definition.DomainInputOrdinal) uint64 {
		return sendMomentumHeight(t, z, o.SourceAccountBlockHash)
	}
	if h(d1[0]) != h(d2[0]) || h(d1[0]) != h(d1[1]) {
		t.Fatalf("expected the three first sends in one momentum, got %d %d %d", h(d1[0]), h(d2[0]), h(d1[1]))
	}
	if h(d2[1]) != h(d1[2]) || h(d2[1]) <= h(d1[0]) {
		t.Fatalf("expected the two later sends in one higher momentum, got %d %d", h(d2[1]), h(d1[2]))
	}
	if !(d1[0].GlobalInputIndex < d2[0].GlobalInputIndex && d2[0].GlobalInputIndex < d1[1].GlobalInputIndex) {
		t.Fatalf("expected domain 2's first input between domain 1's first two, got %d %d %d", d1[0].GlobalInputIndex, d2[0].GlobalInputIndex, d1[1].GlobalInputIndex)
	}
	if !(d1[1].GlobalInputIndex < d2[1].GlobalInputIndex && d2[1].GlobalInputIndex < d1[2].GlobalInputIndex) {
		t.Fatalf("expected domain 2's second input between domain 1's last two, got %d %d %d", d1[1].GlobalInputIndex, d2[1].GlobalInputIndex, d1[2].GlobalInputIndex)
	}

	tail := callL2Tail(target, 0, types.ZeroHash, 0, nil)
	config := types.NewHash(domainRecordOf(t, z, 1).RuntimeConfig)
	chain := types.ZeroHash
	for i, want := range []uint32{0, 1, 0} {
		chain = expectInputRecordWith(t, z, 1, uint64(i), chain, definition.InputKindCallL2, tail, 0, want, config)
	}
	config = types.NewHash(domainRecordOf(t, z, 2).RuntimeConfig)
	chain = types.ZeroHash
	for i, want := range []uint32{0, 0} {
		chain = expectInputRecordWith(t, z, 2, uint64(i), chain, definition.InputKindCallL2, tail, 0, want, config)
	}
}

// An input carries the hash of the runtime config the domain stored
// when the input was admitted.
func TestSettlement_InputRecord_CarriesRuntimeConfigAtAdmission(t *testing.T) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	constants.MinAdministratorDelay = 10
	savedMin := constants.WithdrawalDelayMin
	constants.WithdrawalDelayMin = 10
	constants.MinRuntimeUpgradeDelay = 10
	t.Cleanup(func() { constants.WithdrawalDelayMin = savedMin })
	registerDomains(t, z, 1)
	tail := callL2Tail(types.Hash{0x07}, 0, types.ZeroHash, 0, nil)

	oldConfig := types.NewHash(encodedRuntimeConfig(nil))
	settlementCall(t, z, callL2Step(g.User1.Address, types.ZnnTokenStandard, 0, 1, types.Hash{0x07}, 0, nil), nil)
	first := expectInputRecordWith(t, z, 1, 0, types.ZeroHash, definition.InputKindCallL2, tail, 0, 0, oldConfig)

	reconfigureRuntime(t, z, 1, func(c *definition.RuntimeConfig) { c.MaxInputGas-- })
	newConfig := types.NewHash(encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas-- }))
	if newConfig == oldConfig {
		t.Fatal("the mutated runtime config hashes like the original")
	}
	settlementCall(t, z, callL2Step(g.User1.Address, types.ZnnTokenStandard, 0, 1, types.Hash{0x07}, 0, nil), nil)
	expectInputRecordWith(t, z, 1, 1, first, definition.InputKindCallL2, tail, 0, 0, newConfig)
}

// The stored time-challenge hash of every challenged method is pinned
// to a literal, so a change to a params preimage or to the order of
// its arguments changes a hash a live chain already stores.
func TestSettlement_ChallengeParamsHashes_Pinned(t *testing.T) {
	// The pinned hashes embed the delay floors, so the test sets them
	// to the production values instead of inheriting another test's.
	saveSettlementConstants(t)
	savedMin := constants.WithdrawalDelayMin
	t.Cleanup(func() { constants.WithdrawalDelayMin = savedMin })
	constants.WithdrawalDelayMin = 8640
	constants.MinRuntimeUpgradeDelay = 17280

	d := constants.WithdrawalDelayMin
	r := phase1Domain(1).RuntimeUpgradeDelay
	zznAsset := assetIdFor(types.ZnnTokenStandard)

	tests := []struct {
		name  string
		scope string
		step  func(t *testing.T, z mock.MockZenon) (*nom.AccountBlock, types.Hash)
		want  string
	}{
		{
			name:  "RegisterDomain",
			scope: "RegisterDomain/1",
			step: func(t *testing.T, z mock.MockZenon) (*nom.AccountBlock, types.Hash) {
				if p := phase1Domain(1); p.WithdrawalDelay == p.RuntimeUpgradeDelay {
					t.Fatalf("expected distinct delays, got %d", p.WithdrawalDelay)
				}
				step, specHash := specChangeStep(t, z)
				p := phase1Domain(1)
				return step(), definition.RegisterDomainParamsHash(1, specHash, p.WithdrawalDelay, p.RuntimeUpgradeDelay)
			},
			want: "920ead7fa27881856c300f916c194fda74f149c5b33bc0919b251edbd1b0df1c",
		},
		{
			name:  "SetDomainConfig",
			scope: "SetDomainConfig/1",
			step: func(t *testing.T, z mock.MockZenon) (*nom.AccountBlock, types.Hash) {
				return setDomainConfigStep(g.User5.Address, 1, d+5, r+6), definition.SetDomainConfigParamsHash(1, d+5, r+6)
			},
			want: "654e215f20c71ae3dd5974353a1e6d9eeacf8b3a279aad55d78eaf5e5b664e58",
		},
		{
			name:  "SetAssetConfig",
			scope: "SetAssetConfig/1/" + zznAsset.String(),
			step: func(t *testing.T, z mock.MockZenon) (*nom.AccountBlock, types.Hash) {
				return setAssetConfigStep(g.User5.Address, 1, zznAsset, big.NewInt(1000)), definition.SetAssetConfigParamsHash(1, zznAsset, big.NewInt(1000))
			},
			want: "19713917df608573d37988c12bcac7e6c3343b4d03fd6f72235a4d6eee6b65cd",
		},
		{
			name:  "SetApprovedDAModes",
			scope: "SetApprovedDAModes/1",
			step: func(t *testing.T, z mock.MockZenon) (*nom.AccountBlock, types.Hash) {
				return setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), definition.SetApprovedDAModesParamsHash(1, []byte{0})
			},
			want: "149433e7ebfb188ecb94331a66d54742e89ce081fa4a9c466eb89187ab6bcacf",
		},
		{
			name:  "SetPeripheryConfig",
			scope: "SetPeripheryConfig",
			step: func(t *testing.T, z mock.MockZenon) (*nom.AccountBlock, types.Hash) {
				return setPeripheryConfigStep(g.User5.Address, big.NewInt(5), big.NewInt(1), constants.FallbackDelayMin),
					definition.SetPeripheryConfigParamsHash(big.NewInt(5), big.NewInt(1), constants.FallbackDelayMin)
			},
			want: "fe40c33d2856091ebcd8f446f8da44eaac3af42959b560fc355b97fbb68557bc",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			z := newSettlementZenon(t)
			registerDomains(t, z, 1)
			block, params := tc.step(t, z)
			settlementCall(t, z, block, nil)
			if got := challengeHash(t, z, tc.scope).String(); got != tc.want {
				t.Fatalf("expected challenge hash %s, got %s", tc.want, got)
			}
			if params.String() != tc.want {
				t.Fatalf("expected params hash function to return %s, got %s", tc.want, params)
			}
		})
	}
}
