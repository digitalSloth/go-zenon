package constants

import (
	"math"
	"math/big"
	"testing"
)

func TestIsWithdrawalDelayInBounds(t *testing.T) {
	if !IsWithdrawalDelayInBounds(WithdrawalDelayMin) {
		t.Fatal("expected floor to be in bounds")
	}
	if !IsWithdrawalDelayInBounds(WithdrawalDelayMax) {
		t.Fatal("expected ceiling to be in bounds")
	}
	if IsWithdrawalDelayInBounds(WithdrawalDelayMin - 1) {
		t.Fatal("expected below floor to be rejected")
	}
	if IsWithdrawalDelayInBounds(WithdrawalDelayMax + 1) {
		t.Fatal("expected above ceiling to be rejected")
	}
}

func TestIsMaxBatchWithdrawalInBounds(t *testing.T) {
	if !IsMaxBatchWithdrawalInBounds(MaxBatchWithdrawalFloor) {
		t.Fatal("expected floor to be in bounds")
	}
	if !IsMaxBatchWithdrawalInBounds(MaxBatchWithdrawalCeiling) {
		t.Fatal("expected ceiling to be in bounds")
	}
	belowFloor := new(big.Int).Sub(MaxBatchWithdrawalFloor, big.NewInt(1))
	if IsMaxBatchWithdrawalInBounds(belowFloor) {
		t.Fatal("expected below floor to be rejected")
	}
	aboveCeiling := new(big.Int).Add(MaxBatchWithdrawalCeiling, big.NewInt(1))
	if IsMaxBatchWithdrawalInBounds(aboveCeiling) {
		t.Fatal("expected above ceiling to be rejected")
	}
}

func TestIsRuntimeUpgradeDelayValid(t *testing.T) {
	d := MinRuntimeUpgradeDelay + 100
	if !IsRuntimeUpgradeDelayValid(d, d) {
		t.Fatal("expected equal delay to be valid")
	}
	if !IsRuntimeUpgradeDelayValid(d+1, d) {
		t.Fatal("expected greater delay to be valid")
	}
	if IsRuntimeUpgradeDelayValid(d-1, d) {
		t.Fatal("expected upgradeDelay < withdrawalDelay to be rejected")
	}
	if !IsRuntimeUpgradeDelayValid(MinRuntimeUpgradeDelay, WithdrawalDelayMin) {
		t.Fatal("expected the floor to be valid")
	}
	if IsRuntimeUpgradeDelayValid(MinRuntimeUpgradeDelay-1, WithdrawalDelayMin) {
		t.Fatal("expected a delay below MinRuntimeUpgradeDelay to be rejected")
	}
	if !IsRuntimeUpgradeDelayValid(WithdrawalDelayMax, 100) {
		t.Fatal("expected WithdrawalDelayMax to be valid")
	}
	if IsRuntimeUpgradeDelayValid(WithdrawalDelayMax+1, 100) {
		t.Fatal("expected a delay above WithdrawalDelayMax to be rejected")
	}
}

func TestIsInputGasInBounds(t *testing.T) {
	if !IsInputGasInBounds(0) {
		t.Fatal("expected a zero budget to be in bounds")
	}
	if !IsInputGasInBounds(math.MaxInt64 - 1) {
		t.Fatal("expected 2^63 - 2 to be in bounds")
	}
	if IsInputGasInBounds(math.MaxInt64) {
		t.Fatal("expected 2^63 - 1 to be rejected")
	}
	if IsInputGasInBounds(math.MaxUint64) {
		t.Fatal("expected the maximum uint64 to be rejected")
	}

	// The ceiling keeps every admissible budget inside a signed 64-bit metering
	// ledger, which is what lets the runtime treat a larger budget as impossible
	// rather than clamping it.
	if MaxInputGas >= uint64(math.MaxInt64) {
		t.Fatalf("MaxInputGas = %d, must stay below math.MaxInt64", MaxInputGas)
	}

	// A worst-case batch is MaxBatchInputs inputs each at the ceiling; that product
	// must not wrap.
	if MaxInputGas > math.MaxUint64/uint64(MaxBatchInputs) {
		t.Fatalf("MaxBatchInputs * MaxInputGas overflows uint64")
	}
}

func TestIsRuntimeValueInBounds(t *testing.T) {
	if IsRuntimeValueInBounds(0) {
		t.Fatal("expected zero to be rejected")
	}
	if !IsRuntimeValueInBounds(1) {
		t.Fatal("expected the floor to be in bounds")
	}
	if !IsRuntimeValueInBounds(MaxRuntimeValueCeiling) {
		t.Fatal("expected the ceiling to be in bounds")
	}
	if IsRuntimeValueInBounds(MaxRuntimeValueCeiling + 1) {
		t.Fatal("expected a value above the ceiling to be rejected")
	}
}

func TestIsFallbackDelayInBounds(t *testing.T) {
	if !IsFallbackDelayInBounds(FallbackDelayMin) {
		t.Fatal("expected the floor to be in bounds")
	}
	if !IsFallbackDelayInBounds(FallbackDelayMax) {
		t.Fatal("expected the ceiling to be in bounds")
	}
	if IsFallbackDelayInBounds(FallbackDelayMin - 1) {
		t.Fatal("expected a value below the floor to be rejected")
	}
	if IsFallbackDelayInBounds(FallbackDelayMax + 1) {
		t.Fatal("expected a value above the ceiling to be rejected")
	}
}

func TestFeeBurnShare(t *testing.T) {
	if FeeBurnShare != 30 {
		t.Fatalf("expected FeeBurnShare 30, got %d", FeeBurnShare)
	}
}

func TestIsZnnPerByteInBounds(t *testing.T) {
	cases := []struct {
		name    string
		check   func(*big.Int) bool
		floor   *big.Int
		ceiling *big.Int
	}{
		{"payload", IsZnnPerByteOfPayloadInBounds, ZnnPerByteOfPayloadFloor, ZnnPerByteOfPayloadCeiling},
		{"state", IsZnnPerByteOfStateInBounds, ZnnPerByteOfStateFloor, ZnnPerByteOfStateCeiling},
	}
	for _, c := range cases {
		if !c.check(c.floor) {
			t.Fatalf("%s: expected floor to be in bounds", c.name)
		}
		if !c.check(c.ceiling) {
			t.Fatalf("%s: expected ceiling to be in bounds", c.name)
		}
		if c.check(new(big.Int).Sub(c.floor, big.NewInt(1))) {
			t.Fatalf("%s: expected below floor to be rejected", c.name)
		}
		if c.check(new(big.Int).Add(c.ceiling, big.NewInt(1))) {
			t.Fatalf("%s: expected above ceiling to be rejected", c.name)
		}
		if c.check(nil) {
			t.Fatalf("%s: expected nil to be rejected", c.name)
		}
	}
}

func TestIsMaxBatchMintInBounds(t *testing.T) {
	if !IsMaxBatchMintInBounds(MaxBatchMintFloor) {
		t.Fatal("expected floor to be in bounds")
	}
	if !IsMaxBatchMintInBounds(MaxBatchMintCeiling) {
		t.Fatal("expected ceiling to be in bounds")
	}
	belowFloor := new(big.Int).Sub(MaxBatchMintFloor, big.NewInt(1))
	if IsMaxBatchMintInBounds(belowFloor) {
		t.Fatal("expected below floor to be rejected")
	}
	aboveCeiling := new(big.Int).Add(MaxBatchMintCeiling, big.NewInt(1))
	if IsMaxBatchMintInBounds(aboveCeiling) {
		t.Fatal("expected above ceiling to be rejected")
	}
	if IsMaxBatchMintInBounds(nil) {
		t.Fatal("expected nil to be rejected")
	}
}
