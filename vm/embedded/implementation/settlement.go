package implementation

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"math/big"

	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/crypto"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
	"github.com/zenon-network/go-zenon/vm/vm_context"
)

// checkNetworkAdmin enforces the single global authority for admin-only
// Settlement methods.
func checkNetworkAdmin(sendBlock *nom.AccountBlock) error {
	if sendBlock.Address != types.NetworkAdmin {
		return constants.ErrPermissionDenied
	}
	return nil
}

// SettlementUpdateMethod is the permissionless, rate-limited crank that settles
// the oldest queued fee epoch once it has ended and every batch in it has
// finalized. Pillars send it automatically.
type SettlementUpdateMethod struct{ MethodName string }

func (p *SettlementUpdateMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedWWithdraw, nil
}
func (p *SettlementUpdateMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error

	if err := definition.ABISettlement.UnpackEmptyMethod(p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName)
	return err
}
func (p *SettlementUpdateMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	if err := checkAndPerformUpdate(context); err != nil {
		return nil, err
	}

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	activePillars, err := context.MomentumStore().GetActivePillars()
	if err != nil {
		return nil, err
	}
	burn, err := settleNextFeeEpoch(context.Storage(), frontier.Height, activePillars)
	if err != nil {
		return nil, err
	}
	return burnBlocks(burn), nil
}

// burnBlocks returns the descendant that burns the settled burn share, or
// none when there is nothing to burn.
func burnBlocks(burn *big.Int) []*nom.AccountBlock {
	if burn == nil || burn.Sign() == 0 {
		return nil
	}
	return []*nom.AccountBlock{
		{
			Address:       types.SettlementContract,
			ToAddress:     types.TokenContract,
			BlockType:     nom.BlockTypeContractSend,
			Amount:        burn,
			TokenStandard: types.ZnnTokenStandard,
			Data:          definition.ABIToken.PackMethodPanic(definition.BurnMethodName),
		},
	}
}

// SettlementReleaseWithdrawalsMethod is the per-domain release crank.
// It carries the domainId whose release queue it drains, so its rate
// limit applies per domain: one domain's traffic cannot starve another
// domain's exits. Each accepted call pays out at most
// constants.MaxWithdrawalsPerUpdate queued withdrawals in registration
// order, one descendant send each.
type SettlementReleaseWithdrawalsMethod struct{ MethodName string }

func (p *SettlementReleaseWithdrawalsMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedWWithdraw, nil
}
func (p *SettlementReleaseWithdrawalsMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	domainId := new(uint32)

	if err := definition.ABISettlement.UnpackMethod(domainId, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, *domainId)
	return err
}
func (p *SettlementReleaseWithdrawalsMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	domainId := new(uint32)
	if err := definition.ABISettlement.UnpackMethod(domainId, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}
	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	return releaseWithdrawals(context.Storage(), frontier.Height, *domainId)
}

// getRegisteredDomain returns the domain's record, or ErrForbiddenParam
// when the domain is not registered.
func getRegisteredDomain(context vm_context.AccountVmContext, domainId uint32) (*definition.DomainRecord, error) {
	record, err := definition.GetDomainRecord(context.Storage(), domainId)
	if err == constants.ErrDataNonExistent {
		return nil, constants.ErrForbiddenParam
	}
	return record, err
}

// ============================================================================
// RegisterDomain
// ============================================================================

type SettlementRegisterDomainParam struct {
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
	MinExecutors        uint8
	ProposerPolicy      uint8
	FinalityModel       uint8
	Status              uint8
	WithdrawalDelay     uint64
	RuntimeUpgradeDelay uint64
}

// validateRuntimeConfig decodes b and checks it against the Core bounds.
// Every failure is constants.ErrForbiddenParam.
func validateRuntimeConfig(b []byte) error {
	c, err := definition.DecodeRuntimeConfig(b)
	if err != nil {
		return err
	}
	if c.MaxCallPayload == 0 ||
		c.MaxInputGas == 0 ||
		c.MaxReturnData == 0 ||
		c.MaxEventsPerExecution == 0 ||
		c.MaxTopicsPerEvent == 0 ||
		c.MaxOutboxPerExecution == 0 ||
		c.MaxChunkedPayload == 0 {
		return constants.ErrForbiddenParam
	}
	if c.MaxCallPayload > constants.MaxOnChainCommitmentSize ||
		!constants.IsInputGasInBounds(c.MaxInputGas) ||
		c.MaxReturnData > c.MaxExecutionResult ||
		!constants.IsRuntimeValueInBounds(c.MaxExecutionResult) ||
		!constants.IsRuntimeValueInBounds(c.MaxStateValueSize) ||
		!constants.IsRuntimeValueInBounds(c.MaxEventDataSize) {
		return constants.ErrForbiddenParam
	}
	if c.StorageFees != definition.StorageFeesSettlementQuota && c.StorageFees != definition.StorageFeesRuntime {
		return constants.ErrForbiddenParam
	}
	return nil
}

type SettlementRegisterDomainMethod struct{ MethodName string }

func (p *SettlementRegisterDomainMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementRegisterDomainMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementRegisterDomainParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	if param.DomainId == 0 {
		return constants.ErrForbiddenParam
	}
	if param.DomainClass != definition.DomainClassExecution ||
		param.InputSource != definition.InputSourceL1Native ||
		param.ExecProfile != definition.ExecProfileAttestation ||
		param.ForeignProfile != definition.ForeignProfileNone ||
		param.ProposerPolicy != definition.ProposerPolicySingle ||
		param.FinalityModel != definition.FinalityModelDelay ||
		param.MinExecutors != 1 {
		return constants.ErrForbiddenParam
	}
	if param.RuntimeKind != definition.RuntimeKindWASM && param.RuntimeKind != definition.RuntimeKindEVM {
		return constants.ErrForbiddenParam
	}
	if len(param.ChainBinding) != 0 || len(param.ProfileConfig) != 0 {
		return constants.ErrForbiddenParam
	}
	if err := validateRuntimeConfig(param.RuntimeConfig); err != nil {
		return err
	}
	if param.Status != definition.DomainStatusActive && param.Status != definition.DomainStatusPaused {
		return constants.ErrForbiddenParam
	}
	if !constants.IsWithdrawalDelayInBounds(param.WithdrawalDelay) {
		return constants.ErrForbiddenParam
	}
	if !constants.IsRuntimeUpgradeDelayValid(param.RuntimeUpgradeDelay, param.WithdrawalDelay) {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName,
		param.DomainId,
		param.DomainClass,
		param.RuntimeKind,
		param.GenesisStateRoot,
		param.RuntimeConfig,
		param.InputSource,
		param.ExecProfile,
		param.ForeignProfile,
		param.ProfileConfig,
		param.ChainBinding,
		param.MinExecutors,
		param.ProposerPolicy,
		param.FinalityModel,
		param.Status,
		param.WithdrawalDelay,
		param.RuntimeUpgradeDelay,
	)
	return err
}
func (p *SettlementRegisterDomainMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	if err := checkNetworkAdmin(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementRegisterDomainParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	last, err := definition.GetLastDomainId(context.Storage())
	if err != nil {
		return nil, err
	}
	next := last + 1
	if param.DomainId > next {
		return nil, constants.ErrForbiddenParam
	}

	candidate := &definition.DomainRecord{
		DomainRecordKey:  definition.DomainRecordKey{DomainId: param.DomainId},
		DomainClass:      param.DomainClass,
		RuntimeKind:      param.RuntimeKind,
		GenesisStateRoot: param.GenesisStateRoot,
		RuntimeConfig:    param.RuntimeConfig,
		InputSource:      param.InputSource,
		ExecProfile:      param.ExecProfile,
		ForeignProfile:   param.ForeignProfile,
		ProfileConfig:    param.ProfileConfig,
		ChainBinding:     param.ChainBinding,
		MinExecutors:     param.MinExecutors,
		ProposerPolicy:   param.ProposerPolicy,
		FinalityModel:    param.FinalityModel,
		Status:           param.Status,
	}
	candidate.StfSpecHash = candidate.ComputeStfSpecHash()

	if param.DomainId == next {
		record := candidate
		config := &definition.DomainConfig{
			DomainId:            param.DomainId,
			WithdrawalDelay:     param.WithdrawalDelay,
			RuntimeUpgradeDelay: param.RuntimeUpgradeDelay,
		}
		common.DealWithErr(record.Save(context.Storage()))
		common.DealWithErr(config.Save(context.Storage()))
		common.DealWithErr(definition.SetLastDomainId(context.Storage(), param.DomainId))
		return nil, nil
	}

	record, err := definition.GetDomainRecord(context.Storage(), param.DomainId)
	if err != nil {
		return nil, err
	}
	config, err := definition.GetDomainConfig(context.Storage(), param.DomainId)
	if err != nil {
		return nil, err
	}

	if param.DomainClass != record.DomainClass ||
		param.RuntimeKind != record.RuntimeKind ||
		param.GenesisStateRoot != record.GenesisStateRoot ||
		param.InputSource != record.InputSource ||
		param.ExecProfile != record.ExecProfile ||
		param.ForeignProfile != record.ForeignProfile ||
		!bytes.Equal(param.ProfileConfig, record.ProfileConfig) ||
		!bytes.Equal(param.ChainBinding, record.ChainBinding) ||
		param.ProposerPolicy != record.ProposerPolicy ||
		param.FinalityModel != record.FinalityModel {
		return nil, constants.ErrForbiddenParam
	}
	if param.WithdrawalDelay != config.WithdrawalDelay || param.RuntimeUpgradeDelay != config.RuntimeUpgradeDelay {
		return nil, constants.ErrForbiddenParam
	}

	executorsChanged := param.MinExecutors != record.MinExecutors
	specChanged := candidate.StfSpecHash != record.StfSpecHash
	statusChanged := param.Status != record.Status
	if !executorsChanged && !specChanged && !statusChanged {
		return nil, constants.ErrForbiddenParam
	}

	// Status never enters a time challenge and applies on every call that
	// returns without error.
	record.Status = param.Status

	if executorsChanged || specChanged {
		var delay uint64
		if executorsChanged {
			delay = constants.MinAdministratorDelay
		}
		if specChanged && config.RuntimeUpgradeDelay > delay {
			delay = config.RuntimeUpgradeDelay
		}
		paramsHash := crypto.Hash(
			common.Uint32ToBytes(param.DomainId),
			candidate.StfSpecHash.Bytes(),
			[]byte{param.MinExecutors},
			common.Uint64ToBytes(param.WithdrawalDelay),
			common.Uint64ToBytes(param.RuntimeUpgradeDelay),
		)
		timeChallengeInfo, err := TimeChallenge(context, fmt.Sprintf("%s/%d", p.MethodName, param.DomainId), paramsHash, delay)
		if err != nil {
			return nil, err
		}
		// if paramsHash is not zero it means we had a new challenge; only the status is applied
		if !timeChallengeInfo.ParamsHash.IsZero() {
			common.DealWithErr(record.Save(context.Storage()))
			return nil, nil
		}
		record.MinExecutors = param.MinExecutors
		record.RuntimeConfig = param.RuntimeConfig
		record.StfSpecHash = candidate.StfSpecHash
	}

	common.DealWithErr(record.Save(context.Storage()))
	return nil, nil
}

// ============================================================================
// SetDomainConfig
// ============================================================================

type SettlementDomainConfigParam struct {
	DomainId            uint32
	WithdrawalDelay     uint64
	RuntimeUpgradeDelay uint64
}

type SettlementSetDomainConfigMethod struct{ MethodName string }

func (p *SettlementSetDomainConfigMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementSetDomainConfigMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementDomainConfigParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	if !constants.IsWithdrawalDelayInBounds(param.WithdrawalDelay) {
		return constants.ErrForbiddenParam
	}
	if !constants.IsRuntimeUpgradeDelayValid(param.RuntimeUpgradeDelay, param.WithdrawalDelay) {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.WithdrawalDelay, param.RuntimeUpgradeDelay)
	return err
}
func (p *SettlementSetDomainConfigMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	if err := checkNetworkAdmin(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementDomainConfigParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	if _, err := getRegisteredDomain(context, param.DomainId); err != nil {
		return nil, err
	}

	paramsHash := crypto.Hash(
		common.Uint32ToBytes(param.DomainId),
		common.Uint64ToBytes(param.WithdrawalDelay),
		common.Uint64ToBytes(param.RuntimeUpgradeDelay),
	)
	timeChallengeInfo, err := TimeChallenge(context, fmt.Sprintf("%s/%d", p.MethodName, param.DomainId), paramsHash, constants.MinSoftDelay)
	if err != nil {
		return nil, err
	}
	// if paramsHash is not zero it means we had a new challenge and we can't go further to save the change into local db
	if !timeChallengeInfo.ParamsHash.IsZero() {
		return nil, nil
	}

	config := &definition.DomainConfig{
		DomainId:            param.DomainId,
		WithdrawalDelay:     param.WithdrawalDelay,
		RuntimeUpgradeDelay: param.RuntimeUpgradeDelay,
	}
	common.DealWithErr(config.Save(context.Storage()))
	return nil, nil
}

// ============================================================================
// SetAssetConfig
// ============================================================================

type SettlementAssetConfigParam struct {
	DomainId           uint32
	AssetId            types.Hash
	MaxBatchWithdrawal *big.Int
}

type SettlementSetAssetConfigMethod struct{ MethodName string }

func (p *SettlementSetAssetConfigMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementSetAssetConfigMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementAssetConfigParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	if _, err := definition.ZTSFromAssetId(param.AssetId); err != nil {
		return constants.ErrForbiddenParam
	}
	if !constants.IsMaxBatchWithdrawalInBounds(param.MaxBatchWithdrawal) {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.AssetId, param.MaxBatchWithdrawal)
	return err
}
func (p *SettlementSetAssetConfigMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	if err := checkNetworkAdmin(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementAssetConfigParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	if _, err := getRegisteredDomain(context, param.DomainId); err != nil {
		return nil, err
	}
	zts, err := definition.ZTSFromAssetId(param.AssetId)
	if err != nil {
		return nil, err
	}
	embedded, err := isEmbeddedOwned(context, zts)
	if err != nil {
		return nil, err
	}
	if !embedded {
		return nil, constants.ErrForbiddenParam
	}
	stored, err := definition.GetAssetConfig(context.Storage(), param.DomainId, param.AssetId)
	if err == nil {
		if param.MaxBatchWithdrawal.Cmp(stored.MaxBatchWithdrawal) < 0 {
			return nil, constants.ErrForbiddenParam
		}
	} else if err != constants.ErrDataNonExistent {
		return nil, err
	}

	paramsHash := crypto.Hash(
		common.Uint32ToBytes(param.DomainId),
		param.AssetId.Bytes(),
		common.BigIntToBytes(param.MaxBatchWithdrawal),
	)
	scope := fmt.Sprintf("%s/%d/%s", p.MethodName, param.DomainId, param.AssetId.String())
	timeChallengeInfo, err := TimeChallenge(context, scope, paramsHash, constants.MinSoftDelay)
	if err != nil {
		return nil, err
	}
	// if paramsHash is not zero it means we had a new challenge and we can't go further to save the change into local db
	if !timeChallengeInfo.ParamsHash.IsZero() {
		return nil, nil
	}

	config := &definition.AssetConfig{
		DomainId:           param.DomainId,
		AssetId:            param.AssetId,
		MaxBatchWithdrawal: param.MaxBatchWithdrawal,
	}
	common.DealWithErr(config.Save(context.Storage()))
	return nil, nil
}

// ============================================================================
// SetApprovedDAModes
// ============================================================================

type SettlementApprovedDAModesParam struct {
	DomainId uint32
	Modes    []byte
}

type SettlementSetApprovedDAModesMethod struct{ MethodName string }

func (p *SettlementSetApprovedDAModesMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementSetApprovedDAModesMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementApprovedDAModesParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	if len(param.Modes) == 0 {
		return constants.ErrForbiddenParam
	}
	seen := make(map[byte]bool)
	for _, mode := range param.Modes {
		if mode != definition.DAModeBestEffort || seen[mode] {
			return constants.ErrForbiddenParam
		}
		seen[mode] = true
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.Modes)
	return err
}
func (p *SettlementSetApprovedDAModesMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	if err := checkNetworkAdmin(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementApprovedDAModesParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	if _, err := getRegisteredDomain(context, param.DomainId); err != nil {
		return nil, err
	}

	paramsHash := crypto.Hash(common.Uint32ToBytes(param.DomainId), param.Modes)
	timeChallengeInfo, err := TimeChallenge(context, fmt.Sprintf("%s/%d", p.MethodName, param.DomainId), paramsHash, constants.MinSoftDelay)
	if err != nil {
		return nil, err
	}
	// if paramsHash is not zero it means we had a new challenge and we can't go further to save the change into local db
	if !timeChallengeInfo.ParamsHash.IsZero() {
		return nil, nil
	}

	set := &definition.ApprovedDAModeSet{DomainId: param.DomainId, Modes: param.Modes}
	common.DealWithErr(set.Save(context.Storage()))
	return nil, nil
}

// ============================================================================
// Pause
// ============================================================================

type SettlementPauseParam struct {
	DomainId uint32
	IsGlobal bool
	Scope    uint8
	Active   bool
}

type SettlementPauseMethod struct{ MethodName string }

func (p *SettlementPauseMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementPauseMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementPauseParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	if param.Scope != definition.PauseScopeSubmit && param.Scope != definition.PauseScopeRelay {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.IsGlobal, param.Scope, param.Active)
	return err
}
func (p *SettlementPauseMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	if err := checkNetworkAdmin(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementPauseParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	var state *definition.PauseState
	var err error
	if param.IsGlobal {
		state, err = definition.GetGlobalPauseState(context.Storage())
	} else {
		state, err = definition.GetDomainPauseState(context.Storage(), param.DomainId)
	}
	if err != nil {
		return nil, err
	}

	switch param.Scope {
	case definition.PauseScopeSubmit:
		state.SubmitPaused = param.Active
	case definition.PauseScopeRelay:
		state.RelayPaused = param.Active
	}

	if param.IsGlobal {
		common.DealWithErr(state.SaveGlobal(context.Storage()))
	} else {
		common.DealWithErr(state.SaveDomain(context.Storage(), param.DomainId))
	}
	return nil, nil
}

// ============================================================================
// InitiateEscapeHatch (stub: signature, durable record and time-lock only;
// forced withdrawals are not implemented)
// ============================================================================

type SettlementInitiateEscapeHatchMethod struct{ MethodName string }

func (p *SettlementInitiateEscapeHatchMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementInitiateEscapeHatchMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	domainId := new(uint32)

	if err := definition.ABISettlement.UnpackMethod(domainId, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, *domainId)
	return err
}
func (p *SettlementInitiateEscapeHatchMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	if err := checkNetworkAdmin(sendBlock); err != nil {
		return nil, err
	}

	domainId := new(uint32)
	if err := definition.ABISettlement.UnpackMethod(domainId, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	paramsHash := crypto.Hash(common.Uint32ToBytes(*domainId))
	timeChallengeInfo, err := TimeChallenge(context, p.MethodName, paramsHash, constants.MinAdministratorDelay)
	if err != nil {
		return nil, err
	}
	// if paramsHash is not zero it means we had a new challenge and we can't go further to save the change into local db
	if !timeChallengeInfo.ParamsHash.IsZero() {
		return nil, nil
	}

	momentum, err := context.GetFrontierMomentum()
	common.DealWithErr(err)

	record := &definition.EscapeHatchRecord{
		DomainId:          *domainId,
		TriggeredAtHeight: momentum.Height,
	}
	common.DealWithErr(record.Save(context.Storage()))
	return nil, nil
}

// ============================================================================
// Executor registration, periphery config, fee settlement
// ============================================================================

// activeExecutorPillar returns the pillar name of the ACTIVE executor-set
// member whose executor address is caller, when that pillar is in
// activePillars; otherwise constants.ErrPermissionDenied.
func activeExecutorPillar(storage db.DB, activePillars []*definition.PillarInfo, caller types.Address) (string, error) {
	set, err := definition.GetExecutorSet(storage)
	if err != nil {
		return "", err
	}
	for _, member := range set {
		if member.ExecutorAddress != caller || member.Status != definition.ExecutorStatusActive {
			continue
		}
		for _, pillar := range activePillars {
			if pillar.Name == member.PillarName {
				return member.PillarName, nil
			}
		}
	}
	return "", constants.ErrPermissionDenied
}

func feeEpochOf(height uint64) uint64 {
	return height / constants.FeeEpochMomentums
}

// accrueBatchFees adds the fees of the batch's assigned-index records to
// the pending amount of (feeEpochOf(entry.SubmittedAtHeight),
// entry.ExecutorPillar), and queues that epoch. inputs are the domain's
// records in [entry.FirstInputSeq, entry.LastInputSeq], supplied by
// SubmitBatch, so the cost is bounded by MaxBatchInputs.
func accrueBatchFees(storage db.DB, entry *definition.BatchEntry, inputs []*definition.AssignedIndexRecord) error {
	epoch := feeEpochOf(entry.SubmittedAtHeight)

	sum := new(big.Int)
	for _, input := range inputs {
		if input.Fee != nil {
			sum.Add(sum, input.Fee)
		}
	}
	if sum.Sign() > 0 {
		pending, err := definition.GetPendingFee(storage, epoch, entry.ExecutorPillar)
		if err != nil {
			return err
		}
		pending.Amount.Add(pending.Amount, sum)
		if err := pending.Save(storage); err != nil {
			return err
		}
	}

	queued, err := definition.GetFeeEpoch(storage, epoch)
	if err == constants.ErrDataNonExistent {
		queued = &definition.FeeEpoch{Epoch: epoch, FinalityHeight: entry.FinalizeAtHeight}
	} else if err != nil {
		return err
	} else if entry.FinalizeAtHeight > queued.FinalityHeight {
		queued.FinalityHeight = entry.FinalizeAtHeight
	}
	return queued.Save(storage)
}

// feeGuardHolds reports whether Burned+Credited <= Collected and
// RewardsCollected <= Credited.
func feeGuardHolds(c *definition.FeeCounters) bool {
	settled := new(big.Int).Add(c.TotalFeesBurned, c.TotalFeesCredited)
	return settled.Cmp(c.TotalFeesCollected) <= 0 && c.TotalRewardsCollected.Cmp(c.TotalFeesCredited) <= 0
}

// settleNextFeeEpoch settles the head of the pending-epoch queue and
// returns the burn total. It returns nil, having written nothing, when the
// queue is empty, the head is not settleable, PAUSE_RELAY is in force
// anywhere, or the guard would break.
func settleNextFeeEpoch(storage db.DB, height uint64, activePillars []*definition.PillarInfo) (*big.Int, error) {
	head, err := definition.GetFeeEpochQueueHead(storage)
	if err == constants.ErrDataNonExistent {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if height < (head.Epoch+1)*constants.FeeEpochMomentums || height < head.FinalityHeight {
		return nil, nil
	}
	paused, err := definition.IsRelayPausedAnywhere(storage)
	if err != nil {
		return nil, err
	}
	if paused {
		return nil, nil
	}

	rewardAddress := make(map[string]types.Address, len(activePillars))
	for _, pillar := range activePillars {
		rewardAddress[pillar.Name] = pillar.RewardWithdrawAddress
	}
	pending, err := definition.GetPendingFeesForEpoch(storage, head.Epoch)
	if err != nil {
		return nil, err
	}

	burnTotal := new(big.Int)
	creditTotal := new(big.Int)
	credits := make(map[types.Address]*big.Int)
	creditOrder := make([]types.Address, 0, len(pending))
	for _, fee := range pending {
		address, active := rewardAddress[fee.PillarName]
		if !active {
			burnTotal.Add(burnTotal, fee.Amount)
			continue
		}
		burn := new(big.Int).Mul(fee.Amount, big.NewInt(constants.FeeBurnShare))
		burn.Div(burn, big.NewInt(100))
		credit := new(big.Int).Sub(fee.Amount, burn)
		burnTotal.Add(burnTotal, burn)
		creditTotal.Add(creditTotal, credit)
		if _, seen := credits[address]; !seen {
			credits[address] = new(big.Int)
			creditOrder = append(creditOrder, address)
		}
		credits[address].Add(credits[address], credit)
	}

	counters, err := definition.GetFeeCounters(storage)
	if err != nil {
		return nil, err
	}
	counters.TotalFeesBurned = new(big.Int).Add(counters.TotalFeesBurned, burnTotal)
	counters.TotalFeesCredited = new(big.Int).Add(counters.TotalFeesCredited, creditTotal)
	if !feeGuardHolds(counters) {
		return nil, nil
	}

	for _, address := range creditOrder {
		address := address
		deposit, err := definition.GetRewardDeposit(storage, &address)
		if err != nil {
			return nil, err
		}
		deposit.Znn.Add(deposit.Znn, credits[address])
		if err := deposit.Save(storage); err != nil {
			return nil, err
		}
	}
	if err := counters.Save(storage); err != nil {
		return nil, err
	}
	for _, fee := range pending {
		if err := fee.Delete(storage); err != nil {
			return nil, err
		}
	}
	if err := head.Delete(storage); err != nil {
		return nil, err
	}
	return burnTotal, nil
}

// collectFeeReward pays caller's ZNN RewardDeposit and returns the one
// descendant send.
func collectFeeReward(storage db.DB, caller types.Address) ([]*nom.AccountBlock, error) {
	deposit, err := definition.GetRewardDeposit(storage, &caller)
	if err != nil {
		return nil, err
	}
	if deposit.Znn.Sign() == 0 {
		return nil, constants.ErrNothingToWithdraw
	}
	counters, err := definition.GetFeeCounters(storage)
	if err != nil {
		return nil, err
	}
	counters.TotalRewardsCollected = new(big.Int).Add(counters.TotalRewardsCollected, deposit.Znn)
	if !feeGuardHolds(counters) {
		return nil, constants.ErrSettlementFeeGuard
	}
	if err := counters.Save(storage); err != nil {
		return nil, err
	}
	if err := deposit.Delete(storage); err != nil {
		return nil, err
	}
	return []*nom.AccountBlock{
		{
			Address:       types.SettlementContract,
			ToAddress:     caller,
			BlockType:     nom.BlockTypeContractSend,
			Amount:        deposit.Znn,
			TokenStandard: types.ZnnTokenStandard,
			Data:          []byte{},
		},
	}, nil
}

// ============================================================================
// CollectReward
// ============================================================================

type SettlementCollectRewardMethod struct{ MethodName string }

func (p *SettlementCollectRewardMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedWWithdraw, nil
}
func (p *SettlementCollectRewardMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error

	if err := definition.ABISettlement.UnpackEmptyMethod(p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName)
	return err
}
func (p *SettlementCollectRewardMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	paused, err := definition.IsRelayPausedAnywhere(context.Storage())
	if err != nil {
		return nil, err
	}
	if paused {
		return nil, constants.ErrSettlementRelayPaused
	}
	return collectFeeReward(context.Storage(), sendBlock.Address)
}

// ============================================================================
// RegisterExecutor
// ============================================================================

type SettlementRegisterExecutorParam struct {
	PillarName      string
	ExecutorAddress types.Address
}

type SettlementRegisterExecutorMethod struct{ MethodName string }

func (p *SettlementRegisterExecutorMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementRegisterExecutorMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementRegisterExecutorParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.PillarName, param.ExecutorAddress)
	return err
}
func (p *SettlementRegisterExecutorMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	if err := checkNetworkAdmin(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementRegisterExecutorParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	activePillars, err := context.MomentumStore().GetActivePillars()
	if err != nil {
		return nil, err
	}
	isActive := false
	for _, pillar := range activePillars {
		if pillar.Name == param.PillarName {
			isActive = true
			break
		}
	}
	if !isActive {
		return nil, constants.ErrForbiddenParam
	}

	paramsHash := crypto.Hash([]byte(param.PillarName), param.ExecutorAddress.Bytes())
	timeChallengeInfo, err := TimeChallenge(context, p.MethodName, paramsHash, constants.MinAdministratorDelay)
	if err != nil {
		return nil, err
	}
	// if paramsHash is not zero it means we had a new challenge and we can't go further to save the change into local db
	if !timeChallengeInfo.ParamsHash.IsZero() {
		return nil, nil
	}

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	set, err := definition.GetExecutorSet(context.Storage())
	if err != nil {
		return nil, err
	}
	for _, member := range set {
		common.DealWithErr(member.Delete(context.Storage()))
	}
	member := &definition.ExecutorSetMember{
		PillarName:         param.PillarName,
		ExecutorAddress:    param.ExecutorAddress,
		RegistrationHeight: frontier.Height,
		Status:             definition.ExecutorStatusActive,
	}
	common.DealWithErr(member.Save(context.Storage()))
	return nil, nil
}

// ============================================================================
// SetPeripheryConfig
// ============================================================================

type SettlementPeripheryConfigParam struct {
	ZnnPerByteOfBytecode *big.Int
	ZnnPerByteOfState    *big.Int
}

type SettlementSetPeripheryConfigMethod struct{ MethodName string }

func (p *SettlementSetPeripheryConfigMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementSetPeripheryConfigMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementPeripheryConfigParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	if !constants.IsZnnPerByteOfBytecodeInBounds(param.ZnnPerByteOfBytecode) ||
		!constants.IsZnnPerByteOfStateInBounds(param.ZnnPerByteOfState) {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.ZnnPerByteOfBytecode, param.ZnnPerByteOfState)
	return err
}
func (p *SettlementSetPeripheryConfigMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	if err := checkNetworkAdmin(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementPeripheryConfigParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	paramsHash := crypto.Hash(
		common.BigIntToBytes(param.ZnnPerByteOfBytecode),
		common.BigIntToBytes(param.ZnnPerByteOfState),
	)
	timeChallengeInfo, err := TimeChallenge(context, p.MethodName, paramsHash, constants.MinSoftDelay)
	if err != nil {
		return nil, err
	}
	// if paramsHash is not zero it means we had a new challenge and we can't go further to save the change into local db
	if !timeChallengeInfo.ParamsHash.IsZero() {
		return nil, nil
	}

	config := &definition.PeripheryConfig{
		ZnnPerByteOfBytecode: param.ZnnPerByteOfBytecode,
		ZnnPerByteOfState:    param.ZnnPerByteOfState,
	}
	common.DealWithErr(config.Save(context.Storage()))
	return nil, nil
}

// ============================================================================
// Deposit
// ============================================================================

// getInputDomain returns the record of the domain an input method
// addresses. It returns ErrForbiddenParam when the domain is not
// registered or its status is DomainStatusPaused: such a call is not an
// input. Admin methods keep using getRegisteredDomain, which accepts a
// paused domain.
func getInputDomain(context vm_context.AccountVmContext, domainId uint32) (*definition.DomainRecord, error) {
	record, err := getRegisteredDomain(context, domainId)
	if err != nil {
		return nil, err
	}
	if record.Status == definition.DomainStatusPaused {
		return nil, constants.ErrForbiddenParam
	}
	return record, nil
}

// admitInput assigns the next global input index to an accepted input of
// domainId. It saves the assigned-index record {assetId, amount, fee} under
// (domainId, index), adds a positive amount to the (domainId, assetId)
// cumulative deposit total, and advances the global counter. It also
// records the global index under the next ordinal of domainId's input
// sequence and advances the domain counter. Callers run it only after
// every receive check has passed. A nil amount or fee is
// zero; an input without a deposit passes types.ZeroHash and nil. The
// ordinal entry also records sendHash, the hash of the accepted send.
func admitInput(storage db.DB, domainId uint32, sendHash, assetId types.Hash, amount, fee *big.Int) error {
	counter, err := definition.GetReceivedInputCounter(storage)
	if err != nil {
		return err
	}
	if counter.Count == math.MaxUint64 {
		return constants.ErrSettlementInputIndexExhausted
	}
	if amount == nil {
		amount = new(big.Int)
	}

	record := &definition.AssignedIndexRecord{
		AssignedIndexRecordKey: definition.AssignedIndexRecordKey{DomainId: domainId, GlobalInputIndex: counter.Count},
		AssetId:                assetId,
		Amount:                 amount,
		Fee:                    fee,
	}
	if err := record.Save(storage); err != nil {
		return err
	}

	domainCounter, err := definition.GetDomainInputCounter(storage, domainId)
	if err != nil {
		return err
	}
	ordinal := &definition.DomainInputOrdinal{DomainId: domainId, Ordinal: domainCounter.Count, GlobalInputIndex: counter.Count, SourceAccountBlockHash: sendHash}
	if err := ordinal.Save(storage); err != nil {
		return err
	}
	domainCounter.Count++
	if err := domainCounter.Save(storage); err != nil {
		return err
	}

	if amount.Sign() > 0 {
		total, err := definition.GetCumulativeDepositTotal(storage, domainId, assetId)
		if err != nil {
			return err
		}
		total.CumulativeDeposited = new(big.Int).Add(total.CumulativeDeposited, amount)
		if err := total.Save(storage); err != nil {
			return err
		}
	}

	counter.Count++
	return counter.Save(storage)
}

// saveCustodyCounters saves c when
// totalReleased + pendingWithdrawalReserve <= totalDeposited, the ESCROW
// conservation invariant. Otherwise it returns
// ErrSettlementConservationViolated and writes nothing. Every path that
// changes the counters saves them through this function.
func saveCustodyCounters(storage db.DB, c *definition.ConservationCounters) error {
	committed := new(big.Int).Add(c.TotalReleased, c.PendingWithdrawalReserve)
	if committed.Cmp(c.TotalDeposited) > 0 {
		return constants.ErrSettlementConservationViolated
	}
	return c.Save(storage)
}

const (
	assetFlowEntrySize = 96
	assetFlowAmountLen = 32
)

type assetFlowEntry struct {
	AssetId         types.Hash
	DepositCredit   *big.Int
	WithdrawalDebit *big.Int
}

// decodeAssetFlowSummary decodes the asset-flow summary encoding: u32 BE
// count N, then N entries of asset_id(32) ‖ deposit_credit(u256 BE) ‖
// withdrawal_debit(u256 BE). The caller passes exactly the summary bytes:
// trailing bytes are an error, so a caller reading the summary inline
// from a larger encoding reads N, bounds it, and slices 4 + N*96 bytes
// first.
func decodeAssetFlowSummary(b []byte) ([]assetFlowEntry, error) {
	if len(b) < 4 {
		return nil, constants.ErrSettlementInvalidAssetFlow
	}
	n := uint64(binary.BigEndian.Uint32(b[:4]))
	if n > constants.MaxAssetsPerBatch || uint64(len(b)) != 4+n*assetFlowEntrySize {
		return nil, constants.ErrSettlementInvalidAssetFlow
	}

	entries := make([]assetFlowEntry, 0, n)
	for i := uint64(0); i < n; i++ {
		raw := b[4+i*assetFlowEntrySize : 4+(i+1)*assetFlowEntrySize]
		var entry assetFlowEntry
		copy(entry.AssetId[:], raw[:32])
		if _, err := definition.ZTSFromAssetId(entry.AssetId); err != nil {
			return nil, constants.ErrSettlementInvalidAssetFlow
		}
		if i > 0 && bytes.Compare(entry.AssetId[:], entries[i-1].AssetId[:]) <= 0 {
			return nil, constants.ErrSettlementInvalidAssetFlow
		}
		entry.DepositCredit = new(big.Int).SetBytes(raw[32 : 32+assetFlowAmountLen])
		entry.WithdrawalDebit = new(big.Int).SetBytes(raw[32+assetFlowAmountLen:])
		if entry.DepositCredit.Sign() == 0 && entry.WithdrawalDebit.Sign() == 0 {
			return nil, constants.ErrSettlementInvalidAssetFlow
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// verifyAssetFlowDeposits checks a batch's AssetFlowSummary against the
// deposits recorded at the batch's assigned indices. inputs are the
// domain's assigned-index records in [firstInputSeq, lastInputSeq],
// supplied by SubmitBatch, so the cost is bounded by MaxBatchInputs.
// WithdrawalDebit is not checked here.
func verifyAssetFlowDeposits(summary []byte, inputs []*definition.AssignedIndexRecord) error {
	entries, err := decodeAssetFlowSummary(summary)
	if err != nil {
		return err
	}

	deposited := make(map[types.Hash]*big.Int)
	for _, input := range inputs {
		if input.Amount == nil || input.Amount.Sign() <= 0 {
			continue
		}
		sum, ok := deposited[input.AssetId]
		if !ok {
			sum = new(big.Int)
			deposited[input.AssetId] = sum
		}
		sum.Add(sum, input.Amount)
	}

	for _, entry := range entries {
		sum, ok := deposited[entry.AssetId]
		if !ok {
			sum = new(big.Int)
		}
		if entry.DepositCredit.Cmp(sum) != 0 {
			return constants.ErrSettlementInvalidAssetFlow
		}
		delete(deposited, entry.AssetId)
	}
	if len(deposited) != 0 {
		return constants.ErrSettlementInvalidAssetFlow
	}
	return nil
}

type SettlementDepositParam struct {
	DomainId       uint32
	TargetContract types.Hash
	PlasmaLimit    uint64
}

// isEmbeddedOwned reports whether zts is embedded-owned: ZNN and QSR
// always are; any other ZTS is when its owner in the token contract,
// read at the receive's momentum, is an embedded contract address. A
// ZTS with no token record is not embedded-owned.
func isEmbeddedOwned(context vm_context.AccountVmContext, zts types.ZenonTokenStandard) (bool, error) {
	if zts == types.ZnnTokenStandard || zts == types.QsrTokenStandard {
		return true, nil
	}
	info, err := context.MomentumStore().GetTokenInfoByTs(zts)
	if err == constants.ErrDataNonExistent {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return types.IsEmbeddedAddress(info.Owner), nil
}

// custodyDeposit records the attached value in the custody counters and
// returns the asset id. The first deposit of a user-issued asset into a
// domain writes its uncapped asset config. An embedded-owned asset
// without a config is rejected, as is a deposit that would take
// TotalDeposited past 2^256-1.
func custodyDeposit(context vm_context.AccountVmContext, domainId uint32, sendBlock *nom.AccountBlock) (types.Hash, error) {
	storage := context.Storage()
	assetId := definition.AssetIdFromZTS(sendBlock.TokenStandard)
	if _, err := definition.GetAssetConfig(storage, domainId, assetId); err == constants.ErrDataNonExistent {
		embedded, err := isEmbeddedOwned(context, sendBlock.TokenStandard)
		if err != nil {
			return types.Hash{}, err
		}
		if embedded {
			return types.Hash{}, constants.ErrInvalidToken
		}
		config := &definition.AssetConfig{DomainId: domainId, AssetId: assetId, MaxBatchWithdrawal: common.BigP256m1}
		if err := config.Save(storage); err != nil {
			return types.Hash{}, err
		}
	} else if err != nil {
		return types.Hash{}, err
	}

	counters, err := definition.GetConservationCounters(storage, domainId, assetId)
	if err != nil {
		return types.Hash{}, err
	}
	counters.TotalDeposited = new(big.Int).Add(counters.TotalDeposited, sendBlock.Amount)
	if counters.TotalDeposited.Cmp(common.BigP256m1) > 0 {
		return types.Hash{}, constants.ErrInvalidTokenOrAmount
	}
	if err := saveCustodyCounters(storage, counters); err != nil {
		return types.Hash{}, err
	}
	return assetId, nil
}

type SettlementDepositMethod struct{ MethodName string }

func (p *SettlementDepositMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementDepositMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementDepositParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() <= 0 {
		return constants.ErrInvalidTokenOrAmount
	}
	if !constants.IsInputGasInBounds(param.PlasmaLimit) {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.TargetContract, param.PlasmaLimit)
	return err
}

// ReceiveBlock custodies the deposit. The first three steps write
// nothing, so a rejected deposit consumes no input index and the VM
// returns the attached value. When admission fails after the counters are
// saved, the VM rollback discards every write.
func (p *SettlementDepositMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementDepositParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	record, err := getInputDomain(context, param.DomainId)
	if err != nil {
		return nil, err
	}
	runtimeConfig, err := definition.DecodeRuntimeConfig(record.RuntimeConfig)
	if err != nil {
		return nil, err
	}
	if param.PlasmaLimit > runtimeConfig.MaxInputGas {
		return nil, constants.ErrForbiddenParam
	}

	storage := context.Storage()
	assetId, err := custodyDeposit(context, param.DomainId, sendBlock)
	if err != nil {
		return nil, err
	}

	if err := admitInput(storage, param.DomainId, sendBlock.Hash, assetId, sendBlock.Amount, nil); err != nil {
		return nil, err
	}
	return nil, nil
}

// ============================================================================
// SubmitBatch
// ============================================================================

// commitmentVersions holds the nine version fields of a batch commitment
// in wire order.
var commitmentVersions = [9]uint16{
	constants.SettlementProtocolVersion, constants.SettlementRuntimeProfileVersion,
	constants.SettlementMeteringVersion, constants.SettlementSerializationVersion,
	constants.SettlementStateDiffVersion, constants.SettlementExecutionResultVersion,
	constants.SettlementReceiptVersion, constants.SettlementOutboxVersion,
	constants.SettlementDAModeVersion,
}

const (
	commitmentVersionBlockLen = 18
	commitmentMinLen          = 303 // fixed fields plus the summary's u32 count
	commitmentSummaryOffset   = 299
)

// decodeBatchCommitment decodes a big-endian batch commitment: nine u16
// version fields, domainId (u32), batchId, firstInputSeq, lastInputSeq
// (u64), seven 32-byte hashes (preStateRoot, postStateRoot, inputRoot,
// receiptRoot, eventRoot, outboxRoot, DAHash), DAMode (u8), executorId
// (20 bytes), submittedAtHeight (u64), the asset flow summary and a u32
// proofData length that must be 0. It returns the entry, the executorId
// and the wire submittedAtHeight, and checks neither of the last two.
func decodeBatchCommitment(b []byte) (*definition.BatchEntry, types.Address, uint64, error) {
	var executor types.Address
	if len(b) < commitmentVersionBlockLen {
		return nil, executor, 0, constants.ErrForbiddenParam
	}
	for i, want := range commitmentVersions {
		if binary.BigEndian.Uint16(b[2*i:2*i+2]) != want {
			return nil, executor, 0, constants.ErrForbiddenParam
		}
	}
	if len(b) < commitmentMinLen {
		return nil, executor, 0, constants.ErrForbiddenParam
	}

	entry := &definition.BatchEntry{
		BatchEntryKey: definition.BatchEntryKey{
			DomainId: binary.BigEndian.Uint32(b[18:22]),
			BatchId:  binary.BigEndian.Uint64(b[22:30]),
		},
		ProtocolVersion: binary.BigEndian.Uint16(b[0:2]),
		FirstInputSeq:   binary.BigEndian.Uint64(b[30:38]),
		LastInputSeq:    binary.BigEndian.Uint64(b[38:46]),
		DaMode:          b[270],
		ProofData:       []byte{},
	}
	hashes := []*types.Hash{
		&entry.PreStateRoot, &entry.PostStateRoot, &entry.InputRoot, &entry.ReceiptRoot,
		&entry.EventRoot, &entry.OutboxRoot, &entry.DaHash,
	}
	for i, h := range hashes {
		copy(h[:], b[46+32*i:78+32*i])
	}
	copy(executor[:], b[271:291])
	submittedAtHeight := binary.BigEndian.Uint64(b[291:299])

	n := uint64(binary.BigEndian.Uint32(b[commitmentSummaryOffset:commitmentMinLen]))
	if n > constants.MaxAssetsPerBatch || uint64(len(b)-commitmentMinLen) < n*assetFlowEntrySize {
		return nil, executor, 0, constants.ErrSettlementInvalidAssetFlow
	}
	summaryEnd := commitmentMinLen + int(n)*assetFlowEntrySize
	entry.AssetFlowSummary = b[commitmentSummaryOffset:summaryEnd]
	if _, err := decodeAssetFlowSummary(entry.AssetFlowSummary); err != nil {
		return nil, executor, 0, err
	}

	rest := b[summaryEnd:]
	if len(rest) != 4 || binary.BigEndian.Uint32(rest) != 0 {
		return nil, executor, 0, constants.ErrForbiddenParam
	}
	return entry, executor, submittedAtHeight, nil
}

// collectBatchInputs returns the domain's assigned-index records from
// ordinal startOrdinal through the one whose global index is
// lastInputSeq. The first must have global index firstInputSeq. It
// returns ErrForbiddenParam when the range is not a contiguous run of
// the domain's received inputs or holds more than MaxBatchInputs.
func collectBatchInputs(storage db.DB, domainId uint32, startOrdinal, firstInputSeq, lastInputSeq uint64) ([]*definition.AssignedIndexRecord, error) {
	counter, err := definition.GetDomainInputCounter(storage, domainId)
	if err != nil {
		return nil, err
	}

	inputs := make([]*definition.AssignedIndexRecord, 0, constants.MaxBatchInputs)
	for i := uint64(0); i < constants.MaxBatchInputs; i++ {
		ordinal := startOrdinal + i
		if ordinal >= counter.Count {
			return nil, constants.ErrForbiddenParam
		}
		o, err := definition.GetDomainInputOrdinal(storage, domainId, ordinal)
		if err != nil {
			return nil, err
		}
		g := o.GlobalInputIndex
		if (i == 0 && g != firstInputSeq) || g > lastInputSeq {
			return nil, constants.ErrForbiddenParam
		}
		record, err := definition.GetAssignedIndexRecord(storage, domainId, g)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, record)
		if g == lastInputSeq {
			return inputs, nil
		}
	}
	return nil, constants.ErrForbiddenParam
}

// sweepFinalizedBatchRecords deletes the assigned-index records and
// ordinal entries of at most constants.MaxRecordSweepBatchesPerSubmit
// finalized batches, starting at cursor.RecordsSweptThrough. It stops at
// the first batch that is not finalized at height. It advances the sweep
// fields of cursor and does not save it.
func sweepFinalizedBatchRecords(storage db.DB, height uint64, cursor *definition.InputSequenceCursor) error {
	for i := 0; i < constants.MaxRecordSweepBatchesPerSubmit && cursor.RecordsSweptThrough < cursor.NextBatchId; i++ {
		batch, err := definition.GetBatchEntry(storage, cursor.DomainId, cursor.RecordsSweptThrough)
		if err != nil {
			return err
		}
		if !batch.IsFinalized(height) {
			return nil
		}
		for {
			o, err := definition.GetDomainInputOrdinal(storage, cursor.DomainId, cursor.SweptInputCount)
			if err != nil {
				return err
			}
			record := &definition.AssignedIndexRecord{AssignedIndexRecordKey: definition.AssignedIndexRecordKey{DomainId: cursor.DomainId, GlobalInputIndex: o.GlobalInputIndex}}
			if err := record.Delete(storage); err != nil {
				return err
			}
			if err := o.Delete(storage); err != nil {
				return err
			}
			cursor.SweptInputCount++
			if o.GlobalInputIndex == batch.LastInputSeq {
				break
			}
		}
		cursor.RecordsSweptThrough++
	}
	return nil
}

// acceptBatch validates entry against the domain state and, when every
// check passes, stores it, advances the domain cursor, sweeps the input
// records of finalized batches and accrues the batch fees. The checks
// write nothing, so a rejected batch changes no state.
func acceptBatch(storage db.DB, height uint64, activePillars []*definition.PillarInfo, caller types.Address, entry *definition.BatchEntry) error {
	paused, err := definition.IsSubmitPaused(storage, entry.DomainId)
	if err != nil {
		return err
	}
	if paused {
		return constants.ErrSettlementSubmitPaused
	}

	record, err := definition.GetDomainRecord(storage, entry.DomainId)
	if err == constants.ErrDataNonExistent {
		return constants.ErrForbiddenParam
	} else if err != nil {
		return err
	}
	config, err := definition.GetDomainConfig(storage, entry.DomainId)
	if err == constants.ErrDataNonExistent {
		return constants.ErrForbiddenParam
	} else if err != nil {
		return err
	}

	pillar, err := activeExecutorPillar(storage, activePillars, caller)
	if err != nil {
		return err
	}

	modes, err := definition.GetApprovedDAModeSet(storage, entry.DomainId)
	if err != nil {
		return err
	}
	if !bytes.Contains(modes.Modes, []byte{entry.DaMode}) {
		return constants.ErrForbiddenParam
	}

	cursor, err := definition.GetInputSequenceCursor(storage, entry.DomainId)
	if err != nil {
		return err
	}
	if entry.BatchId != cursor.NextBatchId {
		return constants.ErrForbiddenParam
	}
	expectedPreState := record.GenesisStateRoot
	if cursor.NextBatchId != 0 {
		previous, err := definition.GetBatchEntry(storage, entry.DomainId, cursor.NextBatchId-1)
		if err != nil {
			return err
		}
		expectedPreState = previous.PostStateRoot
	}
	if entry.PreStateRoot != expectedPreState {
		return constants.ErrForbiddenParam
	}

	inputs, err := collectBatchInputs(storage, entry.DomainId, cursor.ConsumedInputCount, entry.FirstInputSeq, entry.LastInputSeq)
	if err != nil {
		return err
	}
	if err := verifyAssetFlowDeposits(entry.AssetFlowSummary, inputs); err != nil {
		return err
	}

	entry.ExecutorPillar = pillar
	entry.SubmittedAtHeight = height
	entry.FinalizeAtHeight = height + config.WithdrawalDelay
	entry.State = definition.BatchStateSubmitted
	if err := entry.Save(storage); err != nil {
		return err
	}

	cursor.ConsumedInputCount += uint64(len(inputs))
	cursor.NextBatchId++
	if err := sweepFinalizedBatchRecords(storage, height, cursor); err != nil {
		return err
	}
	if err := cursor.Save(storage); err != nil {
		return err
	}
	return accrueBatchFees(storage, entry, inputs)
}

type SettlementSubmitBatchParam struct {
	Commitment []byte
}

// SettlementSubmitBatchMethod accepts a batch commitment from the active
// executor of an entitled pillar.
type SettlementSubmitBatchMethod struct{ MethodName string }

func (p *SettlementSubmitBatchMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementSubmitBatchMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementSubmitBatchParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}
	if len(param.Commitment) > constants.MaxOnChainCommitmentSize {
		return constants.ErrForbiddenParam
	}
	_, executor, submittedAtHeight, err := decodeBatchCommitment(param.Commitment)
	if err != nil {
		return err
	}
	if executor != block.Address {
		return constants.ErrPermissionDenied
	}
	if submittedAtHeight != 0 {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.Commitment)
	return err
}
func (p *SettlementSubmitBatchMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementSubmitBatchParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}
	entry, _, _, err := decodeBatchCommitment(param.Commitment)
	if err != nil {
		return nil, err
	}

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	activePillars, err := context.MomentumStore().GetActivePillars()
	if err != nil {
		return nil, err
	}
	return nil, acceptBatch(context.Storage(), frontier.Height, activePillars, sendBlock.Address, entry)
}

// ============================================================================
// RelayMessage and withdrawal release
// ============================================================================

const (
	outboxWithdrawalSize = 133
	outboxKindWithdrawal = 1
	proofStepSize        = 33
)

type outboxWithdrawal struct {
	SourceContract types.Hash
	InputIndex     uint64
	OutboxIndex    uint32
	Recipient      types.Address
	AssetId        types.Hash
	Amount         *big.Int
}

// decodeOutboxWithdrawal decodes a registrable outbox message: kind 1,
// empty payload, canonical asset, non-zero amount and a recipient that
// is not an embedded contract. Layout, big-endian:
// source_contract(32) ‖ input_index(8) ‖ outbox_index(4) ‖ kind(1) ‖
// recipient(20) ‖ asset_id(32) ‖ amount(32) ‖ payload_len(4).
func decodeOutboxWithdrawal(b []byte) (*outboxWithdrawal, error) {
	if len(b) != outboxWithdrawalSize || b[44] != outboxKindWithdrawal {
		return nil, constants.ErrForbiddenParam
	}
	if binary.BigEndian.Uint32(b[129:133]) != 0 {
		return nil, constants.ErrForbiddenParam
	}
	w := &outboxWithdrawal{
		InputIndex:  binary.BigEndian.Uint64(b[32:40]),
		OutboxIndex: binary.BigEndian.Uint32(b[40:44]),
		Amount:      new(big.Int).SetBytes(b[97:129]),
	}
	copy(w.SourceContract[:], b[0:32])
	copy(w.Recipient[:], b[45:65])
	copy(w.AssetId[:], b[65:97])
	if _, err := definition.ZTSFromAssetId(w.AssetId); err != nil {
		return nil, constants.ErrForbiddenParam
	}
	if w.Amount.Sign() == 0 {
		return nil, constants.ErrForbiddenParam
	}
	// GetEmbeddedMethod gates on the same predicate and always rejects
	// an empty-data send to an embedded address, so such a release
	// could never be paid out.
	if types.IsEmbeddedAddress(w.Recipient) {
		return nil, constants.ErrForbiddenParam
	}
	return w, nil
}

// outboxProofRoot reconstructs the batch outbox root from the encoded
// message and its proof: count:u32 BE, then count steps of side:u8 ‖
// sibling:bytes32. Side 0 means the sibling is the left node, side 1
// the right node. The leaf hash is always computed from leaf.
func outboxProofRoot(leaf, proof []byte) (types.Hash, error) {
	if len(proof) < 4 {
		return types.Hash{}, constants.ErrForbiddenParam
	}
	count := uint64(binary.BigEndian.Uint32(proof[:4]))
	if count > constants.MaxMerkleProofDepth {
		return types.Hash{}, constants.ErrForbiddenParam
	}
	if uint64(len(proof)) != 4+count*proofStepSize {
		return types.Hash{}, constants.ErrForbiddenParam
	}

	h := crypto.Hash([]byte{0x00}, leaf)
	for i := uint64(0); i < count; i++ {
		step := proof[4+i*proofStepSize : 4+(i+1)*proofStepSize]
		sibling := step[1:]
		switch step[0] {
		case 0:
			h = crypto.Hash([]byte{0x01}, sibling, h)
		case 1:
			h = crypto.Hash([]byte{0x01}, h, sibling)
		default:
			return types.Hash{}, constants.ErrForbiddenParam
		}
	}
	return types.BytesToHashPanic(h), nil
}

// outboxId returns SHA3-256(domainId ‖ batchId ‖ inputIndex ‖
// outboxIndex), big-endian.
func outboxId(domainId uint32, batchId, inputIndex uint64, outboxIndex uint32) types.Hash {
	b := make([]byte, 0, 24)
	b = binary.BigEndian.AppendUint32(b, domainId)
	b = binary.BigEndian.AppendUint64(b, batchId)
	b = binary.BigEndian.AppendUint64(b, inputIndex)
	b = binary.BigEndian.AppendUint32(b, outboxIndex)
	return types.BytesToHashPanic(crypto.Hash(b))
}

// depositCreditOf returns the summary's deposit credit for assetId, or
// 0 when the summary has no entry for it.
func depositCreditOf(summary []byte, assetId types.Hash) (*big.Int, error) {
	entries, err := decodeAssetFlowSummary(summary)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.AssetId == assetId {
			return e.DepositCredit, nil
		}
	}
	return big.NewInt(0), nil
}

// registerWithdrawal registers one outbox withdrawal of a finalized
// batch: it reserves the amount in custody and appends the withdrawal
// to the domain's release queue. The checks write nothing, so a
// rejected registration records no outboxId.
func registerWithdrawal(storage db.DB, height uint64, domainId uint32, batchId uint64, message, proof []byte) error {
	w, err := decodeOutboxWithdrawal(message)
	if err != nil {
		return err
	}

	paused, err := definition.IsRelayPaused(storage, domainId)
	if err != nil {
		return err
	}
	if paused {
		return constants.ErrSettlementRelayPaused
	}

	batch, err := definition.GetBatchEntry(storage, domainId, batchId)
	if err == constants.ErrDataNonExistent {
		return constants.ErrForbiddenParam
	} else if err != nil {
		return err
	}
	if !batch.IsFinalized(height) {
		return constants.ErrForbiddenParam
	}

	root, err := outboxProofRoot(message, proof)
	if err != nil || root != batch.OutboxRoot {
		return constants.ErrForbiddenParam
	}

	id := outboxId(domainId, batchId, w.InputIndex, w.OutboxIndex)
	processed, err := definition.IsOutboxProcessed(storage, id)
	if err != nil {
		return err
	}
	if processed {
		return constants.ErrSettlementOutboxProcessed
	}

	total, err := definition.GetBatchWithdrawalTotal(storage, domainId, batchId, w.AssetId)
	if err != nil {
		return err
	}
	// A refund is runtime-emitted and bounded by the batch's deposit
	// credit. A contract withdrawal is bounded by the asset's
	// per-batch withdrawal cap.
	var running *big.Int
	var limit *big.Int
	isRefund := w.SourceContract == types.ZeroHash
	if isRefund {
		running = total.RefundAmount
		limit, err = depositCreditOf(batch.AssetFlowSummary, w.AssetId)
		if err != nil {
			return err
		}
	} else {
		running = total.ContractAmount
		config, err := definition.GetAssetConfig(storage, domainId, w.AssetId)
		if err == constants.ErrDataNonExistent {
			return constants.ErrForbiddenParam
		} else if err != nil {
			return err
		}
		limit = config.MaxBatchWithdrawal
	}
	running = new(big.Int).Add(running, w.Amount)
	if running.Cmp(limit) > 0 {
		return constants.ErrSettlementWithdrawalCapExceeded
	}

	counters, err := definition.GetConservationCounters(storage, domainId, w.AssetId)
	if err != nil {
		return err
	}
	counters.PendingWithdrawalReserve = new(big.Int).Add(counters.PendingWithdrawalReserve, w.Amount)
	if err := saveCustodyCounters(storage, counters); err != nil {
		return err
	}

	if isRefund {
		total.RefundAmount = running
	} else {
		total.ContractAmount = running
	}
	if err := total.Save(storage); err != nil {
		return err
	}
	if err := definition.SetProcessedOutbox(storage, id); err != nil {
		return err
	}
	return definition.EnqueueRelease(storage, domainId, &definition.ReleaseQueueEntry{
		Recipient: w.Recipient,
		AssetId:   w.AssetId,
		Amount:    w.Amount,
		OutboxId:  id,
	})
}

// releaseWithdrawals pays out up to constants.MaxWithdrawalsPerUpdate
// queued withdrawals of the domain in registration order, one send
// each, and stamps the domain's release rate limit.
func releaseWithdrawals(storage db.DB, height uint64, domainId uint32) ([]*nom.AccountBlock, error) {
	paused, err := definition.IsRelayPaused(storage, domainId)
	if err != nil {
		return nil, err
	}
	if paused {
		return nil, constants.ErrSettlementRelayPaused
	}

	meta, err := definition.GetReleaseQueueMeta(storage, domainId)
	if err != nil {
		return nil, err
	}
	if meta.Head == meta.Tail {
		return nil, constants.ErrNothingToWithdraw
	}

	limit, err := definition.GetReleaseRateLimit(storage, domainId)
	if err != nil {
		return nil, err
	}
	if limit.Height != 0 && height < limit.Height+constants.ReleaseIntervalMomentums {
		return nil, constants.ErrUpdateTooRecent
	}
	limit.Height = height
	if err := limit.Save(storage); err != nil {
		return nil, err
	}

	sends := make([]*nom.AccountBlock, 0, constants.MaxWithdrawalsPerUpdate)
	for i := 0; i < constants.MaxWithdrawalsPerUpdate; i++ {
		entry, err := definition.DequeueRelease(storage, domainId)
		if err == constants.ErrDataNonExistent {
			break
		} else if err != nil {
			return nil, err
		}

		counters, err := definition.GetConservationCounters(storage, domainId, entry.AssetId)
		if err != nil {
			return nil, err
		}
		counters.PendingWithdrawalReserve = new(big.Int).Sub(counters.PendingWithdrawalReserve, entry.Amount)
		counters.TotalReleased = new(big.Int).Add(counters.TotalReleased, entry.Amount)
		if err := saveCustodyCounters(storage, counters); err != nil {
			return nil, err
		}

		zts, err := definition.ZTSFromAssetId(entry.AssetId)
		if err != nil {
			return nil, err
		}
		sends = append(sends, &nom.AccountBlock{
			Address:       types.SettlementContract,
			ToAddress:     entry.Recipient,
			BlockType:     nom.BlockTypeContractSend,
			Amount:        entry.Amount,
			TokenStandard: zts,
			Data:          []byte{},
		})
	}
	return sends, nil
}

type SettlementRelayMessageParam struct {
	DomainId       uint32
	BatchId        uint64
	Message        []byte
	InclusionProof []byte
}

// SettlementRelayMessageMethod registers one withdrawal from a
// finalized batch's outbox, proven against the batch's outbox root.
type SettlementRelayMessageMethod struct{ MethodName string }

func (p *SettlementRelayMessageMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementRelayMessageMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementRelayMessageParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}
	if _, err := decodeOutboxWithdrawal(param.Message); err != nil {
		return err
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.BatchId, param.Message, param.InclusionProof)
	return err
}
func (p *SettlementRelayMessageMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementRelayMessageParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}
	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	return nil, registerWithdrawal(context.Storage(), frontier.Height, param.DomainId, param.BatchId, param.Message, param.InclusionProof)
}

// ============================================================================
// Deploy
// ============================================================================

// getLiveDeployRecord returns the pending deploy record of
// (domainId, deployer, codeHash). A record is live for exactly
// constants.DeploymentExpiryWindow heights from its start height. An
// absent or expired record returns ErrDataNonExistent.
func getLiveDeployRecord(storage db.DB, domainId uint32, deployer types.Address, codeHash types.Hash, height uint64) (*definition.DeployRecord, error) {
	record, err := definition.GetDeployRecord(storage, domainId, deployer, codeHash)
	if err != nil {
		return nil, err
	}
	if deployExpired(record.StartHeight, height) {
		return nil, constants.ErrDataNonExistent
	}
	return record, nil
}

// deployExpired reports whether an attempt started at startHeight is
// expired at height.
func deployExpired(startHeight, height uint64) bool {
	return height >= startHeight+constants.DeploymentExpiryWindow
}

// consumeDeployRecord returns and deletes the live deploy record of
// (domainId, caller, codeHash). It deletes the header and every chunk
// entry of the attempt. It returns ErrForbiddenParam, and keeps both,
// while a chunk is missing.
func consumeDeployRecord(storage db.DB, domainId uint32, caller types.Address, codeHash types.Hash, height uint64) (*definition.DeployRecord, error) {
	record, err := getLiveDeployRecord(storage, domainId, caller, codeHash, height)
	if err != nil {
		return nil, err
	}
	if record.ReceivedCount != record.ChunkCount {
		return nil, constants.ErrForbiddenParam
	}
	if err := record.Delete(storage); err != nil {
		return nil, err
	}
	if err := definition.DeleteDeployChunks(storage, record.DeployRecordKey, record.StartHeight); err != nil {
		return nil, err
	}
	return record, nil
}

// sweepExpiredDeployStarts pops at most constants.MaxDeploySweepPerStart
// expired entries from the head of the start queue. For each it deletes
// the attempt's chunk entries and, when the stored header belongs to the
// same attempt, the header. It stops at the first unexpired entry.
func sweepExpiredDeployStarts(storage db.DB, height uint64) error {
	for i := 0; i < constants.MaxDeploySweepPerStart; i++ {
		entry, err := definition.PeekDeployStart(storage)
		if err == constants.ErrDataNonExistent {
			return nil
		} else if err != nil {
			return err
		}
		if !deployExpired(entry.StartHeight, height) {
			return nil
		}
		key := definition.DeployRecordKey{DomainId: entry.DomainId, Deployer: entry.Deployer, CodeHash: entry.CodeHash}
		if err := definition.DeleteDeployChunks(storage, key, entry.StartHeight); err != nil {
			return err
		}
		record, err := definition.GetDeployRecord(storage, entry.DomainId, entry.Deployer, entry.CodeHash)
		if err == nil {
			if record.StartHeight == entry.StartHeight {
				if err := record.Delete(storage); err != nil {
					return err
				}
			}
		} else if err != constants.ErrDataNonExistent {
			return err
		}
		if _, err := definition.DequeueDeployStart(storage); err != nil {
			return err
		}
	}
	return nil
}

// chargeBytecodeFee checks that sendBlock pays exactly
// totalSize * ZnnPerByteOfBytecode in ZNN, adds the fee to
// TotalFeesCollected and returns it. It never touches the conservation
// counters. It returns ErrDataNonExistent when no Periphery config is
// stored.
func chargeBytecodeFee(storage db.DB, totalSize uint64, sendBlock *nom.AccountBlock) (*big.Int, error) {
	config, err := definition.GetPeripheryConfig(storage)
	if err != nil {
		return nil, err
	}
	fee := new(big.Int).Mul(new(big.Int).SetUint64(totalSize), config.ZnnPerByteOfBytecode)
	if err := collectFee(storage, fee, sendBlock); err != nil {
		return nil, err
	}
	return fee, nil
}

// collectFee requires the attachment to be exactly fee ZNN and adds it
// to the collected-fee counter.
func collectFee(storage db.DB, fee *big.Int, sendBlock *nom.AccountBlock) error {
	if sendBlock.TokenStandard != types.ZnnTokenStandard || sendBlock.Amount.Cmp(fee) != 0 {
		return constants.ErrInvalidTokenOrAmount
	}
	counters, err := definition.GetFeeCounters(storage)
	if err != nil {
		return err
	}
	counters.TotalFeesCollected = new(big.Int).Add(counters.TotalFeesCollected, fee)
	return counters.Save(storage)
}

type SettlementDeployStartParam struct {
	DomainId     uint32
	CodeHash     types.Hash
	MetadataHash types.Hash
	TotalSize    uint64
	ChunkCount   uint32
	Metadata     []byte
}

type SettlementDeployChunkParam struct {
	DomainId   uint32
	CodeHash   types.Hash
	ChunkIndex uint32
	ChunkHash  types.Hash
	ChunkData  []byte
}

type SettlementDeployFinalizeParam struct {
	DomainId uint32
	CodeHash types.Hash
}

// SettlementDeployContractStartMethod first sweeps expired starts, then
// opens a pending deploy record for the sender.
type SettlementDeployContractStartMethod struct{ MethodName string }

func (p *SettlementDeployContractStartMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementDeployContractStartMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementDeployStartParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}
	if len(param.Metadata) > constants.MaxContractMetadataSize || types.NewHash(param.Metadata) != param.MetadataHash {
		return constants.ErrForbiddenParam
	}
	if param.TotalSize == 0 || param.TotalSize > constants.MaxCodeSize {
		return constants.ErrForbiddenParam
	}
	if uint64(param.ChunkCount) != (param.TotalSize+constants.MaxDeployChunkData-1)/constants.MaxDeployChunkData ||
		param.ChunkCount > constants.MaxChunkCount {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.CodeHash, param.MetadataHash, param.TotalSize, param.ChunkCount, param.Metadata)
	return err
}
func (p *SettlementDeployContractStartMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementDeployStartParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	if _, err := getInputDomain(context, param.DomainId); err != nil {
		return nil, err
	}

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	storage := context.Storage()
	if _, err := getLiveDeployRecord(storage, param.DomainId, sendBlock.Address, param.CodeHash, frontier.Height); err == nil {
		return nil, constants.ErrForbiddenParam
	} else if err != constants.ErrDataNonExistent {
		return nil, err
	}

	if err := sweepExpiredDeployStarts(storage, frontier.Height); err != nil {
		return nil, err
	}

	record := &definition.DeployRecord{
		DeployRecordKey: definition.DeployRecordKey{DomainId: param.DomainId, Deployer: sendBlock.Address, CodeHash: param.CodeHash},
		MetadataHash:    param.MetadataHash,
		TotalSize:       param.TotalSize,
		ChunkCount:      param.ChunkCount,
		StartHeight:     frontier.Height,
		ReceivedCount:   0,
	}
	if err := record.Save(storage); err != nil {
		return nil, err
	}
	if err := definition.EnqueueDeployStart(storage, &definition.DeployStartQueueEntry{
		DomainId:    param.DomainId,
		Deployer:    sendBlock.Address,
		CodeHash:    param.CodeHash,
		StartHeight: frontier.Height,
	}); err != nil {
		return nil, err
	}
	if err := admitInput(storage, param.DomainId, sendBlock.Hash, types.ZeroHash, nil, nil); err != nil {
		return nil, err
	}
	return nil, nil
}

// SettlementDeployContractChunkMethod stores one chunk-hash entry for the
// sender's pending deploy record.
type SettlementDeployContractChunkMethod struct{ MethodName string }

func (p *SettlementDeployContractChunkMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementDeployContractChunkMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementDeployChunkParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}
	if len(param.ChunkData) == 0 || len(param.ChunkData) > constants.MaxDeployChunkData || types.NewHash(param.ChunkData) != param.ChunkHash {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.CodeHash, param.ChunkIndex, param.ChunkHash, param.ChunkData)
	return err
}
func (p *SettlementDeployContractChunkMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementDeployChunkParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	if _, err := getInputDomain(context, param.DomainId); err != nil {
		return nil, err
	}

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	storage := context.Storage()
	record, err := getLiveDeployRecord(storage, param.DomainId, sendBlock.Address, param.CodeHash, frontier.Height)
	if err != nil {
		return nil, err
	}

	if param.ChunkIndex >= record.ChunkCount {
		return nil, constants.ErrForbiddenParam
	}
	expected := uint64(constants.MaxDeployChunkData)
	if param.ChunkIndex == record.ChunkCount-1 {
		expected = record.TotalSize - uint64(record.ChunkCount-1)*constants.MaxDeployChunkData
	}
	if uint64(len(param.ChunkData)) != expected {
		return nil, constants.ErrForbiddenParam
	}

	chunkKey := definition.DeployChunkKey{DeployRecordKey: record.DeployRecordKey, StartHeight: record.StartHeight, ChunkIndex: param.ChunkIndex}
	if _, err := definition.GetDeployChunk(storage, chunkKey); err == nil {
		return nil, constants.ErrForbiddenParam
	} else if err != constants.ErrDataNonExistent {
		return nil, err
	}
	if err := (&definition.DeployChunk{DeployChunkKey: chunkKey, ChunkHash: param.ChunkHash}).Save(storage); err != nil {
		return nil, err
	}
	record.ReceivedCount++
	if err := record.Save(storage); err != nil {
		return nil, err
	}
	if err := admitInput(storage, param.DomainId, sendBlock.Hash, types.ZeroHash, nil, nil); err != nil {
		return nil, err
	}
	return nil, nil
}

// SettlementDeployContractFinalizeMethod consumes the sender's complete
// deploy record and charges the bytecode fee.
type SettlementDeployContractFinalizeMethod struct{ MethodName string }

func (p *SettlementDeployContractFinalizeMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementDeployContractFinalizeMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementDeployFinalizeParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.TokenStandard != types.ZnnTokenStandard || block.Amount.Sign() <= 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.CodeHash)
	return err
}

func (p *SettlementDeployContractFinalizeMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementDeployFinalizeParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	return nil, finalizeDeployRecord(context, sendBlock, param.DomainId, param.CodeHash)
}

// finalizeDeployRecord deletes the deploy record before it charges the
// fee. When the fee check or admission fails, the VM rollback restores
// the record and discards every write.
func finalizeDeployRecord(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock, domainId uint32, codeHash types.Hash) error {
	if _, err := getInputDomain(context, domainId); err != nil {
		return err
	}

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return err
	}
	storage := context.Storage()
	record, err := consumeDeployRecord(storage, domainId, sendBlock.Address, codeHash, frontier.Height)
	if err != nil {
		return err
	}
	fee, err := chargeBytecodeFee(storage, record.TotalSize, sendBlock)
	if err != nil {
		return err
	}
	return admitInput(storage, domainId, sendBlock.Hash, types.ZeroHash, nil, fee)
}

type SettlementCallL2Param struct {
	DomainId       uint32
	TargetContract types.Hash
	PlasmaLimit    uint64
	Payload        []byte
}
type SettlementUpgradeContractParam struct {
	DomainId    uint32
	ContractId  types.Hash
	NewCodeHash types.Hash
}
type SettlementTransferOwnershipParam struct {
	DomainId   uint32
	ContractId types.Hash
	NewOwner   types.Address
}
type SettlementBuyStorageParam struct {
	DomainId   uint32
	ContractId types.Hash
	Bytes      uint64
}

// SettlementCallL2Method records an L2 call, with optional value, as an
// input.
type SettlementCallL2Method struct{ MethodName string }

func (p *SettlementCallL2Method) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementCallL2Method) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementCallL2Param)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if len(param.Payload) > constants.MaxOnChainCommitmentSize || !constants.IsInputGasInBounds(param.PlasmaLimit) {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.TargetContract, param.PlasmaLimit, param.Payload)
	return err
}
func (p *SettlementCallL2Method) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementCallL2Param)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	record, err := getInputDomain(context, param.DomainId)
	if err != nil {
		return nil, err
	}
	runtimeConfig, err := definition.DecodeRuntimeConfig(record.RuntimeConfig)
	if err != nil {
		return nil, err
	}
	if uint64(len(param.Payload)) > uint64(runtimeConfig.MaxCallPayload) || param.PlasmaLimit > runtimeConfig.MaxInputGas {
		return nil, constants.ErrForbiddenParam
	}

	storage := context.Storage()
	if sendBlock.Amount.Sign() > 0 {
		assetId, err := custodyDeposit(context, param.DomainId, sendBlock)
		if err != nil {
			return nil, err
		}
		return nil, admitInput(storage, param.DomainId, sendBlock.Hash, assetId, sendBlock.Amount, nil)
	}
	return nil, admitInput(storage, param.DomainId, sendBlock.Hash, types.ZeroHash, nil, nil)
}

// SettlementUpgradeContractMethod consumes the sender's complete deploy
// record for the new code hash and charges the bytecode fee.
type SettlementUpgradeContractMethod struct{ MethodName string }

func (p *SettlementUpgradeContractMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementUpgradeContractMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementUpgradeContractParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.TokenStandard != types.ZnnTokenStandard || block.Amount.Sign() <= 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.ContractId, param.NewCodeHash)
	return err
}

// ReceiveBlock follows the same record-then-fee order as
// DeployContractFinalize.
func (p *SettlementUpgradeContractMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementUpgradeContractParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	return nil, finalizeDeployRecord(context, sendBlock, param.DomainId, param.NewCodeHash)
}

// SettlementTransferContractOwnershipMethod records an ownership
// transfer as an input. A zero new owner renounces ownership.
type SettlementTransferContractOwnershipMethod struct{ MethodName string }

func (p *SettlementTransferContractOwnershipMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementTransferContractOwnershipMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementTransferOwnershipParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.ContractId, param.NewOwner)
	return err
}
func (p *SettlementTransferContractOwnershipMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementTransferOwnershipParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	if _, err := getInputDomain(context, param.DomainId); err != nil {
		return nil, err
	}
	return nil, admitInput(context.Storage(), param.DomainId, sendBlock.Hash, types.ZeroHash, nil, nil)
}

// SettlementBuyStorageMethod charges the per-byte state fee and records
// the purchase as an input.
type SettlementBuyStorageMethod struct{ MethodName string }

func (p *SettlementBuyStorageMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementBuyStorageMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementBuyStorageParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.TokenStandard != types.ZnnTokenStandard || block.Amount.Sign() <= 0 {
		return constants.ErrInvalidTokenOrAmount
	}
	if param.Bytes == 0 {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.ContractId, param.Bytes)
	return err
}
func (p *SettlementBuyStorageMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementBuyStorageParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	record, err := getInputDomain(context, param.DomainId)
	if err != nil {
		return nil, err
	}
	runtimeConfig, err := definition.DecodeRuntimeConfig(record.RuntimeConfig)
	if err != nil {
		return nil, err
	}
	if runtimeConfig.StorageFees == definition.StorageFeesRuntime {
		return nil, constants.ErrForbiddenParam
	}

	storage := context.Storage()
	config, err := definition.GetPeripheryConfig(storage)
	if err != nil {
		return nil, err
	}
	fee := new(big.Int).Mul(new(big.Int).SetUint64(param.Bytes), config.ZnnPerByteOfState)
	if err := collectFee(storage, fee, sendBlock); err != nil {
		return nil, err
	}
	return nil, admitInput(storage, param.DomainId, sendBlock.Hash, types.ZeroHash, nil, fee)
}
