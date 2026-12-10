package constants

import (
	"math"
	"math/big"
)

// Fixed Settlement protocol constants (sizes in bytes unless noted).
const (
	MaxOnChainCommitmentSize = 1024 * 15 // 15 KiB
	MaxCallPayload           = 1024 * 8  // 8 KiB; WASM default of runtimeConfig.max_call_payload; Settlement enforces the domain's value
	MaxExecutionResult       = 1024 * 32 // 32 KiB
	MaxBatchInputs           = 64
	// MaxOutboxPerExecutionCeiling is the Core ceiling on a domain's
	// runtimeConfig max_outbox_per_execution. Outbox indices run from
	// 0 to the field's value, the last being the refund slot, so one
	// batch's outbox holds at most MaxBatchInputs * 256 messages.
	MaxOutboxPerExecutionCeiling = 255

	MaxChunkData             = 1024 * 15 // 15 KiB
	ChunkedInputExpiryWindow = 2880      // momentum heights
	MaxAssetsPerBatch        = 16
	MaxWithdrawalsPerUpdate  = 16
	ReleaseIntervalMomentums = 1 // minimum momentums between a domain's accepted ReleaseWithdrawals calls
	// MaxMerkleProofDepth bounds the steps in one MerkleProof against
	// any Merkle root of a batch. An outbox root has at most
	// MaxBatchInputs × 2^16 leaves, a receipt root at most
	// MaxBatchInputs, and an event root at most 2^16.
	MaxMerkleProofDepth   = 22
	MaxChunkSweepPerStart = 2  // expired chunked-input starts swept per accepted start
	FeeBurnShare          = 30 // percent of each settled fee burned
)

// Batch commitment version fields, in wire order.
const (
	SettlementProtocolVersion uint16 = 2
	SettlementOutboxVersion   uint16 = 1
	SettlementDAModeVersion   uint16 = 1 // of DAMode 0, the only DAMode
)

// Hard bounds on Settlement's configurable parameters and input budgets.
// The ceilings are placeholders to finalize before mainnet; the floors, and
// the enforcement of every bound, are fixed.
var (
	// Withdrawal-delay bounds (momentum heights).
	// Floor per MomentumsPerEpoch; ceiling is a pre-mainnet placeholder (~14 days).
	WithdrawalDelayMin = uint64(MomentumsPerEpoch)
	// pre-mainnet; finalize before mainnet
	WithdrawalDelayMax = uint64(MomentumsPerEpoch * 14)

	// FeeEpochMomentums is the length of a Settlement fee epoch in
	// momentum heights.
	FeeEpochMomentums = uint64(MomentumsPerEpoch)

	// ChallengeValidityWindow is the number of momentums after its due
	// height during which a Settlement time challenge can still
	// complete.
	ChallengeValidityWindow = uint64(MomentumsPerEpoch)

	// MinRuntimeUpgradeDelay is the floor of a domain's runtime-upgrade
	// delay (momentum heights).
	MinRuntimeUpgradeDelay = uint64(2 * MomentumsPerEpoch)

	// MaxPauseDuration is the number of momentums a Settlement pause
	// stays in force before it lapses.
	MaxPauseDuration = uint64(7 * MomentumsPerEpoch)

	// PauseCooldown is the number of momentums after a pause ends
	// during which the same scope cannot be set again.
	PauseCooldown = uint64(MomentumsPerEpoch)

	// MaxBatchWithdrawal floor/ceiling per (domain, asset).
	// Non-zero floor; ceiling is a pre-mainnet placeholder that also sizes the bond.
	MaxBatchWithdrawalFloor = big.NewInt(1)
	// pre-mainnet; finalize before mainnet
	MaxBatchWithdrawalCeiling = new(big.Int).Mul(big.NewInt(1_000_000), big.NewInt(Decimals))

	// MaxInputGas is the WASM domain default of runtimeConfig.max_input_gas under
	// the ATTESTATION profile and metering_version = 1. It is sized from the batch
	// rather than the input: an honest executor's worst case is
	// MaxBatchInputs * MaxInputGas, which at this value fits the 60 s batch budget
	// on the reference executor hardware. Settlement enforces the domain's
	// registered value, not this constant.
	//
	// pre-mainnet; finalize before mainnet
	MaxInputGas = uint64(100_000_000)

	// MaxRuntimeValueCeiling is the Core ceiling on the four byte-size
	// runtimeConfig fields max_execution_result, max_state_value_size,
	// max_event_data_size and max_chunked_payload. It bounds the
	// per-input witness and trace a validity proof must cover.
	//
	// pre-mainnet; finalize before mainnet
	MaxRuntimeValueCeiling = uint32(1024 * 1024)

	// FallbackDelayMin is the Core floor on the Periphery value T: the
	// momentums a domain's oldest unbatched input waits before any ACTIVE
	// executor-set member may submit its batch.
	FallbackDelayMin = uint64(60)

	// FallbackDelayMax is the Core ceiling on T. The fallback's tenure
	// resets each fee epoch, so the fallback opens within a fee epoch.
	FallbackDelayMax = FeeEpochMomentums / 4

	// DomainActivationGrace is the number of momentums after a domain's
	// activation height during which a fallback batch on that domain marks
	// no member timed-out.
	//
	// pre-mainnet; finalize before mainnet
	DomainActivationGrace = uint64(MomentumsPerEpoch)

	// Reserved for MINTED custody, symmetric to MaxBatchWithdrawal. Nothing reads
	// it while ESCROW is the only custody mode.
	MaxBatchMintFloor = big.NewInt(1)
	// pre-mainnet; finalize before mainnet
	MaxBatchMintCeiling = new(big.Int).Set(MaxBatchWithdrawalCeiling)

	// Layer-one fee price bounds, in ZNN base units per byte.
	ZnnPerByteOfPayloadFloor = big.NewInt(1)
	// pre-mainnet; finalize before mainnet
	ZnnPerByteOfPayloadCeiling = big.NewInt(Decimals)
	ZnnPerByteOfStateFloor     = big.NewInt(1)
	// pre-mainnet; finalize before mainnet
	ZnnPerByteOfStateCeiling = big.NewInt(Decimals)
)

// IsWithdrawalDelayInBounds reports whether a withdrawal delay (momentum
// heights) is within the enforced hard bounds.
func IsWithdrawalDelayInBounds(heights uint64) bool {
	return heights >= WithdrawalDelayMin && heights <= WithdrawalDelayMax
}

// IsFallbackDelayInBounds reports whether a T value (momentum heights)
// is within FallbackDelayMin and FallbackDelayMax.
func IsFallbackDelayInBounds(v uint64) bool {
	return v >= FallbackDelayMin && v <= FallbackDelayMax
}

// IsMaxBatchWithdrawalInBounds reports whether a MaxBatchWithdrawal value is
// within the enforced hard bounds.
func IsMaxBatchWithdrawalInBounds(v *big.Int) bool {
	if v == nil {
		return false
	}
	return v.Cmp(MaxBatchWithdrawalFloor) >= 0 && v.Cmp(MaxBatchWithdrawalCeiling) <= 0
}

// IsMaxBatchMintInBounds reports whether a MaxBatchMint value is within the
// enforced hard bounds. Reserved for MINTED custody; nothing calls it while
// ESCROW is the only custody mode.
func IsMaxBatchMintInBounds(v *big.Int) bool {
	if v == nil {
		return false
	}
	return v.Cmp(MaxBatchMintFloor) >= 0 && v.Cmp(MaxBatchMintCeiling) <= 0
}

// IsRuntimeUpgradeDelayValid reports whether a runtime-upgrade
// (stfSpecHash bump) delay is at least MinRuntimeUpgradeDelay and the
// domain's withdrawal delay, and stays within WithdrawalDelayMax, which
// keeps the time-challenge due-height sum from wrapping uint64.
func IsRuntimeUpgradeDelayValid(upgradeDelay, withdrawalDelay uint64) bool {
	return upgradeDelay >= MinRuntimeUpgradeDelay && upgradeDelay >= withdrawalDelay && upgradeDelay <= WithdrawalDelayMax
}

// IsInputGasInBounds reports whether an L2 gas value is below 2^63 - 1, the
// Core bound on every domain's max_input_gas, so every admissible budget fits
// the runtime's signed 64-bit metering ledger.
func IsInputGasInBounds(gas uint64) bool {
	return gas < math.MaxInt64
}

// IsRuntimeValueInBounds reports whether a byte-size runtimeConfig field is
// non-zero and within MaxRuntimeValueCeiling.
func IsRuntimeValueInBounds(v uint32) bool {
	return v >= 1 && v <= MaxRuntimeValueCeiling
}

// IsZnnPerByteOfPayloadInBounds reports whether a payload fee price is
// within the enforced hard bounds.
func IsZnnPerByteOfPayloadInBounds(v *big.Int) bool {
	if v == nil {
		return false
	}
	return v.Cmp(ZnnPerByteOfPayloadFloor) >= 0 && v.Cmp(ZnnPerByteOfPayloadCeiling) <= 0
}

// IsZnnPerByteOfStateInBounds reports whether a state fee price is within
// the enforced hard bounds.
func IsZnnPerByteOfStateInBounds(v *big.Int) bool {
	if v == nil {
		return false
	}
	return v.Cmp(ZnnPerByteOfStateFloor) >= 0 && v.Cmp(ZnnPerByteOfStateCeiling) <= 0
}
