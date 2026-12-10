package tests

import (
	"fmt"
	"math/big"
	"testing"

	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/rpc/api/embedded"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
	"github.com/zenon-network/go-zenon/zenon/mock"
)

// probe is a call of the challenge's step at height, with its result.
type probe struct {
	height uint64
	want   error
}

// pauseChallengeCase starts a challenge at 100 on a chain with short
// delays (every delay 10, validity window 15, pause duration 30), runs
// setup in height order, and checks the shifted due height, the expiry
// and each probe on a fresh chain.
type pauseChallengeCase struct {
	name string
	// step is the challenge call, issued at 100.
	step func() *nom.AccountBlock
	// scope is the challenge's stored scope.
	scope string
	// before runs pause calls that precede the challenge.
	before func(t *testing.T, z mock.MockZenon)
	// after runs pause calls that follow the challenge start.
	after  func(t *testing.T, z mock.MockZenon)
	due    uint64
	probes []probe
}

func (c pauseChallengeCase) build(t *testing.T) mock.MockZenon {
	z := newDelayZenon(t)
	constants.MaxPauseDuration = 30
	constants.PauseCooldown = 10
	registerDomains(t, z, 2)
	if c.before != nil {
		c.before(t, z)
	}
	callAt(t, z, 100, c.step(), nil)
	if c.after != nil {
		c.after(t, z)
	}
	return z
}

func (c pauseChallengeCase) run(t *testing.T) {
	t.Run(c.name+"/views", func(t *testing.T) {
		z := c.build(t)
		view := timeChallengeByPrefix(t, embedded.NewSettlementApi(z), c.scope)
		if view == nil {
			t.Fatal("expected a stored challenge")
		}
		W := constants.ChallengeValidityWindow
		if view.DueHeight != c.due || view.ExpiresAtHeight != c.due+W+1 {
			t.Fatalf("expected due %d and expiry %d, got %+v", c.due, c.due+W+1, view)
		}
	})
	for _, p := range c.probes {
		t.Run(fmt.Sprintf("%s/at %d", c.name, p.height), func(t *testing.T) {
			z := c.build(t)
			callAt(t, z, p.height, c.step(), p.want)
		})
	}
}

func domainPause(scope uint8, h uint64, active bool) func(t *testing.T, z mock.MockZenon) {
	return func(t *testing.T, z mock.MockZenon) { pauseAt(t, z, h, 1, false, scope, active, nil) }
}

func globalPause(scope uint8, h uint64, active bool) func(t *testing.T, z mock.MockZenon) {
	return func(t *testing.T, z mock.MockZenon) { pauseAt(t, z, h, 0, true, scope, active, nil) }
}

func inOrder(steps ...func(t *testing.T, z mock.MockZenon)) func(t *testing.T, z mock.MockZenon) {
	return func(t *testing.T, z mock.MockZenon) {
		for _, s := range steps {
			s(t, z)
		}
	}
}

// The delay D is 10, the validity window 15 and the pause duration 30,
// so an unshifted challenge started at 100 is due at 110.
func TestSettlement_DomainChallenge_ShiftedByCoveringPauses(t *testing.T) {
	domainStep := func() *nom.AccountBlock { return setDomainConfigStep(g.User5.Address, 1, 10, 11) }
	const scope = "SetDomainConfig/1"
	notDue, ok := constants.ErrTimeChallengeNotDue, error(nil)

	cases := []pauseChallengeCase{
		{name: "pause started with the challenge", step: domainStep, scope: scope,
			after: domainPause(pauseSubmit, 102, true),
			due:   142,
			probes: []probe{
				{110, notDue}, {141, notDue}, {142, ok}, {157, ok}}},
		{name: "pause lifted early", step: domainStep, scope: scope,
			after: inOrder(domainPause(pauseSubmit, 102, true), domainPause(pauseSubmit, 106, false)),
			due:   116,
			probes: []probe{
				{110, notDue}, {115, notDue}, {116, ok}}},
		{name: "pause lapsed before the challenge started", step: domainStep, scope: scope,
			before: domainPause(pauseSubmit, 85, true),
			due:    125,
			probes: []probe{
				{110, notDue}, {124, notDue}, {125, ok}}},
		{name: "escalation from domain to global", step: domainStep, scope: scope,
			after: inOrder(domainPause(pauseSubmit, 102, true), globalPause(pauseSubmit, 107, true)),
			due:   147,
			probes: []probe{
				{142, notDue}, {146, notDue}, {147, ok}}},
		{name: "escalation from global to domain", step: domainStep, scope: scope,
			before: globalPause(pauseSubmit, 90, true),
			after:  domainPause(pauseRelay, 105, true),
			due:    145,
			probes: []probe{
				{142, notDue}, {144, notDue}, {145, ok}}},
		{name: "relay pause alone", step: domainStep, scope: scope,
			after: domainPause(pauseRelay, 102, true),
			due:   142,
			probes: []probe{
				{110, notDue}, {141, notDue}, {142, ok}}},
		{name: "global pause", step: domainStep, scope: scope,
			after: globalPause(pauseRelay, 102, true),
			due:   142,
			probes: []probe{
				{110, notDue}, {141, notDue}, {142, ok}}},
		{name: "pause on another domain", step: domainStep, scope: scope,
			after: func(t *testing.T, z mock.MockZenon) { pauseAt(t, z, 102, 2, false, pauseSubmit, true, nil) },
			due:   110,
			probes: []probe{
				{109, notDue}, {110, ok}}},
		{name: "pause ended before the challenge started", step: domainStep, scope: scope,
			before: inOrder(domainPause(pauseSubmit, 70, true), domainPause(pauseSubmit, 75, false)),
			due:    110,
			probes: []probe{
				{109, notDue}, {110, ok}}},
		{name: "runtime upgrade", scope: "RegisterDomain/1",
			step: func() *nom.AccountBlock {
				p := phase1Domain(1)
				p.RuntimeConfig = encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas-- })
				return registerDomainStep(g.User5.Address, p)
			},
			after: domainPause(pauseSubmit, 102, true),
			due:   142,
			probes: []probe{
				{110, notDue}, {141, notDue}, {142, ok}}},
		{name: "asset config", scope: "SetAssetConfig/1/" + assetIdFor(types.ZnnTokenStandard).String(),
			step: func() *nom.AccountBlock {
				return setAssetConfigStep(g.User5.Address, 1, assetIdFor(types.ZnnTokenStandard), big.NewInt(1000))
			},
			after: domainPause(pauseSubmit, 102, true),
			due:   142,
			probes: []probe{
				{110, notDue}, {141, notDue}, {142, ok}}},
	}
	for _, c := range cases {
		c.run(t)
	}
}

func TestSettlement_NetworkChallenge_ShiftedOnlyByGlobalPauses(t *testing.T) {
	step := func() *nom.AccountBlock {
		return setPeripheryConfigStep(g.User5.Address, big.NewInt(5), big.NewInt(1), constants.FallbackDelayMin)
	}
	scope := definition.SettlementSetPeripheryConfigMethodName
	notDue, ok := constants.ErrTimeChallengeNotDue, error(nil)

	cases := []pauseChallengeCase{
		{name: "global pause", step: step, scope: scope,
			after: globalPause(pauseSubmit, 102, true),
			due:   142,
			probes: []probe{
				{110, notDue}, {141, notDue}, {142, ok}}},
		{name: "domain pause", step: step, scope: scope,
			after: domainPause(pauseSubmit, 102, true),
			due:   110,
			probes: []probe{
				{109, notDue}, {110, ok}}},
	}
	for _, c := range cases {
		c.run(t)
	}
}

// newPauseDelayZenon is newDelayZenon with domains 1 and 2 registered,
// a pause duration of 30 and a pause cooldown of 10.
func newPauseDelayZenon(t *testing.T) mock.MockZenon {
	z := newDelayZenon(t)
	constants.MaxPauseDuration = 30
	constants.PauseCooldown = 10
	registerDomains(t, z, 2)
	return z
}

// specChangeStep returns a builder of RegisterDomain runtime-config
// changes for domain 1 (a block is single-use), and the spec hash the
// change produces.
func specChangeStep(t *testing.T, z mock.MockZenon) (func() *nom.AccountBlock, types.Hash) {
	t.Helper()
	cfg := encodedRuntimeConfig(func(c *definition.RuntimeConfig) { c.MaxInputGas-- })
	p := phase1Domain(1)
	p.RuntimeConfig = cfg
	step := func() *nom.AccountBlock { return registerDomainStep(g.User5.Address, p) }
	return step, derivedSpecHash(domainRecordOf(t, z, 1), cfg)
}

// A challenge that lapsed stays lapsed when a covering pause is set, so
// the lapsed config challenge does not block the spec change that
// follows it.
func TestSettlement_CoveringPause_DeletesLapsedChallenge_SpecChangeCompletes(t *testing.T) {
	z := newPauseDelayZenon(t)
	spec, specHash := specChangeStep(t, z)

	// the config challenge lapses at 100 + 10 + 15 + 1 = 126
	callAt(t, z, 100, setDomainConfigStep(g.User5.Address, 1, 10, 11), nil)
	callAt(t, z, 130, spec(), nil)
	if timeChallengeByPrefix(t, embedded.NewSettlementApi(z), "SetDomainConfig/1") == nil {
		t.Fatal("expected the lapsed challenge to be listed before the pause")
	}
	pauseAt(t, z, 132, 1, false, pauseSubmit, true, nil)
	if c := timeChallengeByPrefix(t, embedded.NewSettlementApi(z), "SetDomainConfig/1"); c != nil {
		t.Fatalf("expected the lapsed challenge deleted, got %+v", c)
	}
	pauseAt(t, z, 135, 1, false, pauseSubmit, false, nil)
	if c := timeChallengeByPrefix(t, embedded.NewSettlementApi(z), "RegisterDomain/1"); c == nil || c.DueHeight != 145 {
		t.Fatalf("expected the spec challenge shifted to 145, got %+v", c)
	}

	callAt(t, z, 145, spec(), nil)
	if record := domainRecordOf(t, z, 1); record.StfSpecHash != specHash {
		t.Fatalf("expected the spec change applied, got %+v", record)
	}
}

// A same-params call after a covering pause starts a new challenge
// instead of applying the lapsed one.
func TestSettlement_CoveringPause_DeletesLapsedChallenge_SameCallRestarts(t *testing.T) {
	z := newPauseDelayZenon(t)
	step := func() *nom.AccountBlock { return setDomainConfigStep(g.User5.Address, 1, 10, 11) }

	callAt(t, z, 100, step(), nil)
	pauseAt(t, z, 200, 1, false, pauseSubmit, true, nil)
	pauseAt(t, z, 202, 1, false, pauseSubmit, false, nil)
	callAt(t, z, 212, step(), nil)

	if got := domainConfigOf(t, z, 1).RuntimeUpgradeDelay; got != 10 {
		t.Fatalf("expected runtimeUpgradeDelay 10, got %d", got)
	}
	view := timeChallengeByPrefix(t, embedded.NewSettlementApi(z), "SetDomainConfig/1")
	if view == nil || view.ChallengeStartHeight != 212 || view.DueHeight != 222 {
		t.Fatalf("expected a new challenge started at 212, got %+v", view)
	}
}

// A pause on another domain leaves a lapsed record listed, a global
// pause deletes it, and a lift deletes nothing.
func TestSettlement_CoveringPause_LapsedChallengeScope(t *testing.T) {
	setup := func(t *testing.T) mock.MockZenon {
		z := newPauseDelayZenon(t)
		callAt(t, z, 100, setDomainConfigStep(g.User5.Address, 1, 10, 11), nil)
		return z
	}
	listed := func(t *testing.T, z mock.MockZenon) bool {
		return timeChallengeByPrefix(t, embedded.NewSettlementApi(z), "SetDomainConfig/1") != nil
	}

	t.Run("domain 2 pause", func(t *testing.T) {
		z := setup(t)
		pauseAt(t, z, 132, 2, false, pauseSubmit, true, nil)
		if !listed(t, z) {
			t.Fatal("expected domain 1's lapsed record listed")
		}
	})
	t.Run("global pause", func(t *testing.T) {
		z := setup(t)
		pauseAt(t, z, 132, 0, true, pauseSubmit, true, nil)
		if listed(t, z) {
			t.Fatal("expected domain 1's lapsed record deleted")
		}
	})
}

// A runtime upgrade and a config change exclude each other while
// either is pending, and a covering pause that shifts one keeps it
// pending past its unshifted expiry.
func TestSettlement_PendingChallengeExclusion_UsesShiftedTiming(t *testing.T) {
	t.Run("config pending blocks the spec change", func(t *testing.T) {
		z := newPauseDelayZenon(t)
		spec, _ := specChangeStep(t, z)
		callAt(t, z, 100, setDomainConfigStep(g.User5.Address, 1, 10, 11), nil)
		pauseAt(t, z, 102, 1, false, pauseSubmit, true, nil)
		callAt(t, z, 130, spec(), constants.ErrForbiddenParam)
	})
	t.Run("spec change pending blocks the config", func(t *testing.T) {
		z := newPauseDelayZenon(t)
		spec, _ := specChangeStep(t, z)
		callAt(t, z, 100, spec(), nil)
		pauseAt(t, z, 102, 1, false, pauseSubmit, true, nil)
		callAt(t, z, 130, setDomainConfigStep(g.User5.Address, 1, 10, 11), constants.ErrForbiddenParam)
	})
}
