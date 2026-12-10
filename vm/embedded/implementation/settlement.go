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
	return []*nom.AccountBlock{burnBlock(types.ZnnTokenStandard, burn)}
}

// burnBlock returns the send that burns amount of zts at the Token
// contract.
func burnBlock(zts types.ZenonTokenStandard, amount *big.Int) *nom.AccountBlock {
	return &nom.AccountBlock{
		Address:       types.SettlementContract,
		ToAddress:     types.TokenContract,
		BlockType:     nom.BlockTypeContractSend,
		Amount:        amount,
		TokenStandard: zts,
		Data:          definition.ABIToken.PackMethodPanic(definition.BurnMethodName),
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
		c.MaxOutboxPerExecution > constants.MaxOutboxPerExecutionCeiling ||
		c.MaxReturnData > c.MaxExecutionResult ||
		!constants.IsRuntimeValueInBounds(c.MaxExecutionResult) ||
		!constants.IsRuntimeValueInBounds(c.MaxStateValueSize) ||
		!constants.IsRuntimeValueInBounds(c.MaxEventDataSize) ||
		!constants.IsRuntimeValueInBounds(c.MaxChunkedPayload) {
		return constants.ErrForbiddenParam
	}
	if c.StorageFees != definition.StorageFeesSettlementQuota && c.StorageFees != definition.StorageFeesRuntime {
		return constants.ErrForbiddenParam
	}
	return nil
}

// settlementTimeChallenge advances scope's challenge at height. When a
// pending record (see definition.ComputeChallengeTiming) has
// paramsHash, it fails with constants.ErrTimeChallengeNotDue below the
// due height or while a covering pause is in force, and otherwise
// deletes the record and returns true. In every other case (absent,
// other params, lapsed) it saves {scope, paramsHash, height, delay} and
// returns false.
func settlementTimeChallenge(storage db.DB, height uint64, scope string, paramsHash types.Hash, delay uint64) (bool, error) {
	stored, err := definition.GetSettlementChallenge(storage, scope)
	if err != nil && err != constants.ErrDataNonExistent {
		return false, err
	}
	if err == nil && stored.ParamsHash == paramsHash {
		timing, err := definition.GetChallengeTiming(storage, stored, height)
		if err != nil {
			return false, err
		}
		if timing.IsPending(height) {
			if timing.Paused || height < timing.DueHeight {
				return false, constants.ErrTimeChallengeNotDue
			}
			if err := stored.Delete(storage); err != nil {
				return false, err
			}
			return true, nil
		}
	}
	challenge := &definition.SettlementChallenge{
		Scope:       scope,
		ParamsHash:  paramsHash,
		StartHeight: height,
		Delay:       delay,
	}
	return false, challenge.Save(storage)
}

// challengePending reports whether scope has a stored challenge that
// is pending at height.
func challengePending(storage db.DB, scope string, height uint64) (bool, error) {
	stored, err := definition.GetSettlementChallenge(storage, scope)
	if err == constants.ErrDataNonExistent {
		return false, nil
	} else if err != nil {
		return false, err
	}
	timing, err := definition.GetChallengeTiming(storage, stored, height)
	if err != nil {
		return false, err
	}
	return timing.IsPending(height), nil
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
		param.FinalityModel != definition.FinalityModelDelay {
		return constants.ErrForbiddenParam
	}
	if param.ProposerPolicy != definition.ProposerPolicySingle && param.ProposerPolicy != definition.ProposerPolicyRoundRobin {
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
		ProposerPolicy:   param.ProposerPolicy,
		FinalityModel:    param.FinalityModel,
		Status:           param.Status,
	}
	candidate.StfSpecHash = candidate.ComputeStfSpecHash()

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}

	if param.DomainId == next {
		if param.ProposerPolicy == definition.ProposerPolicySingle {
			set, err := definition.GetExecutorSet(context.Storage())
			if err != nil {
				return nil, err
			}
			activePillars, err := context.MomentumStore().GetActivePillars()
			if err != nil {
				return nil, err
			}
			activeMembers := 0
			for _, member := range set {
				if isActiveMember(member, activePillars) {
					activeMembers++
				}
			}
			if activeMembers > 1 {
				return nil, constants.ErrForbiddenParam
			}
		}
		record := candidate
		record.ActivationHeight = frontier.Height
		config := &definition.DomainConfig{
			DomainId:            param.DomainId,
			WithdrawalDelay:     param.WithdrawalDelay,
			RuntimeUpgradeDelay: param.RuntimeUpgradeDelay,
		}
		runtimeConfig, err := definition.DecodeRuntimeConfig(param.RuntimeConfig)
		if err != nil {
			return nil, err
		}
		common.DealWithErr(record.Save(context.Storage()))
		common.DealWithErr(config.Save(context.Storage()))
		common.DealWithErr(definition.RaisePeakMaxOutboxPerExecution(context.Storage(), param.DomainId, runtimeConfig.MaxOutboxPerExecution))
		common.DealWithErr((&definition.ApprovedDAModeSet{DomainId: param.DomainId, Modes: []byte{definition.DAModeBestEffort}}).Save(context.Storage()))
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

	// max_state_value_size is the one runtimeConfig field that never
	// moves down: stored state values may already be as large as it.
	storedConfig, err := definition.DecodeRuntimeConfig(record.RuntimeConfig)
	if err != nil {
		return nil, err
	}
	newConfig, err := definition.DecodeRuntimeConfig(param.RuntimeConfig)
	if err != nil {
		return nil, err
	}
	if newConfig.MaxStateValueSize < storedConfig.MaxStateValueSize {
		return nil, constants.ErrForbiddenParam
	}

	specChanged := candidate.StfSpecHash != record.StfSpecHash
	statusChanged := param.Status != record.Status
	if !specChanged && !statusChanged {
		return nil, constants.ErrForbiddenParam
	}

	if specChanged {
		configPending, err := challengePending(context.Storage(), fmt.Sprintf("%s/%d", definition.SettlementSetDomainConfigMethodName, param.DomainId), frontier.Height)
		if err != nil {
			return nil, err
		}
		if configPending {
			return nil, constants.ErrForbiddenParam
		}
	}

	// Status never enters a time challenge and applies on every call that
	// returns without error.
	if record.Status == definition.DomainStatusPaused && param.Status == definition.DomainStatusActive {
		record.ActivationHeight = frontier.Height
	}
	record.Status = param.Status

	if specChanged {
		paramsHash := definition.RegisterDomainParamsHash(param.DomainId, candidate.StfSpecHash, param.WithdrawalDelay, param.RuntimeUpgradeDelay)
		completed, err := settlementTimeChallenge(context.Storage(), frontier.Height, fmt.Sprintf("%s/%d", p.MethodName, param.DomainId), paramsHash, config.RuntimeUpgradeDelay)
		if err != nil {
			return nil, err
		}
		// a new challenge applies only the status
		if completed {
			record.RuntimeConfig = param.RuntimeConfig
			record.StfSpecHash = candidate.StfSpecHash
			common.DealWithErr(definition.RaisePeakMaxOutboxPerExecution(context.Storage(), param.DomainId, newConfig.MaxOutboxPerExecution))
		}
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
	stored, err := definition.GetDomainConfig(context.Storage(), param.DomainId)
	if err != nil {
		return nil, err
	}
	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	runtimePending, err := challengePending(context.Storage(), fmt.Sprintf("%s/%d", definition.SettlementRegisterDomainMethodName, param.DomainId), frontier.Height)
	if err != nil {
		return nil, err
	}
	if runtimePending {
		return nil, constants.ErrForbiddenParam
	}

	// A lowered delay takes effect only after its old value.
	delay := constants.MinSoftDelay
	if param.RuntimeUpgradeDelay < stored.RuntimeUpgradeDelay {
		delay = max(delay, stored.RuntimeUpgradeDelay)
	}
	if param.WithdrawalDelay < stored.WithdrawalDelay {
		delay = max(delay, stored.WithdrawalDelay)
	}

	paramsHash := definition.SetDomainConfigParamsHash(param.DomainId, param.WithdrawalDelay, param.RuntimeUpgradeDelay)
	completed, err := settlementTimeChallenge(context.Storage(), frontier.Height, fmt.Sprintf("%s/%d", p.MethodName, param.DomainId), paramsHash, delay)
	if err != nil {
		return nil, err
	}
	if !completed {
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
	// Raising the cap waits for the administrator delay.
	delay := constants.MinSoftDelay
	stored, err := definition.GetAssetConfig(context.Storage(), param.DomainId, param.AssetId)
	if err == nil {
		if param.MaxBatchWithdrawal.Cmp(stored.MaxBatchWithdrawal) < 0 {
			return nil, constants.ErrForbiddenParam
		}
		if param.MaxBatchWithdrawal.Cmp(stored.MaxBatchWithdrawal) > 0 {
			delay = constants.MinAdministratorDelay
		}
	} else if err != constants.ErrDataNonExistent {
		return nil, err
	}
	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}

	paramsHash := definition.SetAssetConfigParamsHash(param.DomainId, param.AssetId, param.MaxBatchWithdrawal)
	scope := fmt.Sprintf("%s/%d/%s", p.MethodName, param.DomainId, param.AssetId.String())
	completed, err := settlementTimeChallenge(context.Storage(), frontier.Height, scope, paramsHash, delay)
	if err != nil {
		return nil, err
	}
	if !completed {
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

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	paramsHash := definition.SetApprovedDAModesParamsHash(param.DomainId, param.Modes)
	completed, err := settlementTimeChallenge(context.Storage(), frontier.Height, fmt.Sprintf("%s/%d", p.MethodName, param.DomainId), paramsHash, constants.MinSoftDelay)
	if err != nil {
		return nil, err
	}
	if !completed {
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

// deleteLapsedChallenges deletes every stored challenge that the pause
// target covers and that is not pending at height. A global target
// covers every challenge and a domain target covers the challenges of
// that domain. A pause set therefore never makes a lapsed challenge
// pending again. It reads the pause records before the new pause is
// written.
func deleteLapsedChallenges(storage db.DB, param *SettlementPauseParam, height uint64) error {
	challenges, err := definition.GetSettlementChallenges(storage)
	if err != nil {
		return err
	}
	for _, challenge := range challenges {
		if !param.IsGlobal {
			if id, ok := definition.ChallengeDomainId(challenge.Scope); !ok || id != param.DomainId {
				continue
			}
		}
		timing, err := definition.GetChallengeTiming(storage, challenge, height)
		if err != nil {
			return err
		}
		if !timing.IsPending(height) {
			if err := challenge.Delete(storage); err != nil {
				return err
			}
		}
	}
	return nil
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

	if !param.IsGlobal {
		if _, err := getRegisteredDomain(context, param.DomainId); err != nil {
			return nil, err
		}
	}
	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	height := frontier.Height

	global, err := definition.GetGlobalPauseState(context.Storage())
	if err != nil {
		return nil, err
	}
	target := global
	covering := []*definition.PauseState{global}
	if !param.IsGlobal {
		target, err = definition.GetDomainPauseState(context.Storage(), param.DomainId)
		if err != nil {
			return nil, err
		}
		covering = append(covering, target)
	}

	if param.Active {
		for _, state := range covering {
			if state.InForce(param.Scope, height) {
				return nil, constants.ErrForbiddenParam
			}
			if end := state.EndHeight(param.Scope); end != 0 && end <= height && height < end+constants.PauseCooldown {
				return nil, constants.ErrForbiddenParam
			}
		}
	} else if !target.InForce(param.Scope, height) {
		return nil, constants.ErrForbiddenParam
	}

	if param.Active {
		if err := deleteLapsedChallenges(context.Storage(), param, height); err != nil {
			return nil, err
		}
	}

	switch param.Scope {
	case definition.PauseScopeSubmit:
		target.SubmitPaused = param.Active
		target.SubmitHeight = height
	case definition.PauseScopeRelay:
		target.RelayPaused = param.Active
		target.RelayHeight = height
	}

	if param.IsGlobal {
		common.DealWithErr(target.SaveGlobal(context.Storage()))
	} else {
		common.DealWithErr(target.SaveDomain(context.Storage(), param.DomainId))
	}
	return nil, nil
}

// ============================================================================
// Executor registration, periphery config, fee settlement
// ============================================================================

// activeExecutorPillar returns the ACTIVE executor-set member of set whose
// executor address is caller; otherwise constants.ErrPermissionDenied.
func activeExecutorPillar(set []*definition.ExecutorSetMember, activePillars []*definition.PillarInfo, caller types.Address) (*definition.ExecutorSetMember, error) {
	for _, member := range set {
		if member.ExecutorAddress == caller && isActiveMember(member, activePillars) {
			return member, nil
		}
	}
	return nil, constants.ErrPermissionDenied
}

// isActiveMember reports whether m's status is ExecutorStatusActive and
// its pillar is in activePillars.
func isActiveMember(m *definition.ExecutorSetMember, activePillars []*definition.PillarInfo) bool {
	if m.Status != definition.ExecutorStatusActive {
		return false
	}
	for _, pillar := range activePillars {
		if pillar.Name == m.PillarName {
			return true
		}
	}
	return false
}

// ProposerPrimary returns primary(domainId, epoch) =
// eligible[(epoch + domainId) mod len(eligible)]. eligible is the ACTIVE
// members of set that are not timed-out at epoch, in set order, or every
// ACTIVE member when all of them are timed-out. It returns nil when no
// member is ACTIVE. set must be in storage-key order, as GetExecutorSet
// returns it.
func ProposerPrimary(set []*definition.ExecutorSetMember, activePillars []*definition.PillarInfo, domainId uint32, epoch uint64) *definition.ExecutorSetMember {
	var active, eligible []*definition.ExecutorSetMember
	for _, member := range set {
		if !isActiveMember(member, activePillars) {
			continue
		}
		active = append(active, member)
		if !member.IsTimedOut(epoch) {
			eligible = append(eligible, member)
		}
	}
	if len(eligible) == 0 {
		eligible = active
	}
	if len(eligible) == 0 {
		return nil
	}
	return eligible[(epoch+uint64(domainId))%uint64(len(eligible))]
}

// checkProposerEntitlement checks that pillar may submit record's next
// batch at height: it is the primary, or the fallback is open. It
// returns the primary the batch marks timed-out, or nil when it marks
// nobody. The primary is marked only when it has held the role for the
// fallback delay: the time since the latest of the backlog start, the
// start of the epoch and the last change to the rotation. The backlog
// start moves to the end of every PAUSE_SUBMIT that has ended since
// (definition.BacklogSince). It writes nothing.
func checkProposerEntitlement(storage db.DB, set []*definition.ExecutorSetMember, record *definition.DomainRecord, height uint64, activePillars []*definition.PillarInfo, pillar string) (*definition.ExecutorSetMember, error) {
	primary := ProposerPrimary(set, activePillars, record.DomainId, feeEpochOf(height))
	if primary != nil && primary.PillarName == pillar {
		return nil, nil
	}
	config, err := definition.GetPeripheryConfig(storage)
	if err == constants.ErrDataNonExistent {
		return nil, constants.ErrPermissionDenied
	} else if err != nil {
		return nil, err
	}
	global, err := definition.GetGlobalPauseState(storage)
	if err != nil {
		return nil, err
	}
	domain, err := definition.GetDomainPauseState(storage, record.DomainId)
	if err != nil {
		return nil, err
	}
	backlogSince := definition.BacklogSince(record, global, domain, height)
	if backlogSince == 0 || height < backlogSince ||
		height-backlogSince < config.FallbackDelay {
		return nil, constants.ErrPermissionDenied
	}
	if height-record.ActivationHeight < constants.DomainActivationGrace {
		return nil, nil
	}
	tenureStart := max(backlogSince, height/constants.FeeEpochMomentums*constants.FeeEpochMomentums)
	changed, err := definition.GetRotationChangedHeight(storage)
	if err != nil {
		return nil, err
	}
	tenureStart = max(tenureStart, changed)
	if height < tenureStart || height-tenureStart < config.FallbackDelay {
		return nil, nil
	}
	return primary, nil
}

func feeEpochOf(height uint64) uint64 {
	return height / constants.FeeEpochMomentums
}

// accrueBatchFees adds fee, capped at the collected fees not yet
// accrued, to the pending amount of
// (feeEpochOf(entry.SubmittedAtHeight), entry.ExecutorPillar) and to
// TotalFeesAccrued, and queues that epoch. Every burned or credited fee
// was accrued first, so the cap keeps
// TotalFeesBurned + TotalFeesCredited <= TotalFeesCollected whatever fee
// the commitment claims.
func accrueBatchFees(storage db.DB, entry *definition.BatchEntry, fee *big.Int) error {
	epoch := feeEpochOf(entry.SubmittedAtHeight)

	counters, err := definition.GetFeeCounters(storage)
	if err != nil {
		return err
	}
	amount := new(big.Int).Sub(counters.TotalFeesCollected, counters.TotalFeesAccrued)
	if fee.Cmp(amount) < 0 {
		amount.Set(fee)
	}

	if amount.Sign() > 0 {
		pending, err := definition.GetPendingFee(storage, epoch, entry.ExecutorPillar)
		if err != nil {
			return err
		}
		pending.Amount.Add(pending.Amount, amount)
		if err := pending.Save(storage); err != nil {
			return err
		}
		counters.TotalFeesAccrued.Add(counters.TotalFeesAccrued, amount)
		if err := counters.Save(storage); err != nil {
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
// globally, or the guard would break.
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
	paused, err := definition.IsRelayPausedGlobally(storage, height)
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

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	paused, err := definition.IsRelayPausedGlobally(context.Storage(), frontier.Height)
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

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.ExecutorAddress)
	return err
}

// ReceiveBlock registers or replaces the executor address of the pillar
// whose producer address sends the call. The pillar keeps its
// timed-out mark. Only a call that adds a member records a rotation
// change: members are ordered by pillar name, not by executor address.
func (p *SettlementRegisterExecutorMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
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
	var pillarName string
	for _, pillar := range activePillars {
		if pillar.BlockProducingAddress == sendBlock.Address {
			pillarName = pillar.Name
			break
		}
	}
	if pillarName == "" {
		return nil, constants.ErrPermissionDenied
	}

	set, err := definition.GetExecutorSet(context.Storage())
	if err != nil {
		return nil, err
	}
	var member *definition.ExecutorSetMember
	for _, existing := range set {
		if existing.PillarName == pillarName {
			member = existing
		} else if existing.ExecutorAddress == param.ExecutorAddress {
			return nil, constants.ErrForbiddenParam
		}
	}
	isNew := member == nil
	if isNew {
		member = new(definition.ExecutorSetMember)
	}

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	member.PillarName = pillarName
	member.ExecutorAddress = param.ExecutorAddress
	member.RegistrationHeight = frontier.Height
	member.Status = definition.ExecutorStatusActive
	common.DealWithErr(member.Save(context.Storage()))
	if isNew {
		common.DealWithErr(definition.SetRotationChangedHeight(context.Storage(), frontier.Height))
	}
	return nil, nil
}

// ============================================================================
// SetPeripheryConfig
// ============================================================================

type SettlementPeripheryConfigParam struct {
	ZnnPerByteOfPayload *big.Int
	ZnnPerByteOfState   *big.Int
	FallbackDelay       uint64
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

	if !constants.IsZnnPerByteOfPayloadInBounds(param.ZnnPerByteOfPayload) ||
		!constants.IsZnnPerByteOfStateInBounds(param.ZnnPerByteOfState) ||
		!constants.IsFallbackDelayInBounds(param.FallbackDelay) {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.ZnnPerByteOfPayload, param.ZnnPerByteOfState, param.FallbackDelay)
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

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	paramsHash := definition.SetPeripheryConfigParamsHash(param.ZnnPerByteOfPayload, param.ZnnPerByteOfState, param.FallbackDelay)
	completed, err := settlementTimeChallenge(context.Storage(), frontier.Height, p.MethodName, paramsHash, constants.MinSoftDelay)
	if err != nil {
		return nil, err
	}
	if !completed {
		return nil, nil
	}

	config := &definition.PeripheryConfig{
		ZnnPerByteOfPayload: param.ZnnPerByteOfPayload,
		ZnnPerByteOfState:   param.ZnnPerByteOfState,
		FallbackDelay:       param.FallbackDelay,
	}
	common.DealWithErr(config.Save(context.Storage()))
	return nil, nil
}

// ============================================================================
// Deposit
// ============================================================================

// getInputDomain returns the record of the domain an input method
// addresses. It returns ErrForbiddenParam when the domain is not
// registered, ErrSettlementSubmitPaused when PAUSE_SUBMIT is in force
// at height globally or for the domain, and ErrForbiddenParam when its
// status is DomainStatusPaused unless admitWhenPaused: such a call is
// not an input. Admin methods keep using getRegisteredDomain, which
// accepts a paused domain.
func getInputDomain(context vm_context.AccountVmContext, domainId uint32, height uint64, admitWhenPaused bool) (*definition.DomainRecord, error) {
	record, err := getRegisteredDomain(context, domainId)
	if err != nil {
		return nil, err
	}
	submitPaused, err := definition.IsSubmitPaused(context.Storage(), domainId, height)
	if err != nil {
		return nil, err
	}
	if submitPaused {
		return nil, constants.ErrSettlementSubmitPaused
	}
	if record.Status == definition.DomainStatusPaused && !admitWhenPaused {
		return nil, constants.ErrForbiddenParam
	}
	return record, nil
}

// admitInput folds an accepted input of domainId into the domain's
// input chain from the receive's frontier momentum and the send, and
// stores the per-input record under the next ordinal of the domain's
// input sequence. It also adds a positive amount to the (domainId,
// assetId) cumulative deposit total and advances the global counter.
// Callers run it only after every receive check has passed. A nil
// amount or fee is zero; an input without a deposit passes
// types.ZeroHash and nil. encoding is the input's canonical encoding.
// Admitting to an empty backlog starts the domain's fallback clock at
// the receive height.
// For an embedded receive the frontier momentum is the momentum that
// confirmed the send: consensus fixes the receive's
// MomentumAcknowledged to it. Embedded receives drain the sequencer in
// the order momenta confirmed their sends, so momentum.Height never
// falls below the height stored for the domain's last admitted input.
// A lower height is refused with ErrSettlementInputMomentumOrder, so
// the receive rolls back and no ordinal repeats.
func admitInput(storage db.DB, momentum *nom.Momentum, domainId uint32, sendBlock *nom.AccountBlock, encoding []byte, assetId types.Hash, amount, fee *big.Int) error {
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

	domain, err := definition.GetDomainRecord(storage, domainId)
	if err != nil {
		return err
	}
	momentumOrdinal := uint32(0)
	lastHeight, lastOrdinal, err := definition.GetLastInputMomentum(storage, domainId)
	if err == nil {
		if momentum.Height < lastHeight {
			return constants.ErrSettlementInputMomentumOrder
		}
		if momentum.Height == lastHeight {
			momentumOrdinal = lastOrdinal + 1
		}
	} else if err != constants.ErrDataNonExistent {
		return err
	}
	head, err := definition.GetInputChainHead(storage, domainId)
	if err != nil {
		return err
	}
	domainCounter, err := definition.GetDomainInputCounter(storage, domainId)
	if err != nil {
		return err
	}
	head.Value = definition.NextInputChainValue(head.Value, &definition.InputRecord{
		InputEncoding:        encoding,
		GlobalInputIndex:     counter.Count,
		MomentumInputOrdinal: momentumOrdinal,
		MomentumHeight:       momentum.Height,
		MomentumTime:         momentum.TimestampUnix,
		MomentumHash:         momentum.Hash,
		L1Sender:             sendBlock.Address,
		UsedPlasma:           sendBlock.TotalPlasma,
		Fee:                  fee,
		RuntimeConfigHash:    types.NewHash(domain.RuntimeConfig),
	})

	ordinal := &definition.DomainInputOrdinal{
		DomainId:               domainId,
		Ordinal:                domainCounter.Count,
		GlobalInputIndex:       counter.Count,
		SourceAccountBlockHash: sendBlock.Hash,
		InputChainValueAfter:   head.Value,
	}
	if err := ordinal.Save(storage); err != nil {
		return err
	}
	domainCounter.Count++
	if err := domainCounter.Save(storage); err != nil {
		return err
	}
	if err := head.Save(storage); err != nil {
		return err
	}
	if err := definition.SetLastInputMomentum(storage, domainId, momentum.Height, momentumOrdinal); err != nil {
		return err
	}
	if domain.BacklogSinceHeight == 0 {
		domain.BacklogSinceHeight = momentum.Height
		if err := domain.Save(storage); err != nil {
			return err
		}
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

// creditDeposits returns the domain's cumulative deposit totals for
// each asset the summary credits, with the credit added to
// CumulativeCredited. It returns ErrSettlementInvalidAssetFlow when any
// would exceed CumulativeDeposited. It writes nothing.
func creditDeposits(storage db.DB, domainId uint32, summary []byte) ([]*definition.CumulativeDepositTotal, error) {
	entries, err := decodeAssetFlowSummary(summary)
	if err != nil {
		return nil, err
	}

	totals := make([]*definition.CumulativeDepositTotal, 0, len(entries))
	for _, entry := range entries {
		if entry.DepositCredit.Sign() == 0 {
			continue
		}
		total, err := definition.GetCumulativeDepositTotal(storage, domainId, entry.AssetId)
		if err != nil {
			return nil, err
		}
		total.CumulativeCredited = new(big.Int).Add(total.CumulativeCredited, entry.DepositCredit)
		if total.CumulativeCredited.Cmp(total.CumulativeDeposited) > 0 {
			return nil, constants.ErrSettlementInvalidAssetFlow
		}
		totals = append(totals, total)
	}
	return totals, nil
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

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	record, err := getInputDomain(context, param.DomainId, frontier.Height, false)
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

	encoding := depositInputEncoding(sendBlock.Hash, param, assetId, sendBlock.Amount)
	if err := admitInput(storage, frontier, param.DomainId, sendBlock, encoding, assetId, sendBlock.Amount, nil); err != nil {
		return nil, err
	}
	return nil, nil
}

// ============================================================================
// SubmitBatch
// ============================================================================

const (
	commitmentSummaryOffset = 223 // the asset flow summary's u32 count
	commitmentSummaryBody   = 227 // its first entry
	commitmentTailLen       = 36  // feeTotal and the proofData length
	commitmentMinLen        = commitmentSummaryBody + commitmentTailLen
)

// decodeBatchCommitment decodes a big-endian protocol_version 2 batch
// commitment: protocol_version, outbox_version, damode_version (u16
// each), domainId (u32), batchId, firstInputSeq, lastInputSeq (u64),
// five 32-byte hashes (preStateRoot, postStateRoot, receiptRoot,
// outboxRoot, DAHash), DAMode (u8), executorId (20 bytes),
// submittedAtHeight (u64), the asset flow summary, feeTotal (u256) and
// a u32 proofData length that must be 0. It rejects any other
// protocol_version before reading another field, an outbox_version or
// damode_version other than the pinned ones, a non-empty proofData and
// trailing bytes. It returns the entry, the executorId and the wire
// submittedAtHeight, and checks neither of the last two.
func decodeBatchCommitment(b []byte) (*definition.BatchEntry, types.Address, uint64, error) {
	var executor types.Address
	if len(b) < 2 || binary.BigEndian.Uint16(b[0:2]) != constants.SettlementProtocolVersion {
		return nil, executor, 0, constants.ErrForbiddenParam
	}
	if len(b) < 6 ||
		binary.BigEndian.Uint16(b[2:4]) != constants.SettlementOutboxVersion ||
		binary.BigEndian.Uint16(b[4:6]) != constants.SettlementDAModeVersion {
		return nil, executor, 0, constants.ErrForbiddenParam
	}
	if len(b) < commitmentMinLen {
		return nil, executor, 0, constants.ErrForbiddenParam
	}

	entry := &definition.BatchEntry{
		BatchEntryKey: definition.BatchEntryKey{
			DomainId: binary.BigEndian.Uint32(b[6:10]),
			BatchId:  binary.BigEndian.Uint64(b[10:18]),
		},
		ProtocolVersion: binary.BigEndian.Uint16(b[0:2]),
		FirstInputSeq:   binary.BigEndian.Uint64(b[18:26]),
		LastInputSeq:    binary.BigEndian.Uint64(b[26:34]),
		DaMode:          b[194],
		ProofData:       []byte{},
	}
	hashes := []*types.Hash{
		&entry.PreStateRoot, &entry.PostStateRoot, &entry.ReceiptRoot,
		&entry.OutboxRoot, &entry.DaHash,
	}
	for i, h := range hashes {
		copy(h[:], b[34+32*i:66+32*i])
	}
	copy(executor[:], b[195:215])
	submittedAtHeight := binary.BigEndian.Uint64(b[215:223])

	n := uint64(binary.BigEndian.Uint32(b[commitmentSummaryOffset:commitmentSummaryBody]))
	if n > constants.MaxAssetsPerBatch || uint64(len(b)-commitmentSummaryBody) < n*assetFlowEntrySize {
		return nil, executor, 0, constants.ErrSettlementInvalidAssetFlow
	}
	summaryEnd := commitmentSummaryBody + int(n)*assetFlowEntrySize
	entry.AssetFlowSummary = b[commitmentSummaryOffset:summaryEnd]
	if _, err := decodeAssetFlowSummary(entry.AssetFlowSummary); err != nil {
		return nil, executor, 0, err
	}

	rest := b[summaryEnd:]
	if len(rest) != commitmentTailLen || binary.BigEndian.Uint32(rest[32:36]) != 0 {
		return nil, executor, 0, constants.ErrForbiddenParam
	}
	entry.FeeTotal = new(big.Int).SetBytes(rest[:32])
	return entry, executor, submittedAtHeight, nil
}

// collectBatchInputs returns the domain's per-input records from
// ordinal startOrdinal through the one whose global index is
// lastInputSeq. The first must have global index firstInputSeq. It
// returns ErrForbiddenParam when the range is not a contiguous run of
// the domain's received inputs or holds more than MaxBatchInputs.
func collectBatchInputs(storage db.DB, domainId uint32, startOrdinal, firstInputSeq, lastInputSeq uint64) ([]*definition.DomainInputOrdinal, error) {
	counter, err := definition.GetDomainInputCounter(storage, domainId)
	if err != nil {
		return nil, err
	}

	inputs := make([]*definition.DomainInputOrdinal, 0, constants.MaxBatchInputs)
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
		inputs = append(inputs, o)
		if g == lastInputSeq {
			return inputs, nil
		}
	}
	return nil, constants.ErrForbiddenParam
}

// acceptBatch validates entry against the domain state and, when every
// check passes, stores it, advances the domain cursor, deletes the
// per-input records of the inputs it consumes, adds its deposit credits
// to the cumulative totals and accrues its feeTotal. It checks the
// caller's entitlement and updates the domain's backlog clock and the
// timed-out marks. The checks write nothing, so a rejected batch
// changes no state.
func acceptBatch(storage db.DB, height uint64, activePillars []*definition.PillarInfo, caller types.Address, entry *definition.BatchEntry) error {
	paused, err := definition.IsSubmitPaused(storage, entry.DomainId, height)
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

	set, err := definition.GetExecutorSet(storage)
	if err != nil {
		return err
	}
	submitter, err := activeExecutorPillar(set, activePillars, caller)
	if err != nil {
		return err
	}
	pillar := submitter.PillarName
	toMark, err := checkProposerEntitlement(storage, set, record, height, activePillars, pillar)
	if err != nil {
		return err
	}
	counter, err := definition.GetDomainInputCounter(storage, entry.DomainId)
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
	totals, err := creditDeposits(storage, entry.DomainId, entry.AssetFlowSummary)
	if err != nil {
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
	for _, input := range inputs {
		if err := input.Delete(storage); err != nil {
			return err
		}
	}
	for _, total := range totals {
		if err := total.Save(storage); err != nil {
			return err
		}
	}
	if err := cursor.Save(storage); err != nil {
		return err
	}
	if counter.Count > cursor.ConsumedInputCount {
		record.BacklogSinceHeight = height
	} else {
		record.BacklogSinceHeight = 0
	}
	if err := record.Save(storage); err != nil {
		return err
	}
	if toMark != nil || submitter.IsTimedOut(feeEpochOf(height)) {
		if err := definition.SetRotationChangedHeight(storage, height); err != nil {
			return err
		}
	}
	if toMark != nil {
		toMark.TimedOut = true
		toMark.TimedOutEpoch = feeEpochOf(height)
		if err := toMark.Save(storage); err != nil {
			return err
		}
	}
	if submitter.TimedOut {
		submitter.TimedOut = false
		submitter.TimedOutEpoch = 0
		if err := submitter.Save(storage); err != nil {
			return err
		}
	}
	return accrueBatchFees(storage, entry, entry.FeeTotal)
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
	outboxBurnSize       = 113
	outboxKindWithdrawal = 1
	outboxKindBurn       = 2
	proofStepSize        = 33
)

type outboxMessage struct {
	SourceContract types.Hash
	InputIndex     uint64
	OutboxIndex    uint32
	Kind           uint8
	Recipient      types.Address // zero for a burn
	AssetId        types.Hash
	Amount         *big.Int
}

// decodeOutboxMessage decodes a relayable outbox message: a kind 1
// withdrawal or a kind 2 burn, each with an empty payload, a canonical
// asset and a non-zero amount. A withdrawal recipient is not an
// embedded contract. Layout, big-endian:
// source_contract(32) ‖ input_index(8) ‖ outbox_index(4) ‖ kind(1) ‖
// then for kind 1: recipient(20) ‖ asset_id(32) ‖ amount(32) ‖
// payload_len(4), and for kind 2: asset_id(32) ‖ amount(32) ‖
// payload_len(4).
func decodeOutboxMessage(b []byte) (*outboxMessage, error) {
	if len(b) < 45 {
		return nil, constants.ErrForbiddenParam
	}
	m := &outboxMessage{
		InputIndex:  binary.BigEndian.Uint64(b[32:40]),
		OutboxIndex: binary.BigEndian.Uint32(b[40:44]),
		Kind:        b[44],
	}
	copy(m.SourceContract[:], b[0:32])
	switch m.Kind {
	case outboxKindWithdrawal:
		if len(b) != outboxWithdrawalSize {
			return nil, constants.ErrForbiddenParam
		}
		if binary.BigEndian.Uint32(b[129:133]) != 0 {
			return nil, constants.ErrForbiddenParam
		}
		copy(m.Recipient[:], b[45:65])
		copy(m.AssetId[:], b[65:97])
		m.Amount = new(big.Int).SetBytes(b[97:129])
	case outboxKindBurn:
		if len(b) != outboxBurnSize {
			return nil, constants.ErrForbiddenParam
		}
		if binary.BigEndian.Uint32(b[109:113]) != 0 {
			return nil, constants.ErrForbiddenParam
		}
		copy(m.AssetId[:], b[45:77])
		m.Amount = new(big.Int).SetBytes(b[77:109])
	default:
		return nil, constants.ErrForbiddenParam
	}
	if _, err := definition.ZTSFromAssetId(m.AssetId); err != nil {
		return nil, constants.ErrForbiddenParam
	}
	if m.Amount.Sign() == 0 {
		return nil, constants.ErrForbiddenParam
	}
	// GetEmbeddedMethod gates on the same predicate and always rejects
	// an empty-data send to an embedded address, so such a release
	// could never be paid out.
	if m.Kind == outboxKindWithdrawal && types.IsEmbeddedAddress(m.Recipient) {
		return nil, constants.ErrForbiddenParam
	}
	return m, nil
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

// relayOutboxMessage relays one outbox message of a finalized batch.
// A withdrawal reserves the amount in custody and joins the domain's
// release queue. A burn raises TotalReleased and returns the send that
// burns the asset at the Token contract, skipping the queue. The checks
// write nothing, so a rejected relay records no outboxId and returns no
// blocks.
func relayOutboxMessage(storage db.DB, height uint64, domainId uint32, batchId uint64, message, proof []byte) ([]*nom.AccountBlock, error) {
	w, err := decodeOutboxMessage(message)
	if err != nil {
		return nil, err
	}

	paused, err := definition.IsRelayPaused(storage, domainId, height)
	if err != nil {
		return nil, err
	}
	if paused {
		return nil, constants.ErrSettlementRelayPaused
	}

	batch, err := definition.GetBatchEntry(storage, domainId, batchId)
	if err == constants.ErrDataNonExistent {
		return nil, constants.ErrForbiddenParam
	} else if err != nil {
		return nil, err
	}
	if !batch.IsFinalized(height) {
		return nil, constants.ErrForbiddenParam
	}
	if w.InputIndex < batch.FirstInputSeq || w.InputIndex > batch.LastInputSeq {
		return nil, constants.ErrForbiddenParam
	}
	// The highest max_outbox_per_execution the domain has held bounds
	// outbox_index, so lowering the field never strands a leaf of a batch
	// accepted under the higher value. The index equal to the peak is the
	// refund slot.
	peak, err := definition.GetPeakMaxOutboxPerExecution(storage, domainId)
	if err != nil {
		return nil, err
	}
	if w.OutboxIndex > uint32(peak) {
		return nil, constants.ErrForbiddenParam
	}

	root, err := outboxProofRoot(message, proof)
	if err != nil || root != batch.OutboxRoot {
		return nil, constants.ErrForbiddenParam
	}

	id := outboxId(domainId, batchId, w.InputIndex, w.OutboxIndex)
	processed, err := definition.IsOutboxProcessed(storage, id)
	if err != nil {
		return nil, err
	}
	if processed {
		return nil, constants.ErrSettlementOutboxProcessed
	}

	total, err := definition.GetBatchWithdrawalTotal(storage, domainId, batchId, w.AssetId)
	if err != nil {
		return nil, err
	}
	// A refund is runtime-emitted and bounded by the batch's deposit
	// credit. A contract withdrawal is bounded by the asset's
	// per-batch withdrawal cap.
	var running *big.Int
	var limit *big.Int
	isRefund := w.Kind == outboxKindWithdrawal && w.SourceContract == types.ZeroHash
	if isRefund {
		running = total.RefundAmount
		limit, err = depositCreditOf(batch.AssetFlowSummary, w.AssetId)
		if err != nil {
			return nil, err
		}
	} else {
		running = total.ContractAmount
		config, err := definition.GetAssetConfig(storage, domainId, w.AssetId)
		if err == constants.ErrDataNonExistent {
			return nil, constants.ErrForbiddenParam
		} else if err != nil {
			return nil, err
		}
		limit = config.MaxBatchWithdrawal
	}
	running = new(big.Int).Add(running, w.Amount)
	if running.Cmp(limit) > 0 {
		return nil, constants.ErrSettlementWithdrawalCapExceeded
	}

	counters, err := definition.GetConservationCounters(storage, domainId, w.AssetId)
	if err != nil {
		return nil, err
	}
	if w.Kind == outboxKindBurn {
		counters.TotalReleased = new(big.Int).Add(counters.TotalReleased, w.Amount)
	} else {
		counters.PendingWithdrawalReserve = new(big.Int).Add(counters.PendingWithdrawalReserve, w.Amount)
	}
	if err := saveCustodyCounters(storage, counters); err != nil {
		return nil, err
	}

	if isRefund {
		total.RefundAmount = running
	} else {
		total.ContractAmount = running
	}
	if err := total.Save(storage); err != nil {
		return nil, err
	}
	if err := definition.SetProcessedOutbox(storage, id); err != nil {
		return nil, err
	}
	if w.Kind == outboxKindBurn {
		zts, err := definition.ZTSFromAssetId(w.AssetId)
		if err != nil {
			return nil, err
		}
		return []*nom.AccountBlock{burnBlock(zts, w.Amount)}, nil
	}
	return nil, definition.EnqueueRelease(storage, domainId, &definition.ReleaseQueueEntry{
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
	paused, err := definition.IsRelayPaused(storage, domainId, height)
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

// SettlementRelayMessageMethod relays one withdrawal or burn from a
// finalized batch's outbox, proven against the batch's outbox root.
type SettlementRelayMessageMethod struct{ MethodName string }

func (p *SettlementRelayMessageMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedWWithdraw, nil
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
	if _, err := decodeOutboxMessage(param.Message); err != nil {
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
	return relayOutboxMessage(context.Storage(), frontier.Height, param.DomainId, param.BatchId, param.Message, param.InclusionProof)
}

// ============================================================================
// Chunked input
// ============================================================================

// getLiveChunkedInputRecord returns the pending chunked-input record of
// (domainId, caller, payloadHash). A record is live for exactly
// constants.ChunkedInputExpiryWindow heights from its start height. An
// absent or expired record returns ErrDataNonExistent.
func getLiveChunkedInputRecord(storage db.DB, domainId uint32, caller types.Address, payloadHash types.Hash, height uint64) (*definition.ChunkedInputRecord, error) {
	record, err := definition.GetChunkedInputRecord(storage, domainId, caller, payloadHash)
	if err != nil {
		return nil, err
	}
	if chunkedInputExpired(record.StartHeight, height) {
		return nil, constants.ErrDataNonExistent
	}
	return record, nil
}

// chunkedInputExpired reports whether an attempt started at startHeight
// is expired at height.
func chunkedInputExpired(startHeight, height uint64) bool {
	return height >= startHeight+constants.ChunkedInputExpiryWindow
}

// consumeChunkedInputRecord returns and deletes the live chunked-input
// record of (domainId, caller, payloadHash), with the hash of its chunk
// hashes in index order. It deletes the header and every chunk entry of
// the attempt. It returns ErrForbiddenParam, and keeps both, while a
// chunk is missing.
func consumeChunkedInputRecord(storage db.DB, domainId uint32, caller types.Address, payloadHash types.Hash, height uint64) (*definition.ChunkedInputRecord, types.Hash, error) {
	record, err := getLiveChunkedInputRecord(storage, domainId, caller, payloadHash, height)
	if err != nil {
		return nil, types.ZeroHash, err
	}
	if record.ReceivedCount != record.ChunkCount {
		return nil, types.ZeroHash, constants.ErrForbiddenParam
	}
	chunksHash, err := record.ChunksHash(storage)
	if err != nil {
		return nil, types.ZeroHash, err
	}
	if err := record.Delete(storage); err != nil {
		return nil, types.ZeroHash, err
	}
	if err := definition.DeleteChunkedInputChunks(storage, record.ChunkedInputRecordKey, record.StartHeight); err != nil {
		return nil, types.ZeroHash, err
	}
	return record, chunksHash, nil
}

// sweepExpiredChunkedInputStarts pops at most
// constants.MaxChunkSweepPerStart expired entries from the head of the
// start queue. For each it deletes the attempt's chunk entries and, when
// the stored header belongs to the same attempt, the header. It stops at
// the first unexpired entry.
func sweepExpiredChunkedInputStarts(storage db.DB, height uint64) error {
	for i := 0; i < constants.MaxChunkSweepPerStart; i++ {
		entry, err := definition.PeekChunkedInputStart(storage)
		if err == constants.ErrDataNonExistent {
			return nil
		} else if err != nil {
			return err
		}
		if !chunkedInputExpired(entry.StartHeight, height) {
			return nil
		}
		key := definition.ChunkedInputRecordKey{DomainId: entry.DomainId, Caller: entry.Caller, PayloadHash: entry.PayloadHash}
		if err := definition.DeleteChunkedInputChunks(storage, key, entry.StartHeight); err != nil {
			return err
		}
		record, err := definition.GetChunkedInputRecord(storage, entry.DomainId, entry.Caller, entry.PayloadHash)
		if err == nil {
			if record.StartHeight == entry.StartHeight {
				if err := record.Delete(storage); err != nil {
					return err
				}
			}
		} else if err != constants.ErrDataNonExistent {
			return err
		}
		if _, err := definition.DequeueChunkedInputStart(storage); err != nil {
			return err
		}
	}
	return nil
}

// chargePayloadFee checks that sendBlock pays exactly
// totalSize * ZnnPerByteOfPayload in ZNN, adds the fee to
// TotalFeesCollected and returns it. It never touches the conservation
// counters. It returns ErrDataNonExistent when no Periphery config is
// stored.
func chargePayloadFee(storage db.DB, totalSize uint64, sendBlock *nom.AccountBlock) (*big.Int, error) {
	config, err := definition.GetPeripheryConfig(storage)
	if err != nil {
		return nil, err
	}
	fee := new(big.Int).Mul(new(big.Int).SetUint64(totalSize), config.ZnnPerByteOfPayload)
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

type SettlementChunkedInputStartParam struct {
	DomainId       uint32
	TargetContract types.Hash
	PlasmaLimit    uint64
	PayloadHash    types.Hash
	TotalSize      uint64
	ChunkCount     uint32
}

type SettlementChunkedInputChunkParam struct {
	DomainId    uint32
	PayloadHash types.Hash
	ChunkIndex  uint32
	ChunkHash   types.Hash
	ChunkData   []byte
}

type SettlementChunkedInputFinalizeParam struct {
	DomainId    uint32
	PayloadHash types.Hash
}

// SettlementChunkedInputStartMethod first sweeps expired starts, then
// opens a pending chunked-input record for the sender; it is not an
// input.
type SettlementChunkedInputStartMethod struct{ MethodName string }

func (p *SettlementChunkedInputStartMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementChunkedInputStartMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementChunkedInputStartParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}
	if param.TotalSize == 0 || param.TotalSize > math.MaxUint32 {
		return constants.ErrForbiddenParam
	}
	if uint64(param.ChunkCount) != (param.TotalSize+constants.MaxChunkData-1)/constants.MaxChunkData {
		return constants.ErrForbiddenParam
	}
	if !constants.IsInputGasInBounds(param.PlasmaLimit) {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.TargetContract, param.PlasmaLimit, param.PayloadHash, param.TotalSize, param.ChunkCount)
	return err
}
func (p *SettlementChunkedInputStartMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementChunkedInputStartParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	domain, err := getInputDomain(context, param.DomainId, frontier.Height, false)
	if err != nil {
		return nil, err
	}
	runtimeConfig, err := definition.DecodeRuntimeConfig(domain.RuntimeConfig)
	if err != nil {
		return nil, err
	}
	if param.TotalSize > uint64(runtimeConfig.MaxChunkedPayload) || param.PlasmaLimit > runtimeConfig.MaxInputGas {
		return nil, constants.ErrForbiddenParam
	}

	storage := context.Storage()
	if _, err := getLiveChunkedInputRecord(storage, param.DomainId, sendBlock.Address, param.PayloadHash, frontier.Height); err == nil {
		return nil, constants.ErrForbiddenParam
	} else if err != constants.ErrDataNonExistent {
		return nil, err
	}

	if err := sweepExpiredChunkedInputStarts(storage, frontier.Height); err != nil {
		return nil, err
	}

	record := &definition.ChunkedInputRecord{
		ChunkedInputRecordKey: definition.ChunkedInputRecordKey{DomainId: param.DomainId, Caller: sendBlock.Address, PayloadHash: param.PayloadHash},
		TargetContract:        param.TargetContract,
		PlasmaLimit:           param.PlasmaLimit,
		TotalSize:             param.TotalSize,
		ChunkCount:            param.ChunkCount,
		StartHeight:           frontier.Height,
		ReceivedCount:         0,
	}
	if err := record.Save(storage); err != nil {
		return nil, err
	}
	if err := definition.EnqueueChunkedInputStart(storage, &definition.ChunkedInputStartQueueEntry{
		DomainId:    param.DomainId,
		Caller:      sendBlock.Address,
		PayloadHash: param.PayloadHash,
		StartHeight: frontier.Height,
	}); err != nil {
		return nil, err
	}
	return nil, nil
}

// SettlementChunkedInputChunkMethod stores one chunk-hash entry for the
// sender's pending chunked-input record; it is not an input.
type SettlementChunkedInputChunkMethod struct{ MethodName string }

func (p *SettlementChunkedInputChunkMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementChunkedInputChunkMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementChunkedInputChunkParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.Amount.Sign() != 0 {
		return constants.ErrInvalidTokenOrAmount
	}
	if len(param.ChunkData) == 0 || len(param.ChunkData) > constants.MaxChunkData || types.NewHash(param.ChunkData) != param.ChunkHash {
		return constants.ErrForbiddenParam
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.PayloadHash, param.ChunkIndex, param.ChunkHash, param.ChunkData)
	return err
}
func (p *SettlementChunkedInputChunkMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementChunkedInputChunkParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	if _, err := getInputDomain(context, param.DomainId, frontier.Height, false); err != nil {
		return nil, err
	}

	storage := context.Storage()
	record, err := getLiveChunkedInputRecord(storage, param.DomainId, sendBlock.Address, param.PayloadHash, frontier.Height)
	if err != nil {
		return nil, err
	}

	if param.ChunkIndex >= record.ChunkCount {
		return nil, constants.ErrForbiddenParam
	}
	expected := uint64(constants.MaxChunkData)
	if param.ChunkIndex == record.ChunkCount-1 {
		expected = record.TotalSize - uint64(record.ChunkCount-1)*constants.MaxChunkData
	}
	if uint64(len(param.ChunkData)) != expected {
		return nil, constants.ErrForbiddenParam
	}

	chunkKey := definition.ChunkedInputChunkKey{ChunkedInputRecordKey: record.ChunkedInputRecordKey, StartHeight: record.StartHeight, ChunkIndex: param.ChunkIndex}
	if _, err := definition.GetChunkedInputChunk(storage, chunkKey); err == nil {
		return nil, constants.ErrForbiddenParam
	} else if err != constants.ErrDataNonExistent {
		return nil, err
	}
	if err := (&definition.ChunkedInputChunk{ChunkedInputChunkKey: chunkKey, ChunkHash: param.ChunkHash}).Save(storage); err != nil {
		return nil, err
	}
	record.ReceivedCount++
	if err := record.Save(storage); err != nil {
		return nil, err
	}
	return nil, nil
}

// SettlementChunkedInputFinalizeMethod consumes the sender's complete
// chunked-input record, charges the payload fee and admits the input.
type SettlementChunkedInputFinalizeMethod struct{ MethodName string }

func (p *SettlementChunkedInputFinalizeMethod) GetPlasma(plasmaTable *constants.PlasmaTable) (uint64, error) {
	return plasmaTable.EmbeddedSimple, nil
}
func (p *SettlementChunkedInputFinalizeMethod) ValidateSendBlock(block *nom.AccountBlock) error {
	var err error
	param := new(SettlementChunkedInputFinalizeParam)

	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, block.Data); err != nil {
		return constants.ErrUnpackError
	}

	if block.TokenStandard != types.ZnnTokenStandard || block.Amount.Sign() <= 0 {
		return constants.ErrInvalidTokenOrAmount
	}

	block.Data, err = definition.ABISettlement.PackMethod(p.MethodName, param.DomainId, param.PayloadHash)
	return err
}

// ReceiveBlock deletes the record before it charges the fee. When a
// bound, the fee check or admission fails, the VM rollback restores the
// record and discards every write.
func (p *SettlementChunkedInputFinalizeMethod) ReceiveBlock(context vm_context.AccountVmContext, sendBlock *nom.AccountBlock) ([]*nom.AccountBlock, error) {
	if err := p.ValidateSendBlock(sendBlock); err != nil {
		return nil, err
	}

	param := new(SettlementChunkedInputFinalizeParam)
	if err := definition.ABISettlement.UnpackMethod(param, p.MethodName, sendBlock.Data); err != nil {
		return nil, err
	}

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	domain, err := getInputDomain(context, param.DomainId, frontier.Height, false)
	if err != nil {
		return nil, err
	}
	runtimeConfig, err := definition.DecodeRuntimeConfig(domain.RuntimeConfig)
	if err != nil {
		return nil, err
	}

	storage := context.Storage()
	record, chunksHash, err := consumeChunkedInputRecord(storage, param.DomainId, sendBlock.Address, param.PayloadHash, frontier.Height)
	if err != nil {
		return nil, err
	}
	if record.PlasmaLimit > runtimeConfig.MaxInputGas || record.TotalSize > uint64(runtimeConfig.MaxChunkedPayload) {
		return nil, constants.ErrForbiddenParam
	}
	fee, err := chargePayloadFee(storage, record.TotalSize, sendBlock)
	if err != nil {
		return nil, err
	}
	return nil, admitInput(storage, frontier, param.DomainId, sendBlock, record.InputEncoding(sendBlock.Hash, chunksHash), types.ZeroHash, nil, fee)
}

type SettlementCallL2Param struct {
	DomainId       uint32
	TargetContract types.Hash
	PlasmaLimit    uint64
	Payload        []byte
}
type SettlementBuyStorageParam struct {
	DomainId   uint32
	ContractId types.Hash
	Bytes      uint64
}

// callL2InputEncoding returns input_kind ‖ sourceHash ‖ target_contract
// ‖ plasma_limit (u64 BE) ‖ deposit_asset ‖ deposit_amount (u256 BE) ‖
// payload (u32 BE length, then the bytes). A value-less call passes
// types.ZeroHash and nil.
func callL2InputEncoding(sourceHash types.Hash, param *SettlementCallL2Param, assetId types.Hash, amount *big.Int) []byte {
	return common.JoinBytes(
		[]byte{definition.InputKindCallL2},
		sourceHash.Bytes(),
		param.TargetContract.Bytes(),
		common.Uint64ToBytes(param.PlasmaLimit),
		assetId.Bytes(),
		common.BigIntToBytes(amount),
		common.Uint32ToBytes(uint32(len(param.Payload))),
		param.Payload,
	)
}

// depositInputEncoding returns input_kind ‖ sourceHash ‖
// target_contract ‖ plasma_limit (u64 BE) ‖ deposit_asset ‖
// deposit_amount (u256 BE).
func depositInputEncoding(sourceHash types.Hash, param *SettlementDepositParam, assetId types.Hash, amount *big.Int) []byte {
	return common.JoinBytes(
		[]byte{definition.InputKindDeposit},
		sourceHash.Bytes(),
		param.TargetContract.Bytes(),
		common.Uint64ToBytes(param.PlasmaLimit),
		assetId.Bytes(),
		common.BigIntToBytes(amount),
	)
}

// buyStorageInputEncoding returns input_kind ‖ sourceHash ‖ contract_id
// ‖ bytes (u64 BE).
func buyStorageInputEncoding(sourceHash types.Hash, param *SettlementBuyStorageParam) []byte {
	return common.JoinBytes(
		[]byte{definition.InputKindBuyStorage},
		sourceHash.Bytes(),
		param.ContractId.Bytes(),
		common.Uint64ToBytes(param.Bytes),
	)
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

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	record, err := getInputDomain(context, param.DomainId, frontier.Height, sendBlock.Amount.Sign() == 0)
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
	assetId, amount := types.ZeroHash, (*big.Int)(nil)
	if sendBlock.Amount.Sign() > 0 {
		if assetId, err = custodyDeposit(context, param.DomainId, sendBlock); err != nil {
			return nil, err
		}
		amount = sendBlock.Amount
	}
	encoding := callL2InputEncoding(sendBlock.Hash, param, assetId, amount)
	return nil, admitInput(storage, frontier, param.DomainId, sendBlock, encoding, assetId, amount, nil)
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

	frontier, err := context.GetFrontierMomentum()
	if err != nil {
		return nil, err
	}
	record, err := getInputDomain(context, param.DomainId, frontier.Height, false)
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
	return nil, admitInput(storage, frontier, param.DomainId, sendBlock, buyStorageInputEncoding(sendBlock.Hash, param), types.ZeroHash, nil, fee)
}
