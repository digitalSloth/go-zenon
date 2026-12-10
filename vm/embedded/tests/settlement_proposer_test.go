package tests

import (
	"fmt"
	"math/big"
	"testing"

	g "github.com/zenon-network/go-zenon/chain/genesis/mock"
	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
	"github.com/zenon-network/go-zenon/vm/embedded/implementation"
	"github.com/zenon-network/go-zenon/zenon/mock"
)

func roundRobinDomain(domainId uint32) domainParams {
	p := phase1Domain(domainId)
	p.ProposerPolicy = definition.ProposerPolicyRoundRobin
	return p
}

func TestSettlement_RegisterDomain_RoundRobinStoresPolicyAndActivationHeight(t *testing.T) {
	z := newSettlementZenon(t)

	before := rpcFrontierHeight(t, z)
	settlementCall(t, z, registerDomainStep(g.User5.Address, roundRobinDomain(1)), nil)
	after := rpcFrontierHeight(t, z)

	record := domainRecordOf(t, z, 1)
	if record.ProposerPolicy != definition.ProposerPolicyRoundRobin {
		t.Fatalf("policy %d want %d", record.ProposerPolicy, definition.ProposerPolicyRoundRobin)
	}
	if record.ActivationHeight <= before || record.ActivationHeight > after {
		t.Fatalf("activation height %d outside the registration window (%d, %d]", record.ActivationHeight, before, after)
	}
	if record.BacklogSinceHeight != 0 {
		t.Fatalf("a new domain has backlog height %d", record.BacklogSinceHeight)
	}
}

func TestSettlement_RegisterDomain_ActivationHeightFollowsPausedToActive(t *testing.T) {
	z := newSettlementZenon(t)

	paused := roundRobinDomain(1)
	paused.Status = definition.DomainStatusPaused
	settlementCall(t, z, registerDomainStep(g.User5.Address, paused), nil)
	registered := domainRecordOf(t, z, 1).ActivationHeight

	advanceMomentums(t, z, 20)
	active := paused
	active.Status = definition.DomainStatusActive
	before := rpcFrontierHeight(t, z)
	settlementCall(t, z, registerDomainStep(g.User5.Address, active), nil)
	opened := domainRecordOf(t, z, 1).ActivationHeight
	if opened < before || opened <= registered+19 {
		t.Fatalf("activation height %d after opening at ~%d, registered at %d", opened, before, registered)
	}

	advanceMomentums(t, z, 20)
	settlementCall(t, z, registerDomainStep(g.User5.Address, paused), nil)
	if got := domainRecordOf(t, z, 1); got.ActivationHeight != opened || got.Status != definition.DomainStatusPaused {
		t.Fatalf("ACTIVE to PAUSED changed the activation height: %+v want %d", got, opened)
	}
}

func TestSettlement_RegisterDomain_SingleRequiresAtMostOneActiveMember(t *testing.T) {
	z := newSettlementZenon(t)

	settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(1)), nil)
	registerExecutorFully(t, z, g.Pillar1.Address, g.User1.Address)
	settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(2)), nil)

	registerExecutorFully(t, z, g.Pillar2.Address, g.User2.Address)
	settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(3)), constants.ErrForbiddenParam)
	if last, err := definition.GetLastDomainId(settlementStorage(t, z)); err != nil || last != 2 {
		t.Fatalf("expected last domain id 2, got %d err %v", last, err)
	}
	settlementCall(t, z, registerDomainStep(g.User5.Address, roundRobinDomain(3)), nil)
}

func TestSettlement_RegisterDomain_SingleCountsOnlyActiveMembers(t *testing.T) {
	z := newSettlementZenon(t)
	savedLock, savedRevoke := constants.PillarEpochLockTime, constants.PillarEpochRevokeTime
	t.Cleanup(func() { constants.PillarEpochLockTime, constants.PillarEpochRevokeTime = savedLock, savedRevoke })
	constants.PillarEpochLockTime, constants.PillarEpochRevokeTime = 10, 1_000_000_000

	registerExecutorFully(t, z, g.Pillar1.Address, g.User1.Address)
	registerExecutorFully(t, z, g.Pillar2.Address, g.User2.Address)
	settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(1)), constants.ErrForbiddenParam)

	revoke := z.CallContract(&nom.AccountBlock{
		Address:   g.Pillar2.Address,
		ToAddress: types.PillarContract,
		Data:      definition.ABIPillars.PackMethodPanic(definition.RevokeMethodName, g.Pillar2Name),
	})
	z.InsertNewMomentum()
	z.InsertNewMomentum()
	revoke.Error(t, nil)

	if set, err := definition.GetExecutorSet(settlementStorage(t, z)); err != nil || len(set) != 2 {
		t.Fatalf("the revoked pillar's member must stay in the set, got %v err %v", set, err)
	}
	settlementCall(t, z, registerDomainStep(g.User5.Address, phase1Domain(1)), nil)
}

// newFallbackZenon returns a chain with a ROUND_ROBIN domain 1 holding one
// unbatched deposit, pillars 1 and 2 registered as executors, and the
// fallback delay lowered, with the domain's activation grace set to
// grace. The returned numbers are the deposit amount and the delay.
func newFallbackZenon(t *testing.T, grace uint64) (mock.MockZenon, int64, uint64) {
	z := newSettlementZenon(t)
	constants.MinSoftDelay = 10
	constants.MinAdministratorDelay = 10
	savedMin, savedFloor, savedGrace := constants.WithdrawalDelayMin, constants.FallbackDelayMin, constants.DomainActivationGrace
	t.Cleanup(func() {
		constants.WithdrawalDelayMin, constants.FallbackDelayMin, constants.DomainActivationGrace = savedMin, savedFloor, savedGrace
	})
	constants.WithdrawalDelayMin = 10
	constants.MinRuntimeUpgradeDelay = 10
	constants.FallbackDelayMin = 8
	constants.DomainActivationGrace = grace
	delay := constants.FallbackDelayMin

	p := roundRobinDomain(1)
	p.WithdrawalDelay, p.RuntimeUpgradeDelay = 10, 10
	settlementCall(t, z, registerDomainStep(g.User5.Address, p), nil)
	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), nil)
	advanceMomentums(t, z, constants.MinSoftDelay)
	settlementCall(t, z, setApprovedDAModesStep(g.User5.Address, 1, []byte{0}), nil)
	configureAsset(t, z, 1, assetIdFor(types.ZnnTokenStandard))
	settlementCall(t, z, setPeripheryConfigStep(g.User5.Address, big.NewInt(5), big.NewInt(1), delay), nil)
	advanceMomentums(t, z, constants.MinSoftDelay)
	settlementCall(t, z, setPeripheryConfigStep(g.User5.Address, big.NewInt(5), big.NewInt(1), delay), nil)
	registerExecutorFully(t, z, g.Pillar1.Address, g.User1.Address)
	registerExecutorFully(t, z, g.Pillar2.Address, g.User2.Address)

	settlementCall(t, z, depositStep(g.User1.Address, types.ZnnTokenStandard, 100, 1, types.Hash{0x07}, 5000), nil)
	return z, 100, delay
}

// fallbackSubmit lets the fallback open, then submits batch 0 from the
// executor of the pillar that is not the primary. It returns the primary
// and the submitter as derived through ProposerPrimary.
func fallbackSubmit(t *testing.T, z mock.MockZenon, amount int64, delay uint64) (primary, submitter *definition.ExecutorSetMember) {
	t.Helper()
	advanceMomentums(t, z, delay+2)

	set, err := definition.GetExecutorSet(settlementStorage(t, z))
	common.FailIfErr(t, err)
	pillars, err := z.Chain().GetFrontierMomentumStore().GetActivePillars()
	common.FailIfErr(t, err)
	h := rpcFrontierHeight(t, z)
	if h/constants.FeeEpochMomentums != (h+6)/constants.FeeEpochMomentums {
		t.Fatalf("height %d is too close to an epoch boundary", h)
	}
	primary = implementation.ProposerPrimary(set, pillars, 1, h/constants.FeeEpochMomentums)
	for _, m := range set {
		if m.PillarName != primary.PillarName {
			submitter = m
		}
	}

	root := hashFromByteForTest(0x51)
	settlementCall(t, z, submitBatchStep(submitter.ExecutorAddress, batchCommitment(1, 0, 0, 0, types.ZeroHash, root, submitter.ExecutorAddress, znnDepositSummary(amount))), nil)
	entry, err := definition.GetBatchEntry(settlementStorage(t, z), 1, 0)
	common.FailIfErr(t, err)
	if entry.ExecutorPillar != submitter.PillarName {
		t.Fatalf("batch names %q want %q", entry.ExecutorPillar, submitter.PillarName)
	}
	return primary, submitter
}

func executorOf(t *testing.T, z mock.MockZenon, pillar string) *definition.ExecutorSetMember {
	t.Helper()
	set, err := definition.GetExecutorSet(settlementStorage(t, z))
	common.FailIfErr(t, err)
	for _, m := range set {
		if m.PillarName == pillar {
			return m
		}
	}
	t.Fatalf("no member for %s", pillar)
	return nil
}

func TestSettlement_RoundRobin_FallbackMarksAndReRegistrationKeepsMark(t *testing.T) {
	z, amount, delay := newFallbackZenon(t, 3)
	primary, submitter := fallbackSubmit(t, z, amount, delay)

	marked := executorOf(t, z, primary.PillarName)
	if !marked.TimedOut || marked.TimedOutEpoch != rpcFrontierHeight(t, z)/constants.FeeEpochMomentums {
		t.Fatalf("primary not marked: %+v", marked)
	}
	if executorOf(t, z, submitter.PillarName).TimedOut {
		t.Fatal("the fallback submitter was marked")
	}

	producer := g.Pillar1.Address
	if primary.PillarName == g.Pillar2Name {
		producer = g.Pillar2.Address
	}
	settlementCall(t, z, registerExecutorStep(producer, g.User3.Address), nil)
	kept := executorOf(t, z, primary.PillarName)
	if kept.ExecutorAddress != g.User3.Address || !kept.TimedOut || kept.TimedOutEpoch != marked.TimedOutEpoch {
		t.Fatalf("re-registration changed the mark: %+v want %+v", kept, marked)
	}
}

func TestSettlement_RoundRobin_FallbackInsideActivationGraceMarksNobody(t *testing.T) {
	z, amount, delay := newFallbackZenon(t, 100000)
	fallbackSubmit(t, z, amount, delay)

	for _, name := range []string{g.Pillar1Name, g.Pillar2Name} {
		if m := executorOf(t, z, name); m.TimedOut {
			t.Fatalf("%s was marked inside the grace: %+v", name, m)
		}
	}
}

// fallbackBatchAt submits batch 0 from the executor of the pillar that
// is not the primary, in a call whose receive sees height h. It returns
// the primary and the submitter.
func fallbackBatchAt(t *testing.T, z mock.MockZenon, h uint64, amount int64, want error) (primary, submitter *definition.ExecutorSetMember) {
	t.Helper()
	set, err := definition.GetExecutorSet(settlementStorage(t, z))
	common.FailIfErr(t, err)
	pillars, err := z.Chain().GetFrontierMomentumStore().GetActivePillars()
	common.FailIfErr(t, err)
	primary = implementation.ProposerPrimary(set, pillars, 1, h/constants.FeeEpochMomentums)
	for _, m := range set {
		if m.PillarName != primary.PillarName {
			submitter = m
		}
	}
	root := hashFromByteForTest(0x51)
	commitment := batchCommitment(1, 0, 0, 0, types.ZeroHash, root, submitter.ExecutorAddress, znnDepositSummary(amount))
	callAt(t, z, h, submitBatchStep(submitter.ExecutorAddress, commitment), want)
	return primary, submitter
}

func TestSettlement_RoundRobin_FallbackWaitsOutASubmitPause(t *testing.T) {
	for _, global := range []bool{true, false} {
		for _, lifted := range []bool{true, false} {
			name := fmt.Sprintf("global=%v lifted=%v", global, lifted)

			// setUp returns the end height e of a PAUSE_SUBMIT that
			// starts after the backlog and ends later than the backlog
			// start plus the fallback delay.
			setUp := func(t *testing.T) (z mock.MockZenon, e, amount, delay uint64) {
				var deposit int64
				z, deposit, delay = newFallbackZenon(t, 100000)
				amount = uint64(deposit)
				b := domainRecordOf(t, z, 1).BacklogSinceHeight
				if b == 0 {
					t.Fatal("expected a backlog")
				}
				p := b + 3
				if lifted {
					e = b + delay + 4
					pauseAt(t, z, p, 1, global, pauseSubmit, true, nil)
					pauseAt(t, z, e, 1, global, pauseSubmit, false, nil)
					return z, e, amount, delay
				}
				constants.MaxPauseDuration = delay + 6
				pauseAt(t, z, p, 1, global, pauseSubmit, true, nil)
				return z, p + constants.MaxPauseDuration, amount, delay
			}

			t.Run(name+" rejected one momentum early", func(t *testing.T) {
				z, e, amount, delay := setUp(t)
				fallbackBatchAt(t, z, e+delay-1, int64(amount), constants.ErrPermissionDenied)
			})
			t.Run(name+" accepted at the end plus the fallback delay", func(t *testing.T) {
				z, e, amount, delay := setUp(t)
				primary, submitter := fallbackBatchAt(t, z, e+delay, int64(amount), nil)
				entry, err := definition.GetBatchEntry(settlementStorage(t, z), 1, 0)
				common.FailIfErr(t, err)
				if entry.ExecutorPillar != submitter.PillarName {
					t.Fatalf("batch names %q want %q", entry.ExecutorPillar, submitter.PillarName)
				}
				for _, m := range []*definition.ExecutorSetMember{primary, submitter} {
					if executorOf(t, z, m.PillarName).TimedOut {
						t.Fatalf("%s was marked inside the grace", m.PillarName)
					}
				}
			})
		}
	}
}
