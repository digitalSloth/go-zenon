package implementation

import (
	"math/big"
	"testing"

	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
)

const rrDelay = uint64(20)

// rrAdmit0 lies in epoch 3, so the epoch a mark records is never 0.
var rrAdmit0 = 3*constants.FeeEpochMomentums + 100

func namedPillars(names ...string) []*definition.PillarInfo {
	out := make([]*definition.PillarInfo, 0, len(names))
	for _, name := range names {
		out = append(out, &definition.PillarInfo{Name: name})
	}
	return out
}

func activeMember(name string, b byte) *definition.ExecutorSetMember {
	return &definition.ExecutorSetMember{PillarName: name, ExecutorAddress: feeTestAddress(b), Status: definition.ExecutorStatusActive}
}

func setGrace(t *testing.T, value uint64) {
	t.Helper()
	saved := constants.DomainActivationGrace
	constants.DomainActivationGrace = value
	t.Cleanup(func() { constants.DomainActivationGrace = saved })
}

// proposerStorage returns a storage with domain batchDomain under policy,
// activated at height 1, and members pillar-a and pillar-b. withConfig
// stores a Periphery record whose fallback delay is rrDelay.
func proposerStorage(t *testing.T, policy uint8, withConfig bool) db.DB {
	t.Helper()
	storage := batchStorage(t)
	common.FailIfErr(t, (&definition.DomainRecord{
		DomainRecordKey: definition.DomainRecordKey{DomainId: batchDomain}, DomainClass: 1,
		ProposerPolicy: policy, ActivationHeight: 1,
	}).Save(storage))
	common.FailIfErr(t, activeMember("pillar-b", 0xE2).Save(storage))
	if withConfig {
		common.FailIfErr(t, (&definition.PeripheryConfig{
			ZnnPerByteOfPayload: big.NewInt(0), ZnnPerByteOfState: big.NewInt(0), FallbackDelay: rrDelay,
		}).Save(storage))
	}
	return storage
}

func proposerSet(t *testing.T, storage db.DB) []*definition.ExecutorSetMember {
	t.Helper()
	set, err := definition.GetExecutorSet(storage)
	common.FailIfErr(t, err)
	return set
}

func memberNamed(t *testing.T, storage db.DB, name string) *definition.ExecutorSetMember {
	t.Helper()
	for _, m := range proposerSet(t, storage) {
		if m.PillarName == name {
			return m
		}
	}
	t.Fatalf("no member %s", name)
	return nil
}

// primaryAt and otherAt return the two members' roles at height, derived
// through ProposerPrimary.
func primaryAt(t *testing.T, storage db.DB, height uint64) *definition.ExecutorSetMember {
	t.Helper()
	primary := ProposerPrimary(proposerSet(t, storage), feeTestPillars(), batchDomain, feeEpochOf(height))
	if primary == nil {
		t.Fatal("no primary")
	}
	return primary
}

func otherAt(t *testing.T, storage db.DB, height uint64) *definition.ExecutorSetMember {
	t.Helper()
	primary := primaryAt(t, storage, height)
	for _, m := range proposerSet(t, storage) {
		if m.PillarName != primary.PillarName {
			return m
		}
	}
	t.Fatal("no second member")
	return nil
}

func submitAs(t *testing.T, storage db.DB, height uint64, caller *definition.ExecutorSetMember, spec batchSpec) error {
	t.Helper()
	spec.executor = caller.ExecutorAddress
	entry, _, _, err := decodeBatchCommitment(encodeCommitment(spec))
	common.FailIfErr(t, err)
	return acceptBatch(storage, height, feeTestPillars(), caller.ExecutorAddress, entry)
}

func admitAt(t *testing.T, storage db.DB, height uint64, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		common.FailIfErr(t, admitInput(storage, testMomentum(height), batchDomain, testSend(byte(int(height)+i)), nil, types.ZeroHash, nil, nil))
	}
}

func backlogOf(t *testing.T, storage db.DB) uint64 {
	t.Helper()
	record, err := definition.GetDomainRecord(storage, batchDomain)
	common.FailIfErr(t, err)
	return record.BacklogSinceHeight
}

func expectMarks(t *testing.T, storage db.DB, want map[string]bool) {
	t.Helper()
	for name, marked := range want {
		if got := memberNamed(t, storage, name).TimedOut; got != marked {
			t.Fatalf("%s TimedOut %v want %v", name, got, marked)
		}
	}
}

func TestProposerPrimary_RotatesAcrossEpochsAndDomains(t *testing.T) {
	set := []*definition.ExecutorSetMember{activeMember("p0", 1), activeMember("p1", 2), activeMember("p2", 3)}
	pillars := namedPillars("p0", "p1", "p2")
	for epoch := uint64(0); epoch <= 5; epoch++ {
		for domain := uint32(1); domain <= 2; domain++ {
			want := set[(epoch+uint64(domain))%3]
			if got := ProposerPrimary(set, pillars, domain, epoch); got != want {
				t.Fatalf("epoch %d domain %d: got %v want %s", epoch, domain, got, want.PillarName)
			}
		}
	}
}

func TestProposerPrimary_SkipsTimedOutMember(t *testing.T) {
	set := []*definition.ExecutorSetMember{activeMember("p0", 1), activeMember("p1", 2), activeMember("p2", 3)}
	set[1].TimedOut, set[1].TimedOutEpoch = true, 4
	pillars := namedPillars("p0", "p1", "p2")
	remaining := []*definition.ExecutorSetMember{set[0], set[2]}
	for epoch := uint64(4); epoch <= 5; epoch++ {
		for domain := uint32(1); domain <= 2; domain++ {
			want := remaining[(epoch+uint64(domain))%2]
			if got := ProposerPrimary(set, pillars, domain, epoch); got != want {
				t.Fatalf("epoch %d domain %d: got %v want %s", epoch, domain, got, want.PillarName)
			}
		}
	}
}

func TestProposerPrimary_AllMarkedRotatesOverAll(t *testing.T) {
	set := []*definition.ExecutorSetMember{activeMember("p0", 1), activeMember("p1", 2), activeMember("p2", 3)}
	for _, m := range set {
		m.TimedOut, m.TimedOutEpoch = true, 4
	}
	pillars := namedPillars("p0", "p1", "p2")
	for epoch := uint64(4); epoch <= 5; epoch++ {
		for domain := uint32(1); domain <= 2; domain++ {
			want := set[(epoch+uint64(domain))%3]
			if got := ProposerPrimary(set, pillars, domain, epoch); got != want {
				t.Fatalf("epoch %d domain %d: got %v want %s", epoch, domain, got, want.PillarName)
			}
		}
	}
}

func TestProposerPrimary_NoActiveMember(t *testing.T) {
	if got := ProposerPrimary(nil, namedPillars("p0"), 1, 3); got != nil {
		t.Fatalf("empty set: got %v", got)
	}
	set := []*definition.ExecutorSetMember{activeMember("p0", 1), activeMember("p1", 2)}
	if got := ProposerPrimary(set, nil, 1, 3); got != nil {
		t.Fatalf("no active pillar: got %v", got)
	}
	if got := ProposerPrimary(set, namedPillars("other"), 1, 3); got != nil {
		t.Fatalf("pillars absent from the set: got %v", got)
	}
	set[0].Status, set[1].Status = 1, 1
	if got := ProposerPrimary(set, namedPillars("p0", "p1"), 1, 3); got != nil {
		t.Fatalf("members not ACTIVE: got %v", got)
	}
}

func TestProposerPrimary_NonActiveMemberIsNeverPrimary(t *testing.T) {
	set := []*definition.ExecutorSetMember{activeMember("p0", 1), activeMember("p1", 2), activeMember("p2", 3)}
	set[1].Status = 1
	pillars := namedPillars("p0", "p1", "p2")
	for epoch := uint64(0); epoch < 6; epoch++ {
		if got := ProposerPrimary(set, pillars, 1, epoch); got == nil || got.PillarName == "p1" {
			t.Fatalf("epoch %d: got %v", epoch, got)
		}
	}
}

func TestProposerPrimary_SetChangeMidEpoch(t *testing.T) {
	set := []*definition.ExecutorSetMember{activeMember("p0", 1), activeMember("p1", 2), activeMember("p2", 3)}
	const epoch, domain = uint64(7), uint32(2)
	before := ProposerPrimary(set, namedPillars("p0", "p1", "p2"), domain, epoch)
	if before != set[(epoch+uint64(domain))%3] {
		t.Fatalf("before: got %v", before)
	}
	remaining := []*definition.ExecutorSetMember{set[0], set[2]}
	after := ProposerPrimary(set, namedPillars("p0", "p2"), domain, epoch)
	if after != remaining[(epoch+uint64(domain))%2] {
		t.Fatalf("after: got %v want %s", after, remaining[(epoch+uint64(domain))%2].PillarName)
	}
	again := ProposerPrimary(set, namedPillars("p0", "p2"), domain, epoch)
	if again != after {
		t.Fatalf("the primary is not deterministic: %v then %v", after, again)
	}
}

func TestProposerPrimary_SingleActiveMemberIsAlwaysPrimary(t *testing.T) {
	set := []*definition.ExecutorSetMember{activeMember("p0", 1)}
	for epoch := uint64(0); epoch < 4; epoch++ {
		for domain := uint32(0); domain < 3; domain++ {
			if got := ProposerPrimary(set, namedPillars("p0"), domain, epoch); got != set[0] {
				t.Fatalf("epoch %d domain %d: got %v", epoch, domain, got)
			}
		}
	}
	set[0].TimedOut, set[0].TimedOutEpoch = true, 2
	if got := ProposerPrimary(set, namedPillars("p0"), 1, 2); got != set[0] {
		t.Fatalf("marked sole member: got %v", got)
	}
}

func TestRoundRobin_MarkLapsesAtEpochMPlus2(t *testing.T) {
	const marked = uint64(3)
	set := []*definition.ExecutorSetMember{activeMember("p0", 1), activeMember("p1", 2)}
	set[0].TimedOut, set[0].TimedOutEpoch = true, marked
	pillars := namedPillars("p0", "p1")
	epochLen := constants.FeeEpochMomentums

	lastBefore := (marked+2)*epochLen - 1
	firstAfter := (marked + 2) * epochLen
	for domain := uint32(0); domain < 2; domain++ {
		if got := ProposerPrimary(set, pillars, domain, feeEpochOf(lastBefore)); got != set[1] {
			t.Fatalf("domain %d at height %d: got %v want p1", domain, lastBefore, got)
		}
	}
	if !set[0].IsTimedOut(feeEpochOf(lastBefore)) || set[0].IsTimedOut(feeEpochOf(firstAfter)) {
		t.Fatal("mark does not lapse at the first height of epoch M+2")
	}
	sawMarked, sawOther := false, false
	for domain := uint32(0); domain < 2; domain++ {
		switch ProposerPrimary(set, pillars, domain, feeEpochOf(firstAfter)) {
		case set[0]:
			sawMarked = true
		case set[1]:
			sawOther = true
		}
	}
	if !sawMarked || !sawOther {
		t.Fatalf("rotation does not run over both members at height %d", firstAfter)
	}
	if !set[0].TimedOut {
		t.Fatal("the lapse wrote to the record")
	}
}

func TestAcceptBatch_RoundRobin_PrimaryAcceptedBeforeFallbackOpens(t *testing.T) {
	setGrace(t, 10)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)
	admitAt(t, storage, rrAdmit0, 2)

	h := rrAdmit0 + 1
	primary := primaryAt(t, storage, h)
	common.FailIfErr(t, submitAs(t, storage, h, primary, batchSpec{domain: batchDomain, first: 0, last: 0, post: rootOf(0x51)}))

	entry, err := definition.GetBatchEntry(storage, batchDomain, 0)
	common.FailIfErr(t, err)
	if entry.ExecutorPillar != primary.PillarName {
		t.Fatalf("entry names %q want %q", entry.ExecutorPillar, primary.PillarName)
	}
	expectMarks(t, storage, map[string]bool{"pillar-a": false, "pillar-b": false})
}

func TestAcceptBatch_RoundRobin_FallbackOpensExactlyAtDelay(t *testing.T) {
	setGrace(t, 10)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)
	admitAt(t, storage, rrAdmit0, 1)

	early := rrAdmit0 + rrDelay - 1
	expectErr(t, "one momentum before T", submitAs(t, storage, early, otherAt(t, storage, early), batchSpec{domain: batchDomain, first: 0, last: 0}), constants.ErrPermissionDenied)
	if got := cursorOf(t, storage, batchDomain); got.ConsumedInputCount != 0 || got.NextBatchId != 0 {
		t.Fatalf("rejected batch moved the cursor: %+v", got)
	}
	if got := backlogOf(t, storage); got != rrAdmit0 {
		t.Fatalf("rejected batch changed the backlog height to %d", got)
	}
	if !hasInput(t, storage, batchDomain, 0) {
		t.Fatal("rejected batch consumed the input")
	}
	expectMarks(t, storage, map[string]bool{"pillar-a": false, "pillar-b": false})

	at := rrAdmit0 + rrDelay
	primary, submitter := primaryAt(t, storage, at), otherAt(t, storage, at)
	common.FailIfErr(t, submitAs(t, storage, at, submitter, batchSpec{domain: batchDomain, first: 0, last: 0, post: rootOf(0x51)}))

	marked := memberNamed(t, storage, primary.PillarName)
	if !marked.TimedOut || marked.TimedOutEpoch != feeEpochOf(at) {
		t.Fatalf("primary not marked at epoch %d: %+v", feeEpochOf(at), marked)
	}
	if memberNamed(t, storage, submitter.PillarName).TimedOut {
		t.Fatal("the fallback submitter was marked")
	}
	entry, err := definition.GetBatchEntry(storage, batchDomain, 0)
	common.FailIfErr(t, err)
	if entry.ExecutorPillar != submitter.PillarName {
		t.Fatalf("entry names %q want %q", entry.ExecutorPillar, submitter.PillarName)
	}
}

func TestAcceptBatch_RoundRobin_PrimaryAfterDelayMarksNobody(t *testing.T) {
	setGrace(t, 10)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)
	admitAt(t, storage, rrAdmit0, 1)

	at := rrAdmit0 + rrDelay + 5
	common.FailIfErr(t, submitAs(t, storage, at, primaryAt(t, storage, at), batchSpec{domain: batchDomain, first: 0, last: 0}))
	expectMarks(t, storage, map[string]bool{"pillar-a": false, "pillar-b": false})
}

func TestAcceptBatch_RoundRobin_FallbackInsideGraceMarksNobody(t *testing.T) {
	setGrace(t, rrAdmit0+1000)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)
	admitAt(t, storage, rrAdmit0, 1)

	at := rrAdmit0 + rrDelay
	common.FailIfErr(t, submitAs(t, storage, at, otherAt(t, storage, at), batchSpec{domain: batchDomain, first: 0, last: 0}))
	expectMarks(t, storage, map[string]bool{"pillar-a": false, "pillar-b": false})
}

func TestAcceptBatch_RoundRobin_NoPeripheryRecordKeepsFallbackClosed(t *testing.T) {
	setGrace(t, 10)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, false)
	admitAt(t, storage, rrAdmit0, 1)

	late := rrAdmit0 + 1_000_000
	expectErr(t, "non-primary", submitAs(t, storage, late, otherAt(t, storage, late), batchSpec{domain: batchDomain, first: 0, last: 0}), constants.ErrPermissionDenied)
	common.FailIfErr(t, submitAs(t, storage, late, primaryAt(t, storage, late), batchSpec{domain: batchDomain, first: 0, last: 0}))
}

func TestAcceptBatch_RoundRobin_EmptyBacklogKeepsFallbackClosed(t *testing.T) {
	setGrace(t, 10)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)

	late := rrAdmit0 + 1_000_000
	expectErr(t, "non-primary", submitAs(t, storage, late, otherAt(t, storage, late), batchSpec{domain: batchDomain, first: 0, last: 0}), constants.ErrPermissionDenied)
}

func TestAcceptBatch_RoundRobin_FallbackBatchByMarkedMemberClearsItsMark(t *testing.T) {
	setGrace(t, 10)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)
	admitAt(t, storage, rrAdmit0, 1)

	at := rrAdmit0 + rrDelay
	// Marking the member that would be the non-primary makes the other
	// member the primary at every height of the epoch.
	victim := otherAt(t, storage, at)
	victim.TimedOut, victim.TimedOutEpoch = true, feeEpochOf(at)
	common.FailIfErr(t, victim.Save(storage))
	primary := primaryAt(t, storage, at)
	if primary.PillarName == victim.PillarName {
		t.Fatalf("marked member %s is still primary", victim.PillarName)
	}

	common.FailIfErr(t, submitAs(t, storage, at, memberNamed(t, storage, victim.PillarName), batchSpec{domain: batchDomain, first: 0, last: 0}))
	cleared := memberNamed(t, storage, victim.PillarName)
	if cleared.TimedOut || cleared.TimedOutEpoch != 0 {
		t.Fatalf("mark not cleared: %+v", cleared)
	}
	if !memberNamed(t, storage, primary.PillarName).TimedOut {
		t.Fatal("the primary was not marked by the fallback batch")
	}
}

func TestAcceptBatch_RoundRobin_AllMarkedPrimaryBatchClearsOnlyItsOwnMark(t *testing.T) {
	setGrace(t, 10)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)
	admitAt(t, storage, rrAdmit0, 1)

	at := rrAdmit0 + 1
	for _, m := range proposerSet(t, storage) {
		m.TimedOut, m.TimedOutEpoch = true, feeEpochOf(at)
		common.FailIfErr(t, m.Save(storage))
	}
	primary := primaryAt(t, storage, at)
	other := otherAt(t, storage, at)

	common.FailIfErr(t, submitAs(t, storage, at, primary, batchSpec{domain: batchDomain, first: 0, last: 0}))
	expectMarks(t, storage, map[string]bool{primary.PillarName: false, other.PillarName: true})
}

func TestAcceptBatch_RoundRobin_FallbackWithAllMarkedRemarksPrimaryWithCurrentEpoch(t *testing.T) {
	setGrace(t, 10)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)
	admitAt(t, storage, rrAdmit0, 1)

	at := rrAdmit0 + rrDelay
	for _, m := range proposerSet(t, storage) {
		m.TimedOut, m.TimedOutEpoch = true, feeEpochOf(at)-1
		common.FailIfErr(t, m.Save(storage))
	}
	primary, submitter := primaryAt(t, storage, at), otherAt(t, storage, at)

	common.FailIfErr(t, submitAs(t, storage, at, submitter, batchSpec{domain: batchDomain, first: 0, last: 0}))
	if got := memberNamed(t, storage, primary.PillarName); !got.TimedOut || got.TimedOutEpoch != feeEpochOf(at) {
		t.Fatalf("primary not re-marked at epoch %d: %+v", feeEpochOf(at), got)
	}
	if got := memberNamed(t, storage, submitter.PillarName); got.TimedOut {
		t.Fatalf("submitter mark not cleared: %+v", got)
	}
}

func TestAcceptBatch_Single_TwoMembersRejectsNonPrimaryBeforeT(t *testing.T) {
	setGrace(t, 10)
	storage := proposerStorage(t, definition.ProposerPolicySingle, true)
	admitAt(t, storage, rrAdmit0, 1)

	early := rrAdmit0 + rrDelay - 1
	expectErr(t, "non-primary before T", submitAs(t, storage, early, otherAt(t, storage, early), batchSpec{domain: batchDomain, first: 0, last: 0}), constants.ErrPermissionDenied)

	at := rrAdmit0 + rrDelay
	common.FailIfErr(t, submitAs(t, storage, at, otherAt(t, storage, at), batchSpec{domain: batchDomain, first: 0, last: 0}))
}

func TestCheckProposerEntitlement_GraceBoundary(t *testing.T) {
	setGrace(t, 50)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)
	set := proposerSet(t, storage)
	record := &definition.DomainRecord{
		DomainRecordKey: definition.DomainRecordKey{DomainId: batchDomain}, BacklogSinceHeight: 1, ActivationHeight: 1,
	}
	check := func(height uint64) (*definition.ExecutorSetMember, *definition.ExecutorSetMember) {
		primary := ProposerPrimary(set, feeTestPillars(), batchDomain, feeEpochOf(height))
		var other *definition.ExecutorSetMember
		for _, m := range set {
			if m != primary {
				other = m
			}
		}
		marked, err := checkProposerEntitlement(storage, set, record, height, feeTestPillars(), other.PillarName)
		common.FailIfErr(t, err)
		return marked, primary
	}

	if marked, _ := check(50); marked != nil {
		t.Fatalf("height 49 momentums after activation marks %s", marked.PillarName)
	}
	if marked, primary := check(51); marked != primary {
		t.Fatalf("first height past the grace: marked %v want %s", marked, primary.PillarName)
	}

	record.ActivationHeight = 40
	if marked, _ := check(51); marked != nil {
		t.Fatalf("a later activation height keeps the grace open, marked %s", marked.PillarName)
	}
}

func TestBacklogSinceHeight_Clock(t *testing.T) {
	setGrace(t, 10)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)
	if got := backlogOf(t, storage); got != 0 {
		t.Fatalf("empty backlog height %d", got)
	}

	const h1, h2 = uint64(100), uint64(105)
	admitAt(t, storage, h1, 1)
	admitAt(t, storage, h2, 2)
	if got := backlogOf(t, storage); got != h1 {
		t.Fatalf("after two admissions got %d want %d", got, h1)
	}

	h := uint64(110)
	common.FailIfErr(t, submitAs(t, storage, h, primaryAt(t, storage, h), batchSpec{domain: batchDomain, first: 0, last: 0, post: rootOf(0x51)}))
	if got := backlogOf(t, storage); got != h {
		t.Fatalf("batch leaving inputs: got %d want %d", got, h)
	}

	h = 111
	common.FailIfErr(t, submitAs(t, storage, h, primaryAt(t, storage, h), batchSpec{domain: batchDomain, batchId: 1, first: 1, last: 2, pre: rootOf(0x51), post: rootOf(0x52)}))
	if got := backlogOf(t, storage); got != 0 {
		t.Fatalf("batch consuming the rest: got %d want 0", got)
	}

	admitAt(t, storage, 120, 1)
	if got := backlogOf(t, storage); got != 120 {
		t.Fatalf("admission to an empty backlog: got %d want 120", got)
	}
}

// fallbackAt admits one input at backlogAt, then submits the fallback
// batch of a non-primary at height. It returns the storage and the
// primary at height.
func fallbackAt(t *testing.T, backlogAt, height uint64, prepare func(db.DB)) (db.DB, *definition.ExecutorSetMember) {
	t.Helper()
	setGrace(t, 10)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)
	admitAt(t, storage, backlogAt, 1)
	if prepare != nil {
		prepare(storage)
	}
	primary := primaryAt(t, storage, height)
	common.FailIfErr(t, submitAs(t, storage, height, otherAt(t, storage, height), batchSpec{domain: batchDomain, first: 0, last: 0}))
	return storage, primary
}

func TestAcceptBatch_RoundRobin_FallbackAtEpochBoundaryMarksNobody(t *testing.T) {
	boundary := 4 * constants.FeeEpochMomentums
	storage, _ := fallbackAt(t, boundary-rrDelay, boundary, nil)
	expectMarks(t, storage, map[string]bool{"pillar-a": false, "pillar-b": false})
	if got, err := definition.GetRotationChangedHeight(storage); err != nil || got != 0 {
		t.Fatalf("rotation changed height %d (%v) after an unmarked fallback batch", got, err)
	}
}

func TestAcceptBatch_RoundRobin_PrimaryTenureBoundary(t *testing.T) {
	boundary := 4 * constants.FeeEpochMomentums
	backlogAt := boundary - rrDelay - 5

	storage, _ := fallbackAt(t, backlogAt, boundary+rrDelay-1, nil)
	expectMarks(t, storage, map[string]bool{"pillar-a": false, "pillar-b": false})

	storage, primary := fallbackAt(t, backlogAt, boundary+rrDelay, nil)
	other := "pillar-a"
	if primary.PillarName == "pillar-a" {
		other = "pillar-b"
	}
	expectMarks(t, storage, map[string]bool{primary.PillarName: true, other: false})
	if got, err := definition.GetRotationChangedHeight(storage); err != nil || got != boundary+rrDelay {
		t.Fatalf("rotation changed height %d (%v) want %d", got, err, boundary+rrDelay)
	}
}

func TestAcceptBatch_RoundRobin_RotationChangeResetsTenure(t *testing.T) {
	changedAt := rrAdmit0 + 5
	prepare := func(storage db.DB) {
		common.FailIfErr(t, definition.SetRotationChangedHeight(storage, changedAt))
	}

	storage, _ := fallbackAt(t, rrAdmit0, changedAt+rrDelay-1, prepare)
	expectMarks(t, storage, map[string]bool{"pillar-a": false, "pillar-b": false})

	storage, primary := fallbackAt(t, rrAdmit0, changedAt+rrDelay, prepare)
	marks := map[string]bool{"pillar-a": false, "pillar-b": false}
	marks[primary.PillarName] = true
	expectMarks(t, storage, marks)
}

func TestAcceptBatch_RoundRobin_ClearingAMarkChangesRotation(t *testing.T) {
	setGrace(t, rrAdmit0+1000)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)
	admitAt(t, storage, rrAdmit0, 1)
	at := rrAdmit0 + rrDelay
	marked := memberNamed(t, storage, "pillar-a")
	marked.TimedOut, marked.TimedOutEpoch = true, feeEpochOf(at)
	common.FailIfErr(t, marked.Save(storage))

	common.FailIfErr(t, submitAs(t, storage, at, marked, batchSpec{domain: batchDomain, first: 0, last: 0}))
	expectMarks(t, storage, map[string]bool{"pillar-a": false, "pillar-b": false})
	if got, err := definition.GetRotationChangedHeight(storage); err != nil || got != at {
		t.Fatalf("rotation changed height %d (%v) want %d", got, err, at)
	}
}

func TestAcceptBatch_RoundRobin_ClearingALapsedMarkKeepsRotation(t *testing.T) {
	setGrace(t, rrAdmit0+1000)
	storage := proposerStorage(t, definition.ProposerPolicyRoundRobin, true)
	admitAt(t, storage, rrAdmit0, 1)
	at := rrAdmit0 + rrDelay
	marked := memberNamed(t, storage, "pillar-a")
	marked.TimedOut, marked.TimedOutEpoch = true, feeEpochOf(at)-2
	common.FailIfErr(t, marked.Save(storage))

	common.FailIfErr(t, submitAs(t, storage, at, marked, batchSpec{domain: batchDomain, first: 0, last: 0}))
	if memberNamed(t, storage, "pillar-a").TimedOut {
		t.Fatal("the lapsed mark was not cleared")
	}
	if got, err := definition.GetRotationChangedHeight(storage); err != nil || got != 0 {
		t.Fatalf("clearing a lapsed mark set the rotation height to %d (%v)", got, err)
	}
}
