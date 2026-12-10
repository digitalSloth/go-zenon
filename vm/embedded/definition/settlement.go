package definition

import (
	"bytes"
	"encoding/binary"
	"math/big"
	"strconv"
	"strings"

	"github.com/pkg/errors"

	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/crypto"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/abi"
	"github.com/zenon-network/go-zenon/vm/constants"
)

const (
	jsonSettlement = `
	[
		{"type":"function","name":"Update","inputs":[]},
		{"type":"function","name":"ReleaseWithdrawals","inputs":[
			{"name":"domainId","type":"uint32"}]},
		{"type":"function","name":"CollectReward","inputs":[]},
		{"type":"function","name":"RegisterExecutor","inputs":[
			{"name":"executorAddress","type":"address"}]},
		{"type":"function","name":"SetPeripheryConfig","inputs":[
			{"name":"znnPerByteOfPayload","type":"uint256"},
			{"name":"znnPerByteOfState","type":"uint256"},
			{"name":"fallbackDelay","type":"uint64"}]},

		{"type":"function","name":"RegisterDomain","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"domainClass","type":"uint8"},
			{"name":"runtimeKind","type":"uint8"},
			{"name":"genesisStateRoot","type":"hash"},
			{"name":"runtimeConfig","type":"bytes"},
			{"name":"inputSource","type":"uint8"},
			{"name":"execProfile","type":"uint8"},
			{"name":"foreignProfile","type":"uint8"},
			{"name":"profileConfig","type":"bytes"},
			{"name":"chainBinding","type":"bytes"},
			{"name":"proposerPolicy","type":"uint8"},
			{"name":"finalityModel","type":"uint8"},
			{"name":"status","type":"uint8"},
			{"name":"withdrawalDelay","type":"uint64"},
			{"name":"runtimeUpgradeDelay","type":"uint64"}]},
		{"type":"function","name":"SetDomainConfig","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"withdrawalDelay","type":"uint64"},
			{"name":"runtimeUpgradeDelay","type":"uint64"}]},
		{"type":"function","name":"SetAssetConfig","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"assetId","type":"hash"},
			{"name":"maxBatchWithdrawal","type":"uint256"}]},
		{"type":"function","name":"SetApprovedDAModes","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"modes","type":"bytes"}]},
		{"type":"function","name":"Pause","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"isGlobal","type":"bool"},
			{"name":"scope","type":"uint8"},
			{"name":"active","type":"bool"}]},
		{"type":"function","name":"Deposit","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"targetContract","type":"hash"},
			{"name":"plasmaLimit","type":"uint64"}]},
		{"type":"function","name":"SubmitBatch","inputs":[
			{"name":"commitment","type":"bytes"}]},
		{"type":"function","name":"RelayMessage","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"batchId","type":"uint64"},
			{"name":"message","type":"bytes"},
			{"name":"inclusionProof","type":"bytes"}]},
		{"type":"function","name":"ChunkedInputStart","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"targetContract","type":"hash"},
			{"name":"plasmaLimit","type":"uint64"},
			{"name":"payloadHash","type":"hash"},
			{"name":"totalSize","type":"uint64"},
			{"name":"chunkCount","type":"uint32"}]},
		{"type":"function","name":"ChunkedInputChunk","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"payloadHash","type":"hash"},
			{"name":"chunkIndex","type":"uint32"},
			{"name":"chunkHash","type":"hash"},
			{"name":"chunkData","type":"bytes"}]},
		{"type":"function","name":"ChunkedInputFinalize","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"payloadHash","type":"hash"}]},
		{"type":"function","name":"CallL2","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"targetContract","type":"hash"},
			{"name":"plasmaLimit","type":"uint64"},
			{"name":"payload","type":"bytes"}]},
		{"type":"function","name":"BuyStorage","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"contractId","type":"hash"},
			{"name":"bytes","type":"uint64"}]},

		{"type":"variable","name":"domainRecord","inputs":[
			{"name":"domainClass","type":"uint8"},
			{"name":"runtimeKind","type":"uint8"},
			{"name":"stfSpecHash","type":"hash"},
			{"name":"genesisStateRoot","type":"hash"},
			{"name":"runtimeConfig","type":"bytes"},
			{"name":"inputSource","type":"uint8"},
			{"name":"execProfile","type":"uint8"},
			{"name":"foreignProfile","type":"uint8"},
			{"name":"profileConfig","type":"bytes"},
			{"name":"chainBinding","type":"bytes"},
			{"name":"proposerPolicy","type":"uint8"},
			{"name":"finalityModel","type":"uint8"},
			{"name":"status","type":"uint8"},
			{"name":"backlogSinceHeight","type":"uint64"},
			{"name":"activationHeight","type":"uint64"}
		]},

		{"type":"variable","name":"batchEntry","inputs":[
			{"name":"protocolVersion","type":"uint16"},
			{"name":"firstInputSeq","type":"uint64"},
			{"name":"lastInputSeq","type":"uint64"},
			{"name":"preStateRoot","type":"hash"},
			{"name":"postStateRoot","type":"hash"},
			{"name":"receiptRoot","type":"hash"},
			{"name":"outboxRoot","type":"hash"},
			{"name":"daHash","type":"hash"},
			{"name":"daMode","type":"uint8"},
			{"name":"executorPillar","type":"string"},
			{"name":"submittedAtHeight","type":"uint64"},
			{"name":"finalizeAtHeight","type":"uint64"},
			{"name":"assetFlowSummary","type":"bytes"},
			{"name":"feeTotal","type":"uint256"},
			{"name":"proofData","type":"bytes"},
			{"name":"state","type":"uint8"}
		]},

		{"type":"variable","name":"inputSequenceCursor","inputs":[
			{"name":"consumedInputCount","type":"uint64"},
			{"name":"nextBatchId","type":"uint64"}
		]},

		{"type":"variable","name":"domainInputCounter","inputs":[
			{"name":"count","type":"uint64"}
		]},

		{"type":"variable","name":"domainInputOrdinal","inputs":[
			{"name":"globalInputIndex","type":"uint64"},
			{"name":"sourceAccountBlockHash","type":"hash"},
			{"name":"inputChainValueAfter","type":"hash"}
		]},

		{"type":"variable","name":"inputChainHead","inputs":[
			{"name":"value","type":"hash"}
		]},

		{"type":"variable","name":"receivedInputCounter","inputs":[
			{"name":"count","type":"uint64"}
		]},

		{"type":"variable","name":"cumulativeDepositTotal","inputs":[
			{"name":"cumulativeDeposited","type":"uint256"},
			{"name":"cumulativeCredited","type":"uint256"}
		]},

		{"type":"variable","name":"conservationCounters","inputs":[
			{"name":"totalDeposited","type":"uint256"},
			{"name":"pendingWithdrawalReserve","type":"uint256"},
			{"name":"totalReleased","type":"uint256"}
		]},

		{"type":"variable","name":"releaseQueueEntry","inputs":[
			{"name":"recipient","type":"address"},
			{"name":"assetId","type":"hash"},
			{"name":"amount","type":"uint256"},
			{"name":"outboxId","type":"hash"}
		]},

		{"type":"variable","name":"releaseQueueMeta","inputs":[
			{"name":"head","type":"uint64"},
			{"name":"tail","type":"uint64"}
		]},

		{"type":"variable","name":"releaseRateLimit","inputs":[
			{"name":"height","type":"uint64"}
		]},

		{"type":"variable","name":"batchWithdrawalTotal","inputs":[
			{"name":"contractAmount","type":"uint256"},
			{"name":"refundAmount","type":"uint256"}
		]},

		{"type":"variable","name":"chunkedInputRecord","inputs":[
			{"name":"targetContract","type":"hash"},
			{"name":"plasmaLimit","type":"uint64"},
			{"name":"totalSize","type":"uint64"},
			{"name":"chunkCount","type":"uint32"},
			{"name":"startHeight","type":"uint64"},
			{"name":"receivedCount","type":"uint32"}
		]},

		{"type":"variable","name":"chunkedInputChunk","inputs":[
			{"name":"chunkHash","type":"hash"}
		]},

		{"type":"variable","name":"chunkedInputStartQueueEntry","inputs":[
			{"name":"domainId","type":"uint32"},
			{"name":"caller","type":"address"},
			{"name":"payloadHash","type":"hash"},
			{"name":"startHeight","type":"uint64"}
		]},

		{"type":"variable","name":"chunkedInputStartQueueMeta","inputs":[
			{"name":"head","type":"uint64"},
			{"name":"tail","type":"uint64"}
		]},

		{"type":"variable","name":"executorSetMember","inputs":[
			{"name":"pillarName","type":"string"},
			{"name":"executorAddress","type":"address"},
			{"name":"registrationHeight","type":"uint64"},
			{"name":"status","type":"uint8"},
			{"name":"timedOut","type":"bool"},
			{"name":"timedOutEpoch","type":"uint64"}
		]},

		{"type":"variable","name":"peripheryConfig","inputs":[
			{"name":"znnPerByteOfPayload","type":"uint256"},
			{"name":"znnPerByteOfState","type":"uint256"},
			{"name":"fallbackDelay","type":"uint64"}
		]},

		{"type":"variable","name":"pendingFee","inputs":[
			{"name":"pillarName","type":"string"},
			{"name":"amount","type":"uint256"}
		]},

		{"type":"variable","name":"feeEpoch","inputs":[
			{"name":"finalityHeight","type":"uint64"}
		]},

		{"type":"variable","name":"feeCounters","inputs":[
			{"name":"totalFeesCollected","type":"uint256"},
			{"name":"totalFeesBurned","type":"uint256"},
			{"name":"totalFeesCredited","type":"uint256"},
			{"name":"totalRewardsCollected","type":"uint256"},
			{"name":"totalFeesAccrued","type":"uint256"}
		]},

		{"type":"variable","name":"domainConfig","inputs":[
			{"name":"withdrawalDelay","type":"uint64"},
			{"name":"runtimeUpgradeDelay","type":"uint64"}
		]},

		{"type":"variable","name":"assetConfig","inputs":[
			{"name":"maxBatchWithdrawal","type":"uint256"}
		]},

		{"type":"variable","name":"approvedDAModeSet","inputs":[
			{"name":"modes","type":"bytes"}
		]},

		{"type":"variable","name":"domainCounter","inputs":[
			{"name":"lastDomainId","type":"uint32"}
		]},

		{"type":"variable","name":"pauseState","inputs":[
			{"name":"submitPaused","type":"bool"},
			{"name":"relayPaused","type":"bool"},
			{"name":"submitHeight","type":"uint64"},
			{"name":"relayHeight","type":"uint64"}
		]},

		{"type":"variable","name":"settlementChallenge","inputs":[
			{"name":"scope","type":"string"},
			{"name":"paramsHash","type":"hash"},
			{"name":"startHeight","type":"uint64"},
			{"name":"delay","type":"uint64"}
		]},

		{"type":"variable","name":"assetRegistryEntry","inputs":[
			{"name":"custodyMode","type":"uint8"},
			{"name":"foreignChainId","type":"bytes"},
			{"name":"foreignAssetRef","type":"bytes"},
			{"name":"decimalsPolicy","type":"bytes"},
			{"name":"provenForeignLocks","type":"uint256"},
			{"name":"mintedSupply","type":"uint256"},
			{"name":"burnedSupply","type":"uint256"},
			{"name":"authorizedForeignRelease","type":"uint256"}
		]},

		{"type":"variable","name":"messageState","inputs":[
			{"name":"timeout","type":"uint64"},
			{"name":"ackPolicy","type":"uint8"},
			{"name":"state","type":"uint8"}
		]},

		{"type":"variable","name":"validityKeyRegistryEntry","inputs":[
			{"name":"reserved","type":"bytes"}
		]}
	]`

	SettlementUpdateMethodName             = "Update"
	SettlementReleaseWithdrawalsMethodName = "ReleaseWithdrawals"
	SettlementCollectRewardMethodName      = "CollectReward"

	SettlementRegisterExecutorMethodName   = "RegisterExecutor"
	SettlementSetPeripheryConfigMethodName = "SetPeripheryConfig"

	SettlementRegisterDomainMethodName     = "RegisterDomain"
	SettlementSetDomainConfigMethodName    = "SetDomainConfig"
	SettlementSetAssetConfigMethodName     = "SetAssetConfig"
	SettlementSetApprovedDAModesMethodName = "SetApprovedDAModes"
	SettlementDepositMethodName            = "Deposit"
	SettlementSubmitBatchMethodName        = "SubmitBatch"
	SettlementRelayMessageMethodName       = "RelayMessage"

	SettlementPauseMethodName  = "Pause"
	SettlementCallL2MethodName = "CallL2"

	SettlementChunkedInputStartMethodName    = "ChunkedInputStart"
	SettlementChunkedInputChunkMethodName    = "ChunkedInputChunk"
	SettlementChunkedInputFinalizeMethodName = "ChunkedInputFinalize"

	SettlementBuyStorageMethodName = "BuyStorage"

	DomainRecordVariableName                = "domainRecord"
	BatchEntryVariableName                  = "batchEntry"
	InputSequenceCursorVariableName         = "inputSequenceCursor"
	receivedInputCounterVariableName        = "receivedInputCounter"
	DomainInputCounterVariableName          = "domainInputCounter"
	DomainInputOrdinalVariableName          = "domainInputOrdinal"
	InputChainHeadVariableName              = "inputChainHead"
	cumulativeDepositTotalVariableName      = "cumulativeDepositTotal"
	conservationCountersVariableName        = "conservationCounters"
	releaseQueueEntryVariableName           = "releaseQueueEntry"
	ReleaseQueueMetaVariableName            = "releaseQueueMeta"
	releaseRateLimitVariableName            = "releaseRateLimit"
	batchWithdrawalTotalVariableName        = "batchWithdrawalTotal"
	chunkedInputRecordVariableName          = "chunkedInputRecord"
	chunkedInputChunkVariableName           = "chunkedInputChunk"
	chunkedInputStartQueueEntryVariableName = "chunkedInputStartQueueEntry"
	chunkedInputStartQueueMetaVariableName  = "chunkedInputStartQueueMeta"
	ExecutorSetMemberVariableName           = "executorSetMember"
	peripheryConfigVariableName             = "peripheryConfig"
	pendingFeeVariableName                  = "pendingFee"
	feeEpochVariableName                    = "feeEpoch"
	feeCountersVariableName                 = "feeCounters"
	domainConfigVariableName                = "domainConfig"
	AssetConfigVariableName                 = "assetConfig"
	approvedDAModeSetVariableName           = "approvedDAModeSet"
	domainCounterVariableName               = "domainCounter"
	PauseStateVariableName                  = "pauseState"
	settlementChallengeVariableName         = "settlementChallenge"
	assetRegistryEntryVariableName          = "assetRegistryEntry"
	messageStateVariableName                = "messageState"
	validityKeyRegistryEntryVariableName    = "validityKeyRegistryEntry"
)

// DomainRecord.domainClass
const (
	DomainClassExecution uint8 = iota
	DomainClassBridge
	DomainClassMessaging
)

// DomainRecord.runtimeKind
const (
	RuntimeKindWASM uint8 = iota
	RuntimeKindEVM
)

// RuntimeConfig.storageFees
const (
	StorageFeesSettlementQuota uint8 = iota
	StorageFeesRuntime
)

// DomainRecord.inputSource
const (
	InputSourceL1Native uint8 = iota
	InputSourceL1Relayed
)

// DomainRecord.execProfile
const (
	ExecProfileAttestation uint8 = 0
	ExecProfileZkValidity  uint8 = 2
)

// DomainRecord.foreignProfile
const (
	ForeignProfileNone uint8 = iota
	ForeignProfileCommittee
	ForeignProfileLightClient
	ForeignProfileZkConsensus
)

// DomainRecord.proposerPolicy
const (
	ProposerPolicySingle     uint8 = 0
	ProposerPolicyRoundRobin uint8 = 3
)

// DomainRecord.finalityModel
const (
	FinalityModelDelay         uint8 = 0
	FinalityModelProofVerified uint8 = 2
)

// DomainRecord.status
const (
	DomainStatusActive uint8 = iota
	DomainStatusPaused
)

// BatchEntry.daMode
const (
	DAModeBestEffort uint8 = 0
)

// BatchEntry.state. The stored value is the acceptance state, which SubmitBatch
// writes. BatchEntry.IsFinalized(height) is the authority on finality.
const (
	BatchStateSubmitted uint8 = iota
)

// ExecutorSetMember.status
const (
	ExecutorStatusActive uint8 = iota
)

// Pause scopes
const (
	PauseScopeSubmit uint8 = iota // halts SubmitBatch and input admission
	PauseScopeRelay               // halts RelayMessage registration and ReleaseWithdrawals release; halts fee settlement and CollectReward only when global
)

var (
	ABISettlement = abi.JSONToABIContract(strings.NewReader(jsonSettlement))

	// Settlement contract storage key-prefix table. Storage is namespaced to
	// SettlementContract, so prefixes only need uniqueness within this contract.
	// The reused common accessors (GetLastUpdate, RewardDeposit) occupy 129/128.
	_                                 = byte(0)      // reserve 0x00
	domainRecordPrefix                = []byte{0x01} // DomainRecord, key: domainId (u32 BE)
	batchEntryPrefix                  = []byte{0x02} // batch entry, key: domainId ‖ batchId (u64 BE)
	inputSequenceCursorPrefix         = []byte{0x03} // per-domain input cursor, key: domainId
	receivedInputCounterKey           = []byte{0x04} // global received-input counter, singleton
	rotationChangedHeightKey          = []byte{0x05} // height of the last change to the proposer rotation, singleton
	cumulativeDepositTotalPrefix      = []byte{0x06} // key: domainId ‖ assetId (32B)
	conservationCountersPrefix        = []byte{0x07} // key: domainId ‖ assetId (32B)
	releaseQueueEntryPrefix           = []byte{0x08} // key: domainId ‖ registrationIndex (u64 BE)
	releaseQueueMetaPrefix            = []byte{0x09} // key: domainId
	chunkedInputRecordPrefix          = []byte{0x0A} // key: domainId ‖ caller (20B) ‖ payloadHash (32B)
	processedOutboxPrefix             = []byte{0x0B} // key: outboxId (32B)
	executorSetMemberPrefix           = []byte{0x0C} // ExecutorSetMember, key: hash(pillarName)
	peripheryConfigKey                = []byte{0x0D} // PeripheryConfig, singleton
	assetRegistryPrefix               = []byte{0x0E} // reserved, key: domainId ‖ assetId (32B)
	messageStatePrefix                = []byte{0x0F} // reserved, key: outboxId (32B)
	validityKeyRegistryPrefix         = []byte{0x11} // reserved, key: verifyingKeyId (32B)
	globalPauseStateKey               = []byte{0x12} // PauseState, singleton
	domainPauseStatePrefix            = []byte{0x13} // PauseState, key: domainId (u32 BE)
	domainConfigPrefix                = []byte{0x15} // DomainConfig, key: domainId (u32 BE)
	assetConfigPrefix                 = []byte{0x16} // AssetConfig, key: domainId ‖ assetId (32B)
	approvedDAModeSetPrefix           = []byte{0x17} // ApprovedDAModeSet, key: domainId (u32 BE)
	domainCounterKey                  = []byte{0x18} // last assigned domainId, singleton
	pendingFeePrefix                  = []byte{0x19} // key: epoch (u64 BE) ‖ hash(pillarName)
	feeEpochPrefix                    = []byte{0x1A} // pending-epoch queue, key: epoch (u64 BE)
	feeCountersKey                    = []byte{0x1B} // FeeCounters, singleton
	chunkedInputChunkPrefix           = []byte{0x1C} // key: domainId ‖ caller (20B) ‖ payloadHash (32B) ‖ startHeight (u64 BE) ‖ chunkIndex (u32 BE)
	chunkedInputStartQueueEntryPrefix = []byte{0x1D} // key: queueIndex (u64 BE)
	chunkedInputStartQueueMetaKey     = []byte{0x1E} // ChunkedInputStartQueueMeta, singleton
	domainInputCounterPrefix          = []byte{0x1F} // key: domainId (u32 BE)
	domainInputOrdinalPrefix          = []byte{0x20} // key: domainId ‖ ordinal (u64 BE)
	releaseRateLimitPrefix            = []byte{0x21} // key: domainId (u32 BE)
	batchWithdrawalTotalPrefix        = []byte{0x22} // key: domainId ‖ batchId (u64 BE) ‖ assetId (32B)
	inputChainHeadPrefix              = []byte{0x23} // InputChainHead, key: domainId (u32 BE)
	settlementChallengePrefix         = []byte{0x24} // SettlementChallenge, key: SHA3-256(scope)
	peakMaxOutboxPrefix               = []byte{0x25} // highest max_outbox_per_execution held, key: domainId (u32 BE)
	lastInputMomentumPrefix           = []byte{0x26} // momentum height and ordinal of the last admitted input, key: domainId (u32 BE)

	errNonCanonicalValue = errors.New("non-canonical settlement value")
)

// unpackVariable decodes data as the named Settlement variable into v.
// It rejects data that packing the decoded values does not reproduce
// byte for byte: trailing bytes, non-zero padding, and offsets other
// than the canonical ones.
func unpackVariable(v interface{}, name string, data []byte) error {
	variable, ok := ABISettlement.Variables[name]
	if !ok {
		return errors.Errorf("unknown settlement variable %v", name)
	}
	values, err := variable.Inputs.UnpackValues(data)
	if err != nil {
		return err
	}
	repacked, err := variable.Inputs.Pack(values...)
	if err != nil {
		return err
	}
	if !bytes.Equal(repacked, data) {
		return errNonCanonicalValue
	}
	return ABISettlement.UnpackVariable(v, name, data)
}

// checkU256 returns constants.ErrSettlementValueOutOfRange unless
// every value is non-nil, non-negative and below 2^256. The ABI packer
// stores a wider value reduced modulo 2^256, so the check must run
// before packing.
func checkU256(values ...*big.Int) error {
	for _, value := range values {
		if value == nil || value.Sign() < 0 || value.BitLen() > 256 {
			return constants.ErrSettlementValueOutOfRange
		}
	}
	return nil
}

func uint32ToBytesBE(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}
func bytesBEToUint32(b []byte) uint32 {
	return binary.BigEndian.Uint32(b)
}
func uint64ToBytesBE(v uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, v)
	return b
}
func bytesBEToUint64(b []byte) uint64 {
	return binary.BigEndian.Uint64(b)
}

// ============================================================================
// DomainRecord
// ============================================================================

type DomainRecordKey struct {
	DomainId uint32
}

func (k *DomainRecordKey) Key() []byte {
	return common.JoinBytes(domainRecordPrefix, uint32ToBytesBE(k.DomainId))
}

type DomainRecord struct {
	DomainRecordKey
	DomainClass      uint8
	RuntimeKind      uint8
	StfSpecHash      types.Hash
	GenesisStateRoot types.Hash
	RuntimeConfig    []byte
	InputSource      uint8
	ExecProfile      uint8
	ForeignProfile   uint8
	ProfileConfig    []byte
	ChainBinding     []byte
	ProposerPolicy   uint8
	FinalityModel    uint8
	Status           uint8
	// BacklogSinceHeight is the height of the domain's oldest unbatched
	// input, or 0 when none is waiting.
	BacklogSinceHeight uint64
	// ActivationHeight is the height at which the domain last became
	// able to admit input.
	ActivationHeight uint64
}

func (d *DomainRecord) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		DomainRecordVariableName,
		d.DomainClass,
		d.RuntimeKind,
		d.StfSpecHash,
		d.GenesisStateRoot,
		d.RuntimeConfig,
		d.InputSource,
		d.ExecProfile,
		d.ForeignProfile,
		d.ProfileConfig,
		d.ChainBinding,
		d.ProposerPolicy,
		d.FinalityModel,
		d.Status,
		d.BacklogSinceHeight,
		d.ActivationHeight,
	)
	if err != nil {
		return err
	}
	return context.Put(d.Key(), data)
}

// ComputeStfSpecHash returns the derived stfSpecHash: SHA3-256 over
// runtimeKind, genesisStateRoot, runtimeConfig, domainClass,
// inputSource, execProfile, foreignProfile, profileConfig and
// chainBinding, each byte string prefixed by its u32 length.
func (d *DomainRecord) ComputeStfSpecHash() types.Hash {
	return types.BytesToHashPanic(crypto.Hash(
		[]byte{d.RuntimeKind},
		d.GenesisStateRoot.Bytes(),
		common.Uint32ToBytes(uint32(len(d.RuntimeConfig))), d.RuntimeConfig,
		[]byte{d.DomainClass, d.InputSource, d.ExecProfile, d.ForeignProfile},
		common.Uint32ToBytes(uint32(len(d.ProfileConfig))), d.ProfileConfig,
		common.Uint32ToBytes(uint32(len(d.ChainBinding))), d.ChainBinding,
	))
}

// runtimeConfigVersion is the only runtime_config_version Settlement
// accepts.
const runtimeConfigVersion uint16 = 1

const runtimeConfigV1Size = 40

// RuntimeConfig is a domain's runtimeConfig: the bounds of its runtime's
// input and output envelope and its storage-fee layer.
type RuntimeConfig struct {
	MaxCallPayload        uint32
	MaxInputGas           uint64
	MaxReturnData         uint32
	MaxExecutionResult    uint32
	MaxStateValueSize     uint32
	MaxEventsPerExecution uint16
	MaxEventDataSize      uint32
	MaxTopicsPerEvent     uint8
	MaxOutboxPerExecution uint16
	MaxChunkedPayload     uint32
	StorageFees           uint8
}

// DecodeRuntimeConfig decodes a version-1 RuntimeConfig. It returns
// constants.ErrForbiddenParam when len(b) != 40 or the version is not
// runtimeConfigVersion. It checks no bound.
func DecodeRuntimeConfig(b []byte) (*RuntimeConfig, error) {
	if len(b) != runtimeConfigV1Size || binary.BigEndian.Uint16(b[0:2]) != runtimeConfigVersion {
		return nil, constants.ErrForbiddenParam
	}
	return &RuntimeConfig{
		MaxCallPayload:        binary.BigEndian.Uint32(b[2:6]),
		MaxInputGas:           binary.BigEndian.Uint64(b[6:14]),
		MaxReturnData:         binary.BigEndian.Uint32(b[14:18]),
		MaxExecutionResult:    binary.BigEndian.Uint32(b[18:22]),
		MaxStateValueSize:     binary.BigEndian.Uint32(b[22:26]),
		MaxEventsPerExecution: binary.BigEndian.Uint16(b[26:28]),
		MaxEventDataSize:      binary.BigEndian.Uint32(b[28:32]),
		MaxTopicsPerEvent:     b[32],
		MaxOutboxPerExecution: binary.BigEndian.Uint16(b[33:35]),
		MaxChunkedPayload:     binary.BigEndian.Uint32(b[35:39]),
		StorageFees:           b[39],
	}, nil
}

// Encode returns the canonical version-1 encoding of c.
func (c *RuntimeConfig) Encode() []byte {
	b := make([]byte, runtimeConfigV1Size)
	binary.BigEndian.PutUint16(b[0:2], runtimeConfigVersion)
	binary.BigEndian.PutUint32(b[2:6], c.MaxCallPayload)
	binary.BigEndian.PutUint64(b[6:14], c.MaxInputGas)
	binary.BigEndian.PutUint32(b[14:18], c.MaxReturnData)
	binary.BigEndian.PutUint32(b[18:22], c.MaxExecutionResult)
	binary.BigEndian.PutUint32(b[22:26], c.MaxStateValueSize)
	binary.BigEndian.PutUint16(b[26:28], c.MaxEventsPerExecution)
	binary.BigEndian.PutUint32(b[28:32], c.MaxEventDataSize)
	b[32] = c.MaxTopicsPerEvent
	binary.BigEndian.PutUint16(b[33:35], c.MaxOutboxPerExecution)
	binary.BigEndian.PutUint32(b[35:39], c.MaxChunkedPayload)
	b[39] = c.StorageFees
	return b
}

func (d *DomainRecord) Delete(context db.DB) error {
	return context.Delete(d.Key())
}

func isDomainRecordKey(key []byte) bool {
	return len(key) == 5 && key[0] == domainRecordPrefix[0]
}
func unmarshalDomainRecordKey(key []byte) (uint32, error) {
	if !isDomainRecordKey(key) {
		return 0, errors.Errorf("invalid key! Not domain record key")
	}
	return bytesBEToUint32(key[1:5]), nil
}
func parseDomainRecord(key, data []byte) (*DomainRecord, error) {
	if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	}
	record := new(DomainRecord)
	if err := unpackVariable(record, DomainRecordVariableName, data); err != nil {
		return nil, err
	}
	domainId, err := unmarshalDomainRecordKey(key)
	if err != nil {
		return nil, err
	}
	record.DomainId = domainId
	return record, nil
}
func GetDomainRecord(context db.DB, domainId uint32) (*DomainRecord, error) {
	key := (&DomainRecordKey{DomainId: domainId}).Key()
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else {
		return parseDomainRecord(key, data)
	}
}

// ============================================================================
// Batch entry
// ============================================================================

type BatchEntryKey struct {
	DomainId uint32
	BatchId  uint64
}

func (k *BatchEntryKey) Key() []byte {
	return common.JoinBytes(batchEntryPrefix, uint32ToBytesBE(k.DomainId), uint64ToBytesBE(k.BatchId))
}

type BatchEntry struct {
	BatchEntryKey
	ProtocolVersion   uint16
	FirstInputSeq     uint64
	LastInputSeq      uint64
	PreStateRoot      types.Hash
	PostStateRoot     types.Hash
	ReceiptRoot       types.Hash
	OutboxRoot        types.Hash
	DaHash            types.Hash
	DaMode            uint8
	ExecutorPillar    string
	SubmittedAtHeight uint64
	FinalizeAtHeight  uint64
	AssetFlowSummary  []byte
	FeeTotal          *big.Int // the commitment's feeTotal as submitted; the accrued amount may be lower
	ProofData         []byte
	// State is the acceptance state; IsFinalized(height) is authoritative.
	State uint8
}

// IsFinalized reports whether the batch is FINALIZED at height.
func (b *BatchEntry) IsFinalized(height uint64) bool {
	return height >= b.FinalizeAtHeight
}

func (b *BatchEntry) Save(context db.DB) error {
	feeTotal := b.FeeTotal
	if feeTotal == nil {
		feeTotal = new(big.Int)
	}
	if err := checkU256(feeTotal); err != nil {
		return err
	}
	data, err := ABISettlement.PackVariable(
		BatchEntryVariableName,
		b.ProtocolVersion,
		b.FirstInputSeq,
		b.LastInputSeq,
		b.PreStateRoot,
		b.PostStateRoot,
		b.ReceiptRoot,
		b.OutboxRoot,
		b.DaHash,
		b.DaMode,
		b.ExecutorPillar,
		b.SubmittedAtHeight,
		b.FinalizeAtHeight,
		b.AssetFlowSummary,
		feeTotal,
		b.ProofData,
		b.State,
	)
	if err != nil {
		return err
	}
	return context.Put(b.Key(), data)
}
func (b *BatchEntry) Delete(context db.DB) error {
	return context.Delete(b.Key())
}

func isBatchEntryKey(key []byte) bool {
	return len(key) == 13 && key[0] == batchEntryPrefix[0]
}
func unmarshalBatchEntryKey(key []byte) (uint32, uint64, error) {
	if !isBatchEntryKey(key) {
		return 0, 0, errors.Errorf("invalid key! Not batch entry key")
	}
	domainId := bytesBEToUint32(key[1:5])
	batchId := bytesBEToUint64(key[5:13])
	return domainId, batchId, nil
}
func parseBatchEntry(key, data []byte) (*BatchEntry, error) {
	if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	}
	entry := new(BatchEntry)
	if err := unpackVariable(entry, BatchEntryVariableName, data); err != nil {
		return nil, err
	}
	domainId, batchId, err := unmarshalBatchEntryKey(key)
	if err != nil {
		return nil, err
	}
	entry.DomainId = domainId
	entry.BatchId = batchId
	return entry, nil
}
func GetBatchEntry(context db.DB, domainId uint32, batchId uint64) (*BatchEntry, error) {
	key := (&BatchEntryKey{DomainId: domainId, BatchId: batchId}).Key()
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else {
		return parseBatchEntry(key, data)
	}
}

// ============================================================================
// Input-sequence cursor (per domain)
// ============================================================================

// InputSequenceCursor reads as all zero when absent; NextBatchId == 0
// means the domain has no accepted batch.
type InputSequenceCursor struct {
	DomainId           uint32
	ConsumedInputCount uint64 // domain ordinal of the earliest unconsumed input
	NextBatchId        uint64 // batchId the next accepted batch must carry
}

func InputSequenceCursorKey(domainId uint32) []byte {
	return common.JoinBytes(inputSequenceCursorPrefix, uint32ToBytesBE(domainId))
}
func (c *InputSequenceCursor) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		InputSequenceCursorVariableName,
		c.ConsumedInputCount,
		c.NextBatchId,
	)
	if err != nil {
		return err
	}
	return context.Put(InputSequenceCursorKey(c.DomainId), data)
}
func GetInputSequenceCursor(context db.DB, domainId uint32) (*InputSequenceCursor, error) {
	key := InputSequenceCursorKey(domainId)
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return &InputSequenceCursor{DomainId: domainId}, nil
	} else {
		cursor := new(InputSequenceCursor)
		if err := unpackVariable(cursor, InputSequenceCursorVariableName, data); err != nil {
			return nil, err
		}
		cursor.DomainId = domainId
		return cursor, nil
	}
}

// ============================================================================
// Per-domain input counter and ordinal index
// ============================================================================

type DomainInputCounter struct {
	DomainId uint32
	Count    uint64
}

func DomainInputCounterKey(domainId uint32) []byte {
	return common.JoinBytes(domainInputCounterPrefix, uint32ToBytesBE(domainId))
}
func (c *DomainInputCounter) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		DomainInputCounterVariableName,
		c.Count,
	)
	if err != nil {
		return err
	}
	return context.Put(DomainInputCounterKey(c.DomainId), data)
}
func GetDomainInputCounter(context db.DB, domainId uint32) (*DomainInputCounter, error) {
	if data, err := context.Get(DomainInputCounterKey(domainId)); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return &DomainInputCounter{DomainId: domainId}, nil
	} else {
		counter := new(DomainInputCounter)
		if err := unpackVariable(counter, DomainInputCounterVariableName, data); err != nil {
			return nil, err
		}
		counter.DomainId = domainId
		return counter, nil
	}
}

// DomainInputOrdinal is the per-input record: the global input index,
// the hash of the send Settlement accepted, and the domain's input
// chain value after the input. SubmitBatch deletes it when a batch
// consumes the input.
type DomainInputOrdinal struct {
	DomainId               uint32
	Ordinal                uint64
	GlobalInputIndex       uint64
	SourceAccountBlockHash types.Hash
	InputChainValueAfter   types.Hash
}

func DomainInputOrdinalKey(domainId uint32, ordinal uint64) []byte {
	return common.JoinBytes(domainInputOrdinalPrefix, uint32ToBytesBE(domainId), uint64ToBytesBE(ordinal))
}
func (o *DomainInputOrdinal) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		DomainInputOrdinalVariableName,
		o.GlobalInputIndex,
		o.SourceAccountBlockHash,
		o.InputChainValueAfter,
	)
	if err != nil {
		return err
	}
	return context.Put(DomainInputOrdinalKey(o.DomainId, o.Ordinal), data)
}
func (o *DomainInputOrdinal) Delete(context db.DB) error {
	return context.Delete(DomainInputOrdinalKey(o.DomainId, o.Ordinal))
}
func GetDomainInputOrdinal(context db.DB, domainId uint32, ordinal uint64) (*DomainInputOrdinal, error) {
	o := &DomainInputOrdinal{DomainId: domainId, Ordinal: ordinal}
	if data, err := context.Get(DomainInputOrdinalKey(o.DomainId, o.Ordinal)); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	} else if err := unpackVariable(o, DomainInputOrdinalVariableName, data); err != nil {
		return nil, err
	}
	return o, nil
}

// InputChainHead is a domain's current input chain value; the zero
// hash before its first input.
type InputChainHead struct {
	DomainId uint32
	Value    types.Hash
}

func InputChainHeadKey(domainId uint32) []byte {
	return common.JoinBytes(inputChainHeadPrefix, uint32ToBytesBE(domainId))
}
func (h *InputChainHead) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		InputChainHeadVariableName,
		h.Value,
	)
	if err != nil {
		return err
	}
	return context.Put(InputChainHeadKey(h.DomainId), data)
}

// GetInputChainHead returns a zero Value when no head is stored.
func GetInputChainHead(context db.DB, domainId uint32) (*InputChainHead, error) {
	if data, err := context.Get(InputChainHeadKey(domainId)); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return &InputChainHead{DomainId: domainId}, nil
	} else {
		head := new(InputChainHead)
		if err := unpackVariable(head, InputChainHeadVariableName, data); err != nil {
			return nil, err
		}
		head.DomainId = domainId
		return head, nil
	}
}

// ============================================================================
// Global received-input counter (singleton)
// ============================================================================

type ReceivedInputCounter struct {
	Count uint64
}

func (c *ReceivedInputCounter) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		receivedInputCounterVariableName,
		c.Count,
	)
	if err != nil {
		return err
	}
	return context.Put(receivedInputCounterKey, data)
}
func GetReceivedInputCounter(context db.DB) (*ReceivedInputCounter, error) {
	if data, err := context.Get(receivedInputCounterKey); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return &ReceivedInputCounter{Count: 0}, nil
	} else {
		counter := new(ReceivedInputCounter)
		if err := unpackVariable(counter, receivedInputCounterVariableName, data); err != nil {
			return nil, err
		}
		return counter, nil
	}
}

// ============================================================================
// Cumulative deposit total (per domain, asset)
// ============================================================================

func getCumulativeDepositTotalKey(domainId uint32, assetId types.Hash) []byte {
	return common.JoinBytes(cumulativeDepositTotalPrefix, uint32ToBytesBE(domainId), assetId.Bytes())
}

type CumulativeDepositTotal struct {
	DomainId            uint32
	AssetId             types.Hash
	CumulativeDeposited *big.Int
	CumulativeCredited  *big.Int // depositCredit of the domain's accepted batches; never above CumulativeDeposited
}

func (c *CumulativeDepositTotal) Save(context db.DB) error {
	if err := checkU256(c.CumulativeDeposited, c.CumulativeCredited); err != nil {
		return err
	}
	data, err := ABISettlement.PackVariable(
		cumulativeDepositTotalVariableName,
		c.CumulativeDeposited,
		c.CumulativeCredited,
	)
	if err != nil {
		return err
	}
	return context.Put(getCumulativeDepositTotalKey(c.DomainId, c.AssetId), data)
}
func GetCumulativeDepositTotal(context db.DB, domainId uint32, assetId types.Hash) (*CumulativeDepositTotal, error) {
	key := getCumulativeDepositTotalKey(domainId, assetId)
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return &CumulativeDepositTotal{DomainId: domainId, AssetId: assetId, CumulativeDeposited: big.NewInt(0), CumulativeCredited: big.NewInt(0)}, nil
	} else {
		total := new(CumulativeDepositTotal)
		if err := unpackVariable(total, cumulativeDepositTotalVariableName, data); err != nil {
			return nil, err
		}
		total.DomainId = domainId
		total.AssetId = assetId
		return total, nil
	}
}

// ============================================================================
// Conservation counters (per domain, asset)
// ============================================================================

// AssetIdFromZTS returns the canonical AssetID of zts: 22 zero bytes, then
// the 10 ZTS bytes in native order.
func AssetIdFromZTS(zts types.ZenonTokenStandard) types.Hash {
	var id types.Hash
	copy(id[22:], zts[:])
	return id
}

// ZTSFromAssetId returns the ZTS held in id[22:32]. It returns
// constants.ErrForbiddenParam when any byte of id[0:22] is non-zero, which
// rejects an asset id that carries a ZTS at the wrong offset.
func ZTSFromAssetId(id types.Hash) (types.ZenonTokenStandard, error) {
	var zts types.ZenonTokenStandard
	for _, b := range id[0:22] {
		if b != 0 {
			return zts, constants.ErrForbiddenParam
		}
	}
	copy(zts[:], id[22:])
	return zts, nil
}

func getConservationCountersKey(domainId uint32, assetId types.Hash) []byte {
	return common.JoinBytes(conservationCountersPrefix, uint32ToBytesBE(domainId), assetId.Bytes())
}

type ConservationCounters struct {
	DomainId                 uint32
	AssetId                  types.Hash
	TotalDeposited           *big.Int
	PendingWithdrawalReserve *big.Int
	TotalReleased            *big.Int
}

func (c *ConservationCounters) Save(context db.DB) error {
	if err := checkU256(c.TotalDeposited, c.PendingWithdrawalReserve, c.TotalReleased); err != nil {
		return err
	}
	data, err := ABISettlement.PackVariable(
		conservationCountersVariableName,
		c.TotalDeposited,
		c.PendingWithdrawalReserve,
		c.TotalReleased,
	)
	if err != nil {
		return err
	}
	return context.Put(getConservationCountersKey(c.DomainId, c.AssetId), data)
}
func GetConservationCounters(context db.DB, domainId uint32, assetId types.Hash) (*ConservationCounters, error) {
	key := getConservationCountersKey(domainId, assetId)
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return &ConservationCounters{
			DomainId:                 domainId,
			AssetId:                  assetId,
			TotalDeposited:           big.NewInt(0),
			PendingWithdrawalReserve: big.NewInt(0),
			TotalReleased:            big.NewInt(0),
		}, nil
	} else {
		counters := new(ConservationCounters)
		if err := unpackVariable(counters, conservationCountersVariableName, data); err != nil {
			return nil, err
		}
		counters.DomainId = domainId
		counters.AssetId = assetId
		return counters, nil
	}
}

// ============================================================================
// Withdrawal release queue (per domain FIFO): entries + head/tail meta
// ============================================================================

type ReleaseQueueEntryKey struct {
	DomainId          uint32
	RegistrationIndex uint64
}

func (k *ReleaseQueueEntryKey) Key() []byte {
	return common.JoinBytes(releaseQueueEntryPrefix, uint32ToBytesBE(k.DomainId), uint64ToBytesBE(k.RegistrationIndex))
}

type ReleaseQueueEntry struct {
	ReleaseQueueEntryKey
	Recipient types.Address
	AssetId   types.Hash
	Amount    *big.Int
	OutboxId  types.Hash
}

func (e *ReleaseQueueEntry) Save(context db.DB) error {
	if err := checkU256(e.Amount); err != nil {
		return err
	}
	data, err := ABISettlement.PackVariable(
		releaseQueueEntryVariableName,
		e.Recipient,
		e.AssetId,
		e.Amount,
		e.OutboxId,
	)
	if err != nil {
		return err
	}
	return context.Put(e.Key(), data)
}
func (e *ReleaseQueueEntry) Delete(context db.DB) error {
	return context.Delete(e.Key())
}
func parseReleaseQueueEntry(data []byte) (*ReleaseQueueEntry, error) {
	if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	}
	entry := new(ReleaseQueueEntry)
	if err := unpackVariable(entry, releaseQueueEntryVariableName, data); err != nil {
		return nil, err
	}
	return entry, nil
}
func GetReleaseQueueEntry(context db.DB, domainId uint32, registrationIndex uint64) (*ReleaseQueueEntry, error) {
	key := (&ReleaseQueueEntryKey{DomainId: domainId, RegistrationIndex: registrationIndex}).Key()
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else {
		entry, err := parseReleaseQueueEntry(data)
		if err != nil {
			return nil, err
		}
		entry.DomainId = domainId
		entry.RegistrationIndex = registrationIndex
		return entry, nil
	}
}

func ReleaseQueueMetaKey(domainId uint32) []byte {
	return common.JoinBytes(releaseQueueMetaPrefix, uint32ToBytesBE(domainId))
}

type ReleaseQueueMeta struct {
	DomainId uint32
	Head     uint64
	Tail     uint64
}

func (m *ReleaseQueueMeta) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		ReleaseQueueMetaVariableName,
		m.Head,
		m.Tail,
	)
	if err != nil {
		return err
	}
	return context.Put(ReleaseQueueMetaKey(m.DomainId), data)
}
func GetReleaseQueueMeta(context db.DB, domainId uint32) (*ReleaseQueueMeta, error) {
	key := ReleaseQueueMetaKey(domainId)
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return &ReleaseQueueMeta{DomainId: domainId, Head: 0, Tail: 0}, nil
	} else {
		meta := new(ReleaseQueueMeta)
		if err := unpackVariable(meta, ReleaseQueueMetaVariableName, data); err != nil {
			return nil, err
		}
		meta.DomainId = domainId
		return meta, nil
	}
}

// EnqueueRelease appends entry to the tail of the domain's release queue and
// advances the tail cursor. It is a thin storage helper; it performs no
// conservation or release logic.
func EnqueueRelease(context db.DB, domainId uint32, entry *ReleaseQueueEntry) error {
	meta, err := GetReleaseQueueMeta(context, domainId)
	if err != nil {
		return err
	}
	entry.DomainId = domainId
	entry.RegistrationIndex = meta.Tail
	if err := entry.Save(context); err != nil {
		return err
	}
	meta.Tail++
	return meta.Save(context)
}

// PeekRelease returns the entry at the head of the domain's release queue
// without removing it. Returns constants.ErrDataNonExistent when the queue is
// empty.
func PeekRelease(context db.DB, domainId uint32) (*ReleaseQueueEntry, error) {
	meta, err := GetReleaseQueueMeta(context, domainId)
	if err != nil {
		return nil, err
	}
	if meta.Head >= meta.Tail {
		return nil, constants.ErrDataNonExistent
	}
	return GetReleaseQueueEntry(context, domainId, meta.Head)
}

// DequeueRelease removes and returns the entry at the head of the domain's
// release queue, advancing the head cursor. Returns constants.ErrDataNonExistent
// when the queue is empty.
func DequeueRelease(context db.DB, domainId uint32) (*ReleaseQueueEntry, error) {
	entry, err := PeekRelease(context, domainId)
	if err != nil {
		return nil, err
	}
	if err := entry.Delete(context); err != nil {
		return nil, err
	}
	meta, err := GetReleaseQueueMeta(context, domainId)
	if err != nil {
		return nil, err
	}
	meta.Head++
	if err := meta.Save(context); err != nil {
		return nil, err
	}
	return entry, nil
}

// ============================================================================
// Release rate limit and per-batch withdrawal totals
// ============================================================================

// ReleaseRateLimit holds the height of the domain's last accepted
// ReleaseWithdrawals. Height 0 means the domain has none.
type ReleaseRateLimit struct {
	DomainId uint32
	Height   uint64
}

func getReleaseRateLimitKey(domainId uint32) []byte {
	return common.JoinBytes(releaseRateLimitPrefix, uint32ToBytesBE(domainId))
}

func (r *ReleaseRateLimit) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(releaseRateLimitVariableName, r.Height)
	if err != nil {
		return err
	}
	return context.Put(getReleaseRateLimitKey(r.DomainId), data)
}
func GetReleaseRateLimit(context db.DB, domainId uint32) (*ReleaseRateLimit, error) {
	data, err := context.Get(getReleaseRateLimitKey(domainId))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return &ReleaseRateLimit{DomainId: domainId}, nil
	}
	limit := new(ReleaseRateLimit)
	if err := unpackVariable(limit, releaseRateLimitVariableName, data); err != nil {
		return nil, err
	}
	limit.DomainId = domainId
	return limit, nil
}

// BatchWithdrawalTotal holds a batch's relayed withdrawals and burns of
// one asset: the contract total covers contract-emitted withdrawals and
// burns, and the refund total covers runtime-emitted refunds.
type BatchWithdrawalTotal struct {
	DomainId       uint32
	BatchId        uint64
	AssetId        types.Hash
	ContractAmount *big.Int
	RefundAmount   *big.Int
}

func getBatchWithdrawalTotalKey(domainId uint32, batchId uint64, assetId types.Hash) []byte {
	return common.JoinBytes(batchWithdrawalTotalPrefix, uint32ToBytesBE(domainId), uint64ToBytesBE(batchId), assetId.Bytes())
}

func (t *BatchWithdrawalTotal) Save(context db.DB) error {
	if err := checkU256(t.ContractAmount, t.RefundAmount); err != nil {
		return err
	}
	data, err := ABISettlement.PackVariable(
		batchWithdrawalTotalVariableName,
		t.ContractAmount,
		t.RefundAmount,
	)
	if err != nil {
		return err
	}
	return context.Put(getBatchWithdrawalTotalKey(t.DomainId, t.BatchId, t.AssetId), data)
}
func GetBatchWithdrawalTotal(context db.DB, domainId uint32, batchId uint64, assetId types.Hash) (*BatchWithdrawalTotal, error) {
	data, err := context.Get(getBatchWithdrawalTotalKey(domainId, batchId, assetId))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return &BatchWithdrawalTotal{
			DomainId:       domainId,
			BatchId:        batchId,
			AssetId:        assetId,
			ContractAmount: big.NewInt(0),
			RefundAmount:   big.NewInt(0),
		}, nil
	}
	total := new(BatchWithdrawalTotal)
	if err := unpackVariable(total, batchWithdrawalTotalVariableName, data); err != nil {
		return nil, err
	}
	total.DomainId = domainId
	total.BatchId = batchId
	total.AssetId = assetId
	return total, nil
}

// ============================================================================
// Chunked-input record
// ============================================================================

type ChunkedInputRecordKey struct {
	DomainId    uint32
	Caller      types.Address
	PayloadHash types.Hash
}

func (k *ChunkedInputRecordKey) Key() []byte {
	return common.JoinBytes(chunkedInputRecordPrefix, uint32ToBytesBE(k.DomainId), k.Caller.Bytes(), k.PayloadHash.Bytes())
}

type ChunkedInputRecord struct {
	ChunkedInputRecordKey
	TargetContract types.Hash
	PlasmaLimit    uint64
	TotalSize      uint64
	ChunkCount     uint32
	StartHeight    uint64
	// ReceivedCount is the number of chunk entries stored for this attempt.
	ReceivedCount uint32
}

func (r *ChunkedInputRecord) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		chunkedInputRecordVariableName,
		r.TargetContract,
		r.PlasmaLimit,
		r.TotalSize,
		r.ChunkCount,
		r.StartHeight,
		r.ReceivedCount,
	)
	if err != nil {
		return err
	}
	return context.Put(r.Key(), data)
}
func (r *ChunkedInputRecord) Delete(context db.DB) error {
	return context.Delete(r.Key())
}

// input_kind of each admitted input method.
const (
	InputKindCallL2               uint8 = 0
	InputKindDeposit              uint8 = 1
	InputKindBuyStorage           uint8 = 7
	InputKindChunkedInputFinalize uint8 = 8
)

// InputRecord is what Settlement folds into a domain's input hash chain
// for each admitted input.
type InputRecord struct {
	InputEncoding        []byte // the input's canonical encoding
	GlobalInputIndex     uint64 // the input's global input index
	MomentumInputOrdinal uint32 // earlier inputs of the domain with this MomentumHeight
	MomentumHeight       uint64 // of the momentum that confirmed the send
	MomentumTime         uint64 // its TimestampUnix
	MomentumHash         types.Hash
	L1Sender             types.Address // the send's Address
	UsedPlasma           uint64        // the send's TotalPlasma
	Fee                  *big.Int      // the layer-one fee paid; nil is zero
	RuntimeConfigHash    types.Hash    // SHA3-256 of the domain's runtimeConfig at the receive
}

// Encode returns len(InputEncoding) (u32 BE) ‖ InputEncoding ‖
// GlobalInputIndex (u64 BE) ‖ MomentumInputOrdinal (u32 BE) ‖
// MomentumHeight (u64 BE) ‖ MomentumTime (u64 BE) ‖ MomentumHash ‖
// L1Sender (20 bytes) ‖ UsedPlasma (u64 BE) ‖ Fee (u256 BE) ‖
// RuntimeConfigHash.
func (r *InputRecord) Encode() []byte {
	return common.JoinBytes(
		uint32ToBytesBE(uint32(len(r.InputEncoding))),
		r.InputEncoding,
		uint64ToBytesBE(r.GlobalInputIndex),
		uint32ToBytesBE(r.MomentumInputOrdinal),
		uint64ToBytesBE(r.MomentumHeight),
		uint64ToBytesBE(r.MomentumTime),
		r.MomentumHash.Bytes(),
		r.L1Sender.Bytes(),
		uint64ToBytesBE(r.UsedPlasma),
		common.BigIntToBytes(r.Fee),
		r.RuntimeConfigHash.Bytes(),
	)
}

// NextInputChainValue returns SHA3-256(prev ‖ record.Encode()).
func NextInputChainValue(prev types.Hash, record *InputRecord) types.Hash {
	return types.BytesToHashPanic(crypto.Hash(prev.Bytes(), record.Encode()))
}

// InputEncoding returns the canonical input encoding of the
// ChunkedInputFinalize input that consumes r: input_kind, the finalize
// send's hash, then target_contract, plasma_limit (u64 BE),
// payload_hash and total_size (u64 BE) copied from r, then chunksHash.
func (r *ChunkedInputRecord) InputEncoding(sourceAccountBlockHash, chunksHash types.Hash) []byte {
	return common.JoinBytes(
		[]byte{InputKindChunkedInputFinalize},
		sourceAccountBlockHash.Bytes(),
		r.TargetContract.Bytes(),
		uint64ToBytesBE(r.PlasmaLimit),
		r.PayloadHash.Bytes(),
		uint64ToBytesBE(r.TotalSize),
		chunksHash.Bytes(),
	)
}

// ChunksHash returns SHA3-256 of the chunk hashes stored for r's
// attempt, chunk 0 to ChunkCount-1 in index order. It returns the read
// error of the first missing entry.
func (r *ChunkedInputRecord) ChunksHash(context db.DB) (types.Hash, error) {
	hashes := make([]byte, 0, int(r.ChunkCount)*types.HashSize)
	for i := uint32(0); i < r.ChunkCount; i++ {
		chunk, err := GetChunkedInputChunk(context, ChunkedInputChunkKey{r.ChunkedInputRecordKey, r.StartHeight, i})
		if err != nil {
			return types.ZeroHash, err
		}
		hashes = append(hashes, chunk.ChunkHash.Bytes()...)
	}
	return types.BytesToHashPanic(crypto.Hash(hashes)), nil
}
func isChunkedInputRecordKey(key []byte) bool {
	return len(key) == 57 && key[0] == chunkedInputRecordPrefix[0]
}
func unmarshalChunkedInputRecordKey(key []byte) (uint32, types.Address, types.Hash, error) {
	if !isChunkedInputRecordKey(key) {
		return 0, types.Address{}, types.ZeroHash, errors.Errorf("invalid key! Not chunked-input record key")
	}
	domainId := bytesBEToUint32(key[1:5])
	caller, err := types.BytesToAddress(key[5 : 5+types.AddressSize])
	if err != nil {
		return 0, types.Address{}, types.ZeroHash, err
	}
	payloadHash, err := types.BytesToHash(key[5+types.AddressSize : 5+types.AddressSize+types.HashSize])
	if err != nil {
		return 0, types.Address{}, types.ZeroHash, err
	}
	return domainId, caller, payloadHash, nil
}
func parseChunkedInputRecord(key, data []byte) (*ChunkedInputRecord, error) {
	if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	}
	record := new(ChunkedInputRecord)
	if err := unpackVariable(record, chunkedInputRecordVariableName, data); err != nil {
		return nil, err
	}
	domainId, caller, payloadHash, err := unmarshalChunkedInputRecordKey(key)
	if err != nil {
		return nil, err
	}
	record.DomainId = domainId
	record.Caller = caller
	record.PayloadHash = payloadHash
	return record, nil
}
func GetChunkedInputRecord(context db.DB, domainId uint32, caller types.Address, payloadHash types.Hash) (*ChunkedInputRecord, error) {
	key := (&ChunkedInputRecordKey{DomainId: domainId, Caller: caller, PayloadHash: payloadHash}).Key()
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else {
		return parseChunkedInputRecord(key, data)
	}
}

// GetChunkedInputRecordsByCallerPage returns the records of caller in
// domainId at positions [first, first+limit) of ascending payloadHash
// order, and the number of records. It decodes only the records it
// returns.
func GetChunkedInputRecordsByCallerPage(context db.DB, domainId uint32, caller types.Address, first, limit uint64) ([]*ChunkedInputRecord, uint64, error) {
	iterator := context.NewIterator(common.JoinBytes(chunkedInputRecordPrefix, uint32ToBytesBE(domainId), caller.Bytes()))
	defer iterator.Release()
	list := make([]*ChunkedInputRecord, 0)
	count := uint64(0)
	for iterator.Next() {
		if len(iterator.Value()) == 0 {
			continue
		}
		if count >= first && count-first < limit {
			record, err := parseChunkedInputRecord(iterator.Key(), iterator.Value())
			if err != nil {
				return nil, 0, err
			}
			list = append(list, record)
		}
		count++
	}
	if iterator.Error() != nil {
		return nil, 0, iterator.Error()
	}
	return list, count, nil
}

// ============================================================================
// Chunked-input chunk entries (one per received chunk of an attempt)
// ============================================================================

type ChunkedInputChunkKey struct {
	ChunkedInputRecordKey
	StartHeight uint64
	ChunkIndex  uint32
}

func (k *ChunkedInputChunkKey) Key() []byte {
	return common.JoinBytes(chunkedInputChunkPrefix, uint32ToBytesBE(k.DomainId), k.Caller.Bytes(), k.PayloadHash.Bytes(), uint64ToBytesBE(k.StartHeight), uint32ToBytesBE(k.ChunkIndex))
}

type ChunkedInputChunk struct {
	ChunkedInputChunkKey
	ChunkHash types.Hash
}

func (c *ChunkedInputChunk) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(chunkedInputChunkVariableName, c.ChunkHash)
	if err != nil {
		return err
	}
	return context.Put(c.Key(), data)
}

// GetChunkedInputChunk returns constants.ErrDataNonExistent when the
// entry is absent.
func GetChunkedInputChunk(context db.DB, key ChunkedInputChunkKey) (*ChunkedInputChunk, error) {
	data, err := context.Get(key.Key())
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	}
	chunk := new(ChunkedInputChunk)
	if err := unpackVariable(chunk, chunkedInputChunkVariableName, data); err != nil {
		return nil, err
	}
	chunk.ChunkedInputChunkKey = key
	return chunk, nil
}

// DeleteChunkedInputChunks deletes every chunk entry of the attempt
// (record, startHeight). It collects the keys first and deletes after
// the iterator is released.
func DeleteChunkedInputChunks(context db.DB, record ChunkedInputRecordKey, startHeight uint64) error {
	prefix := common.JoinBytes(chunkedInputChunkPrefix, uint32ToBytesBE(record.DomainId), record.Caller.Bytes(), record.PayloadHash.Bytes(), uint64ToBytesBE(startHeight))
	iterator := context.NewIterator(prefix)
	keys := make([][]byte, 0)
	for iterator.Next() {
		if len(iterator.Value()) == 0 {
			continue
		}
		keys = append(keys, append([]byte(nil), iterator.Key()...))
	}
	err := iterator.Error()
	iterator.Release()
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := context.Delete(key); err != nil {
			return err
		}
	}
	return nil
}

// ============================================================================
// Chunked-input start queue (global FIFO of started attempts): entries
// + head/tail meta
// ============================================================================

type ChunkedInputStartQueueEntry struct {
	Index       uint64 // queue position, from the key, not in the ABI value
	DomainId    uint32
	Caller      types.Address
	PayloadHash types.Hash
	StartHeight uint64
}

func (e *ChunkedInputStartQueueEntry) key() []byte {
	return common.JoinBytes(chunkedInputStartQueueEntryPrefix, uint64ToBytesBE(e.Index))
}
func (e *ChunkedInputStartQueueEntry) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		chunkedInputStartQueueEntryVariableName,
		e.DomainId,
		e.Caller,
		e.PayloadHash,
		e.StartHeight,
	)
	if err != nil {
		return err
	}
	return context.Put(e.key(), data)
}
func (e *ChunkedInputStartQueueEntry) Delete(context db.DB) error {
	return context.Delete(e.key())
}
func getChunkedInputStartQueueEntry(context db.DB, index uint64) (*ChunkedInputStartQueueEntry, error) {
	key := common.JoinBytes(chunkedInputStartQueueEntryPrefix, uint64ToBytesBE(index))
	data, err := context.Get(key)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	}
	entry := new(ChunkedInputStartQueueEntry)
	if err := unpackVariable(entry, chunkedInputStartQueueEntryVariableName, data); err != nil {
		return nil, err
	}
	entry.Index = index
	return entry, nil
}

type ChunkedInputStartQueueMeta struct {
	Head uint64
	Tail uint64
}

func (m *ChunkedInputStartQueueMeta) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		chunkedInputStartQueueMetaVariableName,
		m.Head,
		m.Tail,
	)
	if err != nil {
		return err
	}
	return context.Put(chunkedInputStartQueueMetaKey, data)
}

// GetChunkedInputStartQueueMeta returns {0, 0} when no meta is stored.
func GetChunkedInputStartQueueMeta(context db.DB) (*ChunkedInputStartQueueMeta, error) {
	data, err := context.Get(chunkedInputStartQueueMetaKey)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return &ChunkedInputStartQueueMeta{}, nil
	}
	meta := new(ChunkedInputStartQueueMeta)
	if err := unpackVariable(meta, chunkedInputStartQueueMetaVariableName, data); err != nil {
		return nil, err
	}
	return meta, nil
}

// EnqueueChunkedInputStart appends entry to the tail of the start queue and
// advances the tail cursor.
func EnqueueChunkedInputStart(context db.DB, entry *ChunkedInputStartQueueEntry) error {
	meta, err := GetChunkedInputStartQueueMeta(context)
	if err != nil {
		return err
	}
	entry.Index = meta.Tail
	if err := entry.Save(context); err != nil {
		return err
	}
	meta.Tail++
	return meta.Save(context)
}

// PeekChunkedInputStart returns the entry at the head of the start
// queue without removing it. It reads the meta and then the head entry
// only, and never iterates the entry prefix. Returns
// constants.ErrDataNonExistent when the queue is empty.
func PeekChunkedInputStart(context db.DB) (*ChunkedInputStartQueueEntry, error) {
	meta, err := GetChunkedInputStartQueueMeta(context)
	if err != nil {
		return nil, err
	}
	if meta.Head >= meta.Tail {
		return nil, constants.ErrDataNonExistent
	}
	return getChunkedInputStartQueueEntry(context, meta.Head)
}

// DequeueChunkedInputStart removes and returns the entry at the head of
// the start queue, advancing the head cursor. Returns
// constants.ErrDataNonExistent when the queue is empty.
func DequeueChunkedInputStart(context db.DB) (*ChunkedInputStartQueueEntry, error) {
	entry, err := PeekChunkedInputStart(context)
	if err != nil {
		return nil, err
	}
	if err := entry.Delete(context); err != nil {
		return nil, err
	}
	meta, err := GetChunkedInputStartQueueMeta(context)
	if err != nil {
		return nil, err
	}
	meta.Head++
	if err := meta.Save(context); err != nil {
		return nil, err
	}
	return entry, nil
}

// ============================================================================
// processedOutbox membership set
// ============================================================================

func ProcessedOutboxKey(outboxId types.Hash) []byte {
	return common.JoinBytes(processedOutboxPrefix, outboxId.Bytes())
}

// SetProcessedOutbox records outboxId as processed.
func SetProcessedOutbox(context db.DB, outboxId types.Hash) error {
	return context.Put(ProcessedOutboxKey(outboxId), []byte{1})
}

// IsOutboxProcessed reports whether outboxId has already been recorded as
// processed.
func IsOutboxProcessed(context db.DB, outboxId types.Hash) (bool, error) {
	return context.Has(ProcessedOutboxKey(outboxId))
}

// ============================================================================
// Executor set, periphery config, fee accounting
// ============================================================================

func ExecutorSetMemberKey(pillarName string) []byte {
	return common.JoinBytes(executorSetMemberPrefix, types.NewHash([]byte(pillarName)).Bytes())
}

type ExecutorSetMember struct {
	PillarName         string
	ExecutorAddress    types.Address
	RegistrationHeight uint64
	Status             uint8
	TimedOut           bool
	TimedOutEpoch      uint64
}

// IsTimedOut reports whether m is marked timed-out at epoch: marked at
// epoch M, it stays marked through epoch M+1.
func (m *ExecutorSetMember) IsTimedOut(epoch uint64) bool {
	return m.TimedOut && epoch <= m.TimedOutEpoch+1
}

func (m *ExecutorSetMember) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		ExecutorSetMemberVariableName,
		m.PillarName,
		m.ExecutorAddress,
		m.RegistrationHeight,
		m.Status,
		m.TimedOut,
		m.TimedOutEpoch,
	)
	if err != nil {
		return err
	}
	return context.Put(ExecutorSetMemberKey(m.PillarName), data)
}
func (m *ExecutorSetMember) Delete(context db.DB) error {
	return context.Delete(ExecutorSetMemberKey(m.PillarName))
}

// GetExecutorSet returns every stored executor-set member.
func GetExecutorSet(context db.DB) ([]*ExecutorSetMember, error) {
	iterator := context.NewIterator(executorSetMemberPrefix)
	defer iterator.Release()
	list := make([]*ExecutorSetMember, 0)
	for iterator.Next() {
		if len(iterator.Value()) == 0 {
			continue
		}
		member := new(ExecutorSetMember)
		if err := unpackVariable(member, ExecutorSetMemberVariableName, iterator.Value()); err != nil {
			return nil, err
		}
		list = append(list, member)
	}
	if iterator.Error() != nil {
		return nil, iterator.Error()
	}
	return list, nil
}

type PeripheryConfig struct {
	ZnnPerByteOfPayload *big.Int
	ZnnPerByteOfState   *big.Int
	FallbackDelay       uint64
}

func (c *PeripheryConfig) Save(context db.DB) error {
	if err := checkU256(c.ZnnPerByteOfPayload, c.ZnnPerByteOfState); err != nil {
		return err
	}
	data, err := ABISettlement.PackVariable(
		peripheryConfigVariableName,
		c.ZnnPerByteOfPayload,
		c.ZnnPerByteOfState,
		c.FallbackDelay,
	)
	if err != nil {
		return err
	}
	return context.Put(peripheryConfigKey, data)
}

// GetPeripheryConfig returns ErrDataNonExistent when the config is unset.
func GetPeripheryConfig(context db.DB) (*PeripheryConfig, error) {
	if data, err := context.Get(peripheryConfigKey); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	} else {
		config := new(PeripheryConfig)
		if err := unpackVariable(config, peripheryConfigVariableName, data); err != nil {
			return nil, err
		}
		return config, nil
	}
}

func getPendingFeeKey(epoch uint64, pillarName string) []byte {
	return common.JoinBytes(pendingFeePrefix, uint64ToBytesBE(epoch), types.NewHash([]byte(pillarName)).Bytes())
}

type PendingFee struct {
	Epoch      uint64
	PillarName string
	Amount     *big.Int
}

func (p *PendingFee) Save(context db.DB) error {
	if err := checkU256(p.Amount); err != nil {
		return err
	}
	data, err := ABISettlement.PackVariable(
		pendingFeeVariableName,
		p.PillarName,
		p.Amount,
	)
	if err != nil {
		return err
	}
	return context.Put(getPendingFeeKey(p.Epoch, p.PillarName), data)
}
func (p *PendingFee) Delete(context db.DB) error {
	return context.Delete(getPendingFeeKey(p.Epoch, p.PillarName))
}

func parsePendingFee(key, data []byte) (*PendingFee, error) {
	if len(key) != 41 {
		return nil, errors.Errorf("invalid key! Not pending fee key")
	}
	fee := new(PendingFee)
	if err := unpackVariable(fee, pendingFeeVariableName, data); err != nil {
		return nil, err
	}
	fee.Epoch = bytesBEToUint64(key[1:9])
	return fee, nil
}

// GetPendingFee returns a zero Amount when no record exists.
func GetPendingFee(context db.DB, epoch uint64, pillarName string) (*PendingFee, error) {
	key := getPendingFeeKey(epoch, pillarName)
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return &PendingFee{Epoch: epoch, PillarName: pillarName, Amount: new(big.Int)}, nil
	} else {
		return parsePendingFee(key, data)
	}
}

// GetPendingFeesForEpoch returns every pending fee record of one epoch.
func GetPendingFeesForEpoch(context db.DB, epoch uint64) ([]*PendingFee, error) {
	iterator := context.NewIterator(common.JoinBytes(pendingFeePrefix, uint64ToBytesBE(epoch)))
	defer iterator.Release()
	list := make([]*PendingFee, 0)
	for iterator.Next() {
		if len(iterator.Value()) == 0 {
			continue
		}
		fee, err := parsePendingFee(iterator.Key(), iterator.Value())
		if err != nil {
			return nil, err
		}
		list = append(list, fee)
	}
	if iterator.Error() != nil {
		return nil, iterator.Error()
	}
	return list, nil
}

func getFeeEpochKey(epoch uint64) []byte {
	return common.JoinBytes(feeEpochPrefix, uint64ToBytesBE(epoch))
}

type FeeEpoch struct {
	Epoch          uint64
	FinalityHeight uint64
}

func (e *FeeEpoch) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		feeEpochVariableName,
		e.FinalityHeight,
	)
	if err != nil {
		return err
	}
	return context.Put(getFeeEpochKey(e.Epoch), data)
}
func (e *FeeEpoch) Delete(context db.DB) error {
	return context.Delete(getFeeEpochKey(e.Epoch))
}

func parseFeeEpoch(key, data []byte) (*FeeEpoch, error) {
	if len(key) != 9 {
		return nil, errors.Errorf("invalid key! Not fee epoch key")
	}
	epoch := new(FeeEpoch)
	if err := unpackVariable(epoch, feeEpochVariableName, data); err != nil {
		return nil, err
	}
	epoch.Epoch = bytesBEToUint64(key[1:9])
	return epoch, nil
}

// GetFeeEpoch returns ErrDataNonExistent when the epoch is not queued.
func GetFeeEpoch(context db.DB, epoch uint64) (*FeeEpoch, error) {
	key := getFeeEpochKey(epoch)
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	} else {
		return parseFeeEpoch(key, data)
	}
}

// GetFeeEpochQueueHead returns the lowest queued epoch, or
// ErrDataNonExistent when the queue is empty. Big-endian keys iterate in
// ascending epoch order. Entries deleted inside a VM snapshot remain as
// empty values and are skipped.
func GetFeeEpochQueueHead(context db.DB) (*FeeEpoch, error) {
	iterator := context.NewIterator(feeEpochPrefix)
	defer iterator.Release()
	for iterator.Next() {
		if len(iterator.Value()) == 0 {
			continue
		}
		return parseFeeEpoch(iterator.Key(), iterator.Value())
	}
	if iterator.Error() != nil {
		return nil, iterator.Error()
	}
	return nil, constants.ErrDataNonExistent
}

type FeeCounters struct {
	TotalFeesCollected    *big.Int
	TotalFeesBurned       *big.Int
	TotalFeesCredited     *big.Int
	TotalRewardsCollected *big.Int
	TotalFeesAccrued      *big.Int // fees added to pending amounts; never above TotalFeesCollected
}

func (c *FeeCounters) Save(context db.DB) error {
	if err := checkU256(c.TotalFeesCollected, c.TotalFeesBurned, c.TotalFeesCredited, c.TotalRewardsCollected, c.TotalFeesAccrued); err != nil {
		return err
	}
	data, err := ABISettlement.PackVariable(
		feeCountersVariableName,
		c.TotalFeesCollected,
		c.TotalFeesBurned,
		c.TotalFeesCredited,
		c.TotalRewardsCollected,
		c.TotalFeesAccrued,
	)
	if err != nil {
		return err
	}
	return context.Put(feeCountersKey, data)
}

// GetFeeCounters returns all-zero counters when none are stored.
func GetFeeCounters(context db.DB) (*FeeCounters, error) {
	if data, err := context.Get(feeCountersKey); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return &FeeCounters{
			TotalFeesCollected:    new(big.Int),
			TotalFeesBurned:       new(big.Int),
			TotalFeesCredited:     new(big.Int),
			TotalRewardsCollected: new(big.Int),
			TotalFeesAccrued:      new(big.Int),
		}, nil
	} else {
		counters := new(FeeCounters)
		if err := unpackVariable(counters, feeCountersVariableName, data); err != nil {
			return nil, err
		}
		return counters, nil
	}
}

// ============================================================================
// Domain config, asset config, approved DA modes, domain counter
// ============================================================================

type DomainConfig struct {
	DomainId            uint32
	WithdrawalDelay     uint64
	RuntimeUpgradeDelay uint64
}

func getDomainConfigKey(domainId uint32) []byte {
	return common.JoinBytes(domainConfigPrefix, uint32ToBytesBE(domainId))
}
func (c *DomainConfig) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		domainConfigVariableName,
		c.WithdrawalDelay,
		c.RuntimeUpgradeDelay,
	)
	if err != nil {
		return err
	}
	return context.Put(getDomainConfigKey(c.DomainId), data)
}
func GetDomainConfig(context db.DB, domainId uint32) (*DomainConfig, error) {
	if data, err := context.Get(getDomainConfigKey(domainId)); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	} else {
		config := new(DomainConfig)
		if err := unpackVariable(config, domainConfigVariableName, data); err != nil {
			return nil, err
		}
		config.DomainId = domainId
		return config, nil
	}
}

type AssetConfig struct {
	DomainId           uint32
	AssetId            types.Hash
	MaxBatchWithdrawal *big.Int
}

func AssetConfigKey(domainId uint32, assetId types.Hash) []byte {
	return common.JoinBytes(assetConfigPrefix, uint32ToBytesBE(domainId), assetId.Bytes())
}
func (c *AssetConfig) Save(context db.DB) error {
	if err := checkU256(c.MaxBatchWithdrawal); err != nil {
		return err
	}
	data, err := ABISettlement.PackVariable(
		AssetConfigVariableName,
		c.MaxBatchWithdrawal,
	)
	if err != nil {
		return err
	}
	return context.Put(AssetConfigKey(c.DomainId, c.AssetId), data)
}
func GetAssetConfig(context db.DB, domainId uint32, assetId types.Hash) (*AssetConfig, error) {
	if data, err := context.Get(AssetConfigKey(domainId, assetId)); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	} else {
		config := new(AssetConfig)
		if err := unpackVariable(config, AssetConfigVariableName, data); err != nil {
			return nil, err
		}
		config.DomainId = domainId
		config.AssetId = assetId
		return config, nil
	}
}

// ApprovedDAModeSet holds one byte per approved DAMode.
type ApprovedDAModeSet struct {
	DomainId uint32
	Modes    []byte
}

func getApprovedDAModeSetKey(domainId uint32) []byte {
	return common.JoinBytes(approvedDAModeSetPrefix, uint32ToBytesBE(domainId))
}
func (s *ApprovedDAModeSet) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		approvedDAModeSetVariableName,
		s.Modes,
	)
	if err != nil {
		return err
	}
	return context.Put(getApprovedDAModeSetKey(s.DomainId), data)
}
func GetApprovedDAModeSet(context db.DB, domainId uint32) (*ApprovedDAModeSet, error) {
	if data, err := context.Get(getApprovedDAModeSetKey(domainId)); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return &ApprovedDAModeSet{DomainId: domainId}, nil
	} else {
		set := new(ApprovedDAModeSet)
		if err := unpackVariable(set, approvedDAModeSetVariableName, data); err != nil {
			return nil, err
		}
		set.DomainId = domainId
		return set, nil
	}
}

type domainCounter struct {
	LastDomainId uint32
}

// GetLastDomainId returns the last assigned domainId, or 0 when no domain
// is registered.
func GetLastDomainId(context db.DB) (uint32, error) {
	if data, err := context.Get(domainCounterKey); err != nil {
		return 0, err
	} else if len(data) == 0 {
		return 0, nil
	} else {
		counter := new(domainCounter)
		if err := unpackVariable(counter, domainCounterVariableName, data); err != nil {
			return 0, err
		}
		return counter.LastDomainId, nil
	}
}
func SetLastDomainId(context db.DB, domainId uint32) error {
	data, err := ABISettlement.PackVariable(domainCounterVariableName, domainId)
	if err != nil {
		return err
	}
	return context.Put(domainCounterKey, data)
}

// GetRotationChangedHeight returns the height of the last write that
// changed the set of members eligible as primary, or 0 when none was
// written.
func GetRotationChangedHeight(context db.DB) (uint64, error) {
	data, err := context.Get(rotationChangedHeightKey)
	if err != nil {
		return 0, err
	}
	if len(data) == 0 {
		return 0, nil
	}
	if len(data) != 8 {
		return 0, errors.Errorf("invalid rotation changed height length %d", len(data))
	}
	return binary.BigEndian.Uint64(data), nil
}

// SetRotationChangedHeight stores the height of a write that changed the
// set of members eligible as primary.
func SetRotationChangedHeight(context db.DB, height uint64) error {
	return context.Put(rotationChangedHeightKey, uint64ToBytesBE(height))
}

func getPeakMaxOutboxKey(domainId uint32) []byte {
	return common.JoinBytes(peakMaxOutboxPrefix, uint32ToBytesBE(domainId))
}

// GetPeakMaxOutboxPerExecution returns the highest
// max_outbox_per_execution domainId's runtimeConfig has held. It
// returns constants.ErrDataNonExistent when none is stored and an
// error when the stored value is not exactly 2 bytes.
func GetPeakMaxOutboxPerExecution(context db.DB, domainId uint32) (uint16, error) {
	data, err := context.Get(getPeakMaxOutboxKey(domainId))
	if err != nil {
		return 0, err
	}
	if len(data) == 0 {
		return 0, constants.ErrDataNonExistent
	}
	if len(data) != 2 {
		return 0, errors.Errorf("invalid peak max outbox length %d", len(data))
	}
	return binary.BigEndian.Uint16(data), nil
}

// RaisePeakMaxOutboxPerExecution stores max(stored, value) as 2 bytes
// big-endian.
func RaisePeakMaxOutboxPerExecution(context db.DB, domainId uint32, value uint16) error {
	peak, err := GetPeakMaxOutboxPerExecution(context, domainId)
	if err != nil && err != constants.ErrDataNonExistent {
		return err
	}
	if err == nil && peak >= value {
		return nil
	}
	return context.Put(getPeakMaxOutboxKey(domainId), binary.BigEndian.AppendUint16(nil, value))
}

// LastInputMomentumKey returns the storage key of domainId's last
// admitted input's momentum_height and momentum_input_ordinal.
func LastInputMomentumKey(domainId uint32) []byte {
	return common.JoinBytes(lastInputMomentumPrefix, uint32ToBytesBE(domainId))
}

// GetLastInputMomentum returns the momentum_height and
// momentum_input_ordinal of domainId's last admitted input. It returns
// constants.ErrDataNonExistent when the domain has admitted none and an
// error when the stored value is not exactly 12 bytes.
func GetLastInputMomentum(context db.DB, domainId uint32) (uint64, uint32, error) {
	data, err := context.Get(LastInputMomentumKey(domainId))
	if err != nil {
		return 0, 0, err
	}
	if len(data) == 0 {
		return 0, 0, constants.ErrDataNonExistent
	}
	if len(data) != 12 {
		return 0, 0, errors.Errorf("invalid last input momentum length %d", len(data))
	}
	return binary.BigEndian.Uint64(data[:8]), binary.BigEndian.Uint32(data[8:]), nil
}

// SetLastInputMomentum stores height (u64 BE) ‖ ordinal (u32 BE).
func SetLastInputMomentum(context db.DB, domainId uint32, height uint64, ordinal uint32) error {
	return context.Put(LastInputMomentumKey(domainId), common.JoinBytes(uint64ToBytesBE(height), uint32ToBytesBE(ordinal)))
}

// ============================================================================
// Pause state (global singleton + per-domain)
// ============================================================================

type PauseState struct {
	SubmitPaused bool
	RelayPaused  bool
	// SubmitHeight and RelayHeight are the heights of the scope's last
	// set or lift; 0 when the scope was never set.
	SubmitHeight uint64
	RelayHeight  uint64
}

func (p *PauseState) pack() ([]byte, error) {
	return ABISettlement.PackVariable(
		PauseStateVariableName,
		p.SubmitPaused,
		p.RelayPaused,
		p.SubmitHeight,
		p.RelayHeight,
	)
}

func (p *PauseState) of(scope uint8) (paused bool, height uint64) {
	if scope == PauseScopeSubmit {
		return p.SubmitPaused, p.SubmitHeight
	}
	return p.RelayPaused, p.RelayHeight
}

// InForce reports whether scope is set, not lifted, and
// height < its set height + constants.MaxPauseDuration.
func (p *PauseState) InForce(scope uint8, height uint64) bool {
	paused, set := p.of(scope)
	return paused && height < set+constants.MaxPauseDuration
}

// EndHeight returns the height at which scope's last pause ended or
// ends: set height + MaxPauseDuration while set, the lift height once
// lifted, 0 when never set.
func (p *PauseState) EndHeight(scope uint8) uint64 {
	paused, height := p.of(scope)
	if paused {
		return height + constants.MaxPauseDuration
	}
	return height
}

func (p *PauseState) SaveGlobal(context db.DB) error {
	data, err := p.pack()
	if err != nil {
		return err
	}
	return context.Put(globalPauseStateKey, data)
}
func GetGlobalPauseState(context db.DB) (*PauseState, error) {
	if data, err := context.Get(globalPauseStateKey); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return &PauseState{}, nil
	} else {
		state := new(PauseState)
		if err := unpackVariable(state, PauseStateVariableName, data); err != nil {
			return nil, err
		}
		return state, nil
	}
}

func DomainPauseStateKey(domainId uint32) []byte {
	return common.JoinBytes(domainPauseStatePrefix, uint32ToBytesBE(domainId))
}
func (p *PauseState) SaveDomain(context db.DB, domainId uint32) error {
	data, err := p.pack()
	if err != nil {
		return err
	}
	return context.Put(DomainPauseStateKey(domainId), data)
}
func GetDomainPauseState(context db.DB, domainId uint32) (*PauseState, error) {
	key := DomainPauseStateKey(domainId)
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return &PauseState{}, nil
	} else {
		state := new(PauseState)
		if err := unpackVariable(state, PauseStateVariableName, data); err != nil {
			return nil, err
		}
		return state, nil
	}
}

// DomainPauseState is a stored per-domain pause record with its domainId.
type DomainPauseState struct {
	DomainId uint32
	PauseState
}

// GetDomainPauseStates returns every stored per-domain pause record in
// ascending domainId order.
func GetDomainPauseStates(context db.DB) ([]*DomainPauseState, error) {
	iterator := context.NewIterator(domainPauseStatePrefix)
	defer iterator.Release()
	list := make([]*DomainPauseState, 0)
	for iterator.Next() {
		if len(iterator.Value()) == 0 {
			continue
		}
		if len(iterator.Key()) != 5 {
			return nil, errors.Errorf("invalid key! Not domain pause state key")
		}
		state := new(DomainPauseState)
		if err := unpackVariable(&state.PauseState, PauseStateVariableName, iterator.Value()); err != nil {
			return nil, err
		}
		state.DomainId = bytesBEToUint32(iterator.Key()[1:5])
		list = append(list, state)
	}
	if iterator.Error() != nil {
		return nil, iterator.Error()
	}
	return list, nil
}

func pausedIn(context db.DB, scope uint8, domainId uint32, height uint64) (bool, error) {
	global, err := GetGlobalPauseState(context)
	if err != nil {
		return false, err
	}
	if global.InForce(scope, height) {
		return true, nil
	}
	domain, err := GetDomainPauseState(context, domainId)
	if err != nil {
		return false, err
	}
	return domain.InForce(scope, height), nil
}

// IsSubmitPaused reports whether PAUSE_SUBMIT is in force at height
// globally or for domainId.
func IsSubmitPaused(context db.DB, domainId uint32, height uint64) (bool, error) {
	return pausedIn(context, PauseScopeSubmit, domainId, height)
}

// IsRelayPaused reports whether PAUSE_RELAY is in force at height
// globally or for domainId.
func IsRelayPaused(context db.DB, domainId uint32, height uint64) (bool, error) {
	return pausedIn(context, PauseScopeRelay, domainId, height)
}

// IsRelayPausedGlobally reports whether the global PAUSE_RELAY is in
// force at height.
func IsRelayPausedGlobally(context db.DB, height uint64) (bool, error) {
	global, err := GetGlobalPauseState(context)
	if err != nil {
		return false, err
	}
	return global.InForce(PauseScopeRelay, height), nil
}

// BacklogSince returns record.BacklogSinceHeight, raised to the end
// height of every PAUSE_SUBMIT in global or domain that has ended at
// or before height; 0 when BacklogSinceHeight is 0.
func BacklogSince(record *DomainRecord, global, domain *PauseState, height uint64) uint64 {
	since := record.BacklogSinceHeight
	if since == 0 {
		return 0
	}
	for _, p := range []*PauseState{global, domain} {
		if end := p.EndHeight(PauseScopeSubmit); end != 0 && end <= height {
			since = max(since, end)
		}
	}
	return since
}

// ============================================================================
// Settlement challenge (per scope)
// ============================================================================

// SettlementChallenge is the pending time challenge of one scope. It
// is deleted when the challenge completes.
type SettlementChallenge struct {
	Scope       string
	ParamsHash  types.Hash
	StartHeight uint64
	// Delay is the delay in force when the challenge started.
	Delay uint64
}

func settlementChallengeKey(scope string) []byte {
	return common.JoinBytes(settlementChallengePrefix, crypto.Hash([]byte(scope)))
}

// RegisterDomainParamsHash returns the params hash of a RegisterDomain
// runtime-config challenge: SHA3-256 over domainId (u32 big-endian),
// the candidate stfSpecHash (32 bytes), withdrawalDelay and
// runtimeUpgradeDelay (u64 big-endian each).
func RegisterDomainParamsHash(domainId uint32, stfSpecHash types.Hash, withdrawalDelay, runtimeUpgradeDelay uint64) types.Hash {
	return types.BytesToHashPanic(crypto.Hash(
		common.Uint32ToBytes(domainId),
		stfSpecHash.Bytes(),
		common.Uint64ToBytes(withdrawalDelay),
		common.Uint64ToBytes(runtimeUpgradeDelay),
	))
}

// SetDomainConfigParamsHash returns the params hash of a
// SetDomainConfig challenge: SHA3-256 over domainId (u32 big-endian),
// withdrawalDelay and runtimeUpgradeDelay (u64 big-endian each).
func SetDomainConfigParamsHash(domainId uint32, withdrawalDelay, runtimeUpgradeDelay uint64) types.Hash {
	return types.BytesToHashPanic(crypto.Hash(
		common.Uint32ToBytes(domainId),
		common.Uint64ToBytes(withdrawalDelay),
		common.Uint64ToBytes(runtimeUpgradeDelay),
	))
}

// SetAssetConfigParamsHash returns the params hash of a SetAssetConfig
// challenge: SHA3-256 over domainId (u32 big-endian), assetId (32
// bytes) and maxBatchWithdrawal (big-endian bytes of the integer).
func SetAssetConfigParamsHash(domainId uint32, assetId types.Hash, maxBatchWithdrawal *big.Int) types.Hash {
	return types.BytesToHashPanic(crypto.Hash(
		common.Uint32ToBytes(domainId),
		assetId.Bytes(),
		common.BigIntToBytes(maxBatchWithdrawal),
	))
}

// SetApprovedDAModesParamsHash returns the params hash of a
// SetApprovedDAModes challenge: SHA3-256 over domainId (u32
// big-endian) and the raw modes bytes.
func SetApprovedDAModesParamsHash(domainId uint32, modes []byte) types.Hash {
	return types.BytesToHashPanic(crypto.Hash(common.Uint32ToBytes(domainId), modes))
}

// SetPeripheryConfigParamsHash returns the params hash of a
// SetPeripheryConfig challenge: SHA3-256 over znnPerByteOfPayload and
// znnPerByteOfState (big-endian bytes of each integer) and
// fallbackDelay (u64 big-endian).
func SetPeripheryConfigParamsHash(znnPerByteOfPayload, znnPerByteOfState *big.Int, fallbackDelay uint64) types.Hash {
	return types.BytesToHashPanic(crypto.Hash(
		common.BigIntToBytes(znnPerByteOfPayload),
		common.BigIntToBytes(znnPerByteOfState),
		common.Uint64ToBytes(fallbackDelay),
	))
}

func (c *SettlementChallenge) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		settlementChallengeVariableName,
		c.Scope,
		c.ParamsHash,
		c.StartHeight,
		c.Delay,
	)
	if err != nil {
		return err
	}
	return context.Put(settlementChallengeKey(c.Scope), data)
}

func (c *SettlementChallenge) Delete(context db.DB) error {
	return context.Delete(settlementChallengeKey(c.Scope))
}

func parseSettlementChallenge(data []byte) (*SettlementChallenge, error) {
	c := new(SettlementChallenge)
	if err := unpackVariable(c, settlementChallengeVariableName, data); err != nil {
		return nil, err
	}
	return c, nil
}

// GetSettlementChallenge returns constants.ErrDataNonExistent when
// scope has no stored challenge.
func GetSettlementChallenge(context db.DB, scope string) (*SettlementChallenge, error) {
	data, err := context.Get(settlementChallengeKey(scope))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	}
	return parseSettlementChallenge(data)
}

// GetSettlementChallenges returns every stored challenge in key order.
func GetSettlementChallenges(context db.DB) ([]*SettlementChallenge, error) {
	iterator := context.NewIterator(settlementChallengePrefix)
	defer iterator.Release()
	list := make([]*SettlementChallenge, 0)
	for iterator.Next() {
		if len(iterator.Value()) == 0 {
			continue
		}
		c, err := parseSettlementChallenge(iterator.Value())
		if err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	if iterator.Error() != nil {
		return nil, iterator.Error()
	}
	return list, nil
}

// ChallengeTiming is the schedule of a pending challenge at one height.
type ChallengeTiming struct {
	// DueHeight is the first height at which the challenge can
	// complete, shifted by every covering pause.
	DueHeight uint64
	// ExpiresAtHeight is the first height at which the challenge can no
	// longer complete: DueHeight + ChallengeValidityWindow + 1.
	ExpiresAtHeight uint64
	// Paused is true while a covering pause is in force.
	Paused bool
}

// IsPending reports whether the challenge can still complete at
// height.
func (t ChallengeTiming) IsPending(height uint64) bool {
	return height < t.ExpiresAtHeight
}

// ChallengeDomainId returns the domain a challenge scope concerns.
// Scopes of the form "<method>/<domainId>[/<asset>]" are domain
// scoped; any other scope is network-wide and returns false.
func ChallengeDomainId(scope string) (uint32, bool) {
	parts := strings.Split(scope, "/")
	if len(parts) < 2 {
		return 0, false
	}
	id, err := strconv.ParseUint(parts[1], 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(id), true
}

// ComputeChallengeTiming returns the schedule of c at height. The
// covering pauses are the PAUSE_SUBMIT and PAUSE_RELAY records of
// global and, for a domain-scoped challenge, of domain (nil for a
// network-wide one). The effective start is the latest end of those
// records that lies above c.StartHeight (a pause that ended earlier
// leaves it unchanged), and the challenge is due at the effective start
// plus c.Delay. It never completes while a covering pause is in force.
func ComputeChallengeTiming(c *SettlementChallenge, global, domain *PauseState, height uint64) ChallengeTiming {
	start := c.StartHeight
	paused := false
	for _, p := range []*PauseState{global, domain} {
		if p == nil {
			continue
		}
		for _, scope := range []uint8{PauseScopeSubmit, PauseScopeRelay} {
			start = max(start, p.EndHeight(scope))
			if p.InForce(scope, height) {
				paused = true
			}
		}
	}
	due := start + c.Delay
	return ChallengeTiming{
		DueHeight:       due,
		ExpiresAtHeight: due + constants.ChallengeValidityWindow + 1,
		Paused:          paused,
	}
}

// GetChallengeTiming reads the covering pause records from context and
// returns ComputeChallengeTiming of c at height.
func GetChallengeTiming(context db.DB, c *SettlementChallenge, height uint64) (ChallengeTiming, error) {
	global, err := GetGlobalPauseState(context)
	if err != nil {
		return ChallengeTiming{}, err
	}
	var domain *PauseState
	if id, ok := ChallengeDomainId(c.Scope); ok {
		if domain, err = GetDomainPauseState(context, id); err != nil {
			return ChallengeTiming{}, err
		}
	}
	return ComputeChallengeTiming(c, global, domain, height), nil
}

// ============================================================================
// Reserved storage entities: declared schemas that nothing reads or writes yet
// ============================================================================

// AssetRegistryEntry reserves the per-(domain, asset) custody, foreign-binding
// and supply-counter schema. Nothing reads or writes it while ESCROW is the
// only custody mode.
type AssetRegistryEntry struct {
	DomainId                 uint32
	AssetId                  types.Hash
	CustodyMode              uint8
	ForeignChainId           []byte
	ForeignAssetRef          []byte
	DecimalsPolicy           []byte
	ProvenForeignLocks       *big.Int
	MintedSupply             *big.Int
	BurnedSupply             *big.Int
	AuthorizedForeignRelease *big.Int
}

func getAssetRegistryKey(domainId uint32, assetId types.Hash) []byte {
	return common.JoinBytes(assetRegistryPrefix, uint32ToBytesBE(domainId), assetId.Bytes())
}
func (e *AssetRegistryEntry) Save(context db.DB) error {
	if err := checkU256(e.ProvenForeignLocks, e.MintedSupply, e.BurnedSupply, e.AuthorizedForeignRelease); err != nil {
		return err
	}
	data, err := ABISettlement.PackVariable(
		assetRegistryEntryVariableName,
		e.CustodyMode,
		e.ForeignChainId,
		e.ForeignAssetRef,
		e.DecimalsPolicy,
		e.ProvenForeignLocks,
		e.MintedSupply,
		e.BurnedSupply,
		e.AuthorizedForeignRelease,
	)
	if err != nil {
		return err
	}
	return context.Put(getAssetRegistryKey(e.DomainId, e.AssetId), data)
}
func GetAssetRegistryEntry(context db.DB, domainId uint32, assetId types.Hash) (*AssetRegistryEntry, error) {
	key := getAssetRegistryKey(domainId, assetId)
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	} else {
		entry := new(AssetRegistryEntry)
		if err := unpackVariable(entry, assetRegistryEntryVariableName, data); err != nil {
			return nil, err
		}
		entry.DomainId = domainId
		entry.AssetId = assetId
		return entry, nil
	}
}

// MessageStateEntry reserves the per-outboxId timeout/ack-policy schema.
// Nothing reads or writes it yet.
type MessageStateEntry struct {
	OutboxId  types.Hash
	Timeout   uint64
	AckPolicy uint8
	State     uint8
}

func getMessageStateKey(outboxId types.Hash) []byte {
	return common.JoinBytes(messageStatePrefix, outboxId.Bytes())
}
func (m *MessageStateEntry) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		messageStateVariableName,
		m.Timeout,
		m.AckPolicy,
		m.State,
	)
	if err != nil {
		return err
	}
	return context.Put(getMessageStateKey(m.OutboxId), data)
}
func GetMessageStateEntry(context db.DB, outboxId types.Hash) (*MessageStateEntry, error) {
	key := getMessageStateKey(outboxId)
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	} else {
		entry := new(MessageStateEntry)
		if err := unpackVariable(entry, messageStateVariableName, data); err != nil {
			return nil, err
		}
		entry.OutboxId = outboxId
		return entry, nil
	}
}

// ValidityKeyRegistryEntry reserves the per-verifyingKeyId validity-proof
// verifier registry schema for the ZK_VALIDITY profile. Nothing reads or
// writes it yet.
type ValidityKeyRegistryEntry struct {
	VerifyingKeyId types.Hash
	Reserved       []byte
}

func getValidityKeyRegistryKey(verifyingKeyId types.Hash) []byte {
	return common.JoinBytes(validityKeyRegistryPrefix, verifyingKeyId.Bytes())
}
func (e *ValidityKeyRegistryEntry) Save(context db.DB) error {
	data, err := ABISettlement.PackVariable(
		validityKeyRegistryEntryVariableName,
		e.Reserved,
	)
	if err != nil {
		return err
	}
	return context.Put(getValidityKeyRegistryKey(e.VerifyingKeyId), data)
}
func GetValidityKeyRegistryEntry(context db.DB, verifyingKeyId types.Hash) (*ValidityKeyRegistryEntry, error) {
	key := getValidityKeyRegistryKey(verifyingKeyId)
	if data, err := context.Get(key); err != nil {
		return nil, err
	} else if len(data) == 0 {
		return nil, constants.ErrDataNonExistent
	} else {
		entry := new(ValidityKeyRegistryEntry)
		if err := unpackVariable(entry, validityKeyRegistryEntryVariableName, data); err != nil {
			return nil, err
		}
		entry.VerifyingKeyId = verifyingKeyId
		return entry, nil
	}
}

// GlobalPauseStateKey returns a copy of the storage key of the global
// pause state.
func GlobalPauseStateKey() []byte {
	return common.JoinBytes(globalPauseStateKey)
}
