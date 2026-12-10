//go:build !devnet

package constants_test

import (
	"testing"

	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
)

func TestDefaultBuildHasNoDevnetOverrides(t *testing.T) {
	if types.NetworkAdmin != types.CommunitySporkAddress {
		t.Errorf("NetworkAdmin is %s, want the community spork address %s", types.NetworkAdmin, types.CommunitySporkAddress)
	}
	if want := uint64(2 * constants.MomentumsPerEpoch); constants.MinAdministratorDelay != want {
		t.Errorf("MinAdministratorDelay is %d, want %d", constants.MinAdministratorDelay, want)
	}
	if want := uint64(constants.MomentumsPerEpoch); constants.MinSoftDelay != want {
		t.Errorf("MinSoftDelay is %d, want %d", constants.MinSoftDelay, want)
	}
	if want := uint64(constants.MomentumsPerEpoch); constants.WithdrawalDelayMin != want {
		t.Errorf("WithdrawalDelayMin is %d, want %d", constants.WithdrawalDelayMin, want)
	}
	if want := uint64(constants.MomentumsPerEpoch); constants.FeeEpochMomentums != want {
		t.Errorf("FeeEpochMomentums is %d, want %d", constants.FeeEpochMomentums, want)
	}
	if want := uint64(constants.MomentumsPerHour * 5 / 6); constants.UpdateMinNumMomentums != want {
		t.Errorf("UpdateMinNumMomentums is %d, want %d", constants.UpdateMinNumMomentums, want)
	}
	if constants.FallbackDelayMin != 60 {
		t.Errorf("FallbackDelayMin is %d, want 60", constants.FallbackDelayMin)
	}
	if want := constants.FeeEpochMomentums / 4; constants.FallbackDelayMax != want || want != 2160 {
		t.Errorf("FallbackDelayMax is %d, want %d (2160)", constants.FallbackDelayMax, want)
	}
	if want := uint64(constants.MomentumsPerEpoch); constants.DomainActivationGrace != want {
		t.Errorf("DomainActivationGrace is %d, want %d", constants.DomainActivationGrace, want)
	}
	if want := uint64(constants.MomentumsPerEpoch); constants.ChallengeValidityWindow != want {
		t.Errorf("ChallengeValidityWindow is %d, want %d", constants.ChallengeValidityWindow, want)
	}
	if want := uint64(2 * constants.MomentumsPerEpoch); constants.MinRuntimeUpgradeDelay != want {
		t.Errorf("MinRuntimeUpgradeDelay is %d, want %d", constants.MinRuntimeUpgradeDelay, want)
	}
	if want := uint64(7 * constants.MomentumsPerEpoch); constants.MaxPauseDuration != want {
		t.Errorf("MaxPauseDuration is %d, want %d", constants.MaxPauseDuration, want)
	}
	if want := uint64(constants.MomentumsPerEpoch); constants.PauseCooldown != want {
		t.Errorf("PauseCooldown is %d, want %d", constants.PauseCooldown, want)
	}
}
