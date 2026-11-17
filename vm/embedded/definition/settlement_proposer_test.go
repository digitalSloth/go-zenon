package definition

import (
	"math/big"
	"testing"

	"github.com/zenon-network/go-zenon/common/db"
)

func TestDomainRecord_RoundTrip_BacklogAndActivationHeights(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	record := &DomainRecord{
		DomainRecordKey:    DomainRecordKey{DomainId: 3},
		ProfileConfig:      []byte{},
		ChainBinding:       []byte{},
		ProposerPolicy:     ProposerPolicyRoundRobin,
		BacklogSinceHeight: 777,
		ActivationHeight:   42,
	}
	if err := record.Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetDomainRecord(memDb, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got.BacklogSinceHeight != 777 || got.ActivationHeight != 42 || got.ProposerPolicy != ProposerPolicyRoundRobin {
		t.Fatalf("got %+v", got)
	}
}

func TestExecutorSetMember_RoundTrip_TimedOutMark(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	in := &ExecutorSetMember{
		PillarName: "pillar-a", ExecutorAddress: addressFromByte(0x01), RegistrationHeight: 10,
		Status: ExecutorStatusActive, TimedOut: true, TimedOutEpoch: 9,
	}
	if err := in.Save(memDb); err != nil {
		t.Fatal(err)
	}
	set, err := GetExecutorSet(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if len(set) != 1 || *set[0] != *in {
		t.Fatalf("got %+v want %+v", set, in)
	}
}

func TestPeripheryConfig_RoundTrip_FallbackDelay(t *testing.T) {
	memDb := db.DisableNotFound(db.NewMemDB())
	in := &PeripheryConfig{ZnnPerByteOfPayload: big.NewInt(5), ZnnPerByteOfState: big.NewInt(9), FallbackDelay: 123}
	if err := in.Save(memDb); err != nil {
		t.Fatal(err)
	}
	got, err := GetPeripheryConfig(memDb)
	if err != nil {
		t.Fatal(err)
	}
	if got.FallbackDelay != 123 {
		t.Fatalf("got %+v", got)
	}
}

func TestExecutorSetMember_IsTimedOut(t *testing.T) {
	const m = uint64(5)
	marked := &ExecutorSetMember{TimedOut: true, TimedOutEpoch: m}
	for _, c := range []struct {
		epoch uint64
		want  bool
	}{{m, true}, {m + 1, true}, {m + 2, false}, {m + 100, false}} {
		if got := marked.IsTimedOut(c.epoch); got != c.want {
			t.Errorf("epoch %d: got %v want %v", c.epoch, got, c.want)
		}
	}
	unmarked := &ExecutorSetMember{TimedOut: false, TimedOutEpoch: m}
	if unmarked.IsTimedOut(m) {
		t.Error("an unmarked member reports timed out")
	}
}

func TestExecutorSetMember_IsTimedOut_MarkAtEpochZeroCoversEpochsZeroAndOne(t *testing.T) {
	m := &ExecutorSetMember{TimedOut: true, TimedOutEpoch: 0}
	if !m.IsTimedOut(1) || m.IsTimedOut(2) {
		t.Fatal("mark at epoch 0 must cover epochs 0 and 1 only")
	}
}
