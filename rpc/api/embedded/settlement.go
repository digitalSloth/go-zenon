package embedded

import (
	"math"

	"github.com/zenon-network/go-zenon/chain"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/rpc/api"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
	"github.com/zenon-network/go-zenon/zenon"
)

type SettlementApi struct {
	chain chain.Chain
}

func NewSettlementApi(z zenon.Zenon) *SettlementApi {
	return &SettlementApi{
		chain: z.Chain(),
	}
}

// SettlementPauseState reports each scope as in force at the frontier,
// with the height its last pause ended or ends.
type SettlementPauseState struct {
	SubmitPaused    bool   `json:"submitPaused"`
	RelayPaused     bool   `json:"relayPaused"`
	SubmitEndHeight uint64 `json:"submitEndHeight"`
	RelayEndHeight  uint64 `json:"relayEndHeight"`
}

type SettlementDomainPauseState struct {
	DomainId        uint32 `json:"domainId"`
	Status          uint8  `json:"status"`
	SubmitPaused    bool   `json:"submitPaused"`
	RelayPaused     bool   `json:"relayPaused"`
	SubmitEndHeight uint64 `json:"submitEndHeight"`
	RelayEndHeight  uint64 `json:"relayEndHeight"`
}

type SettlementInputCursor struct {
	ConsumedInputCount uint64 `json:"consumedInputCount"`
	NextBatchId        uint64 `json:"nextBatchId"`
}

type SettlementDomainInfo struct {
	DomainId            uint32                 `json:"domainId"`
	DomainClass         uint8                  `json:"domainClass"`
	RuntimeKind         uint8                  `json:"runtimeKind"`
	StfSpecHash         types.Hash             `json:"stfSpecHash"`
	GenesisStateRoot    types.Hash             `json:"genesisStateRoot"`
	RuntimeConfig       []byte                 `json:"runtimeConfig"`
	InputSource         uint8                  `json:"inputSource"`
	ExecProfile         uint8                  `json:"execProfile"`
	ForeignProfile      uint8                  `json:"foreignProfile"`
	ProfileConfig       []byte                 `json:"profileConfig"`
	ChainBinding        []byte                 `json:"chainBinding"`
	ProposerPolicy      uint8                  `json:"proposerPolicy"`
	FinalityModel       uint8                  `json:"finalityModel"`
	Status              uint8                  `json:"status"`
	BacklogSinceHeight  uint64                 `json:"backlogSinceHeight"`
	ActivationHeight    uint64                 `json:"activationHeight"`
	WithdrawalDelay     uint64                 `json:"withdrawalDelay"`
	RuntimeUpgradeDelay uint64                 `json:"runtimeUpgradeDelay"`
	ApprovedDAModes     []int                  `json:"approvedDAModes"`
	PauseState          *SettlementPauseState  `json:"pauseState"`
	InputCursor         *SettlementInputCursor `json:"inputCursor"`
	ReceivedInputCount  uint64                 `json:"receivedInputCount"`
	InputChainHead      types.Hash             `json:"inputChainHead"`
}

type SettlementBatch struct {
	DomainId          uint32     `json:"domainId"`
	BatchId           uint64     `json:"batchId"`
	ProtocolVersion   uint16     `json:"protocolVersion"`
	FirstInputSeq     uint64     `json:"firstInputSeq"`
	LastInputSeq      uint64     `json:"lastInputSeq"`
	PreStateRoot      types.Hash `json:"preStateRoot"`
	PostStateRoot     types.Hash `json:"postStateRoot"`
	ReceiptRoot       types.Hash `json:"receiptRoot"`
	OutboxRoot        types.Hash `json:"outboxRoot"`
	DaHash            types.Hash `json:"daHash"`
	DaMode            uint8      `json:"daMode"`
	ExecutorPillar    string     `json:"executorPillar"`
	SubmittedAtHeight uint64     `json:"submittedAtHeight"`
	FinalizeAtHeight  uint64     `json:"finalizeAtHeight"`
	AssetFlowSummary  []byte     `json:"assetFlowSummary"`
	FeeTotal          string     `json:"feeTotal"`
	ProofData         []byte     `json:"proofData"`
	State             uint8      `json:"state"`
	IsFinalized       bool       `json:"isFinalized"`
}

type SettlementChunkedInputRecord struct {
	DomainId        uint32        `json:"domainId"`
	Caller          types.Address `json:"caller"`
	PayloadHash     types.Hash    `json:"payloadHash"`
	TargetContract  types.Hash    `json:"targetContract"`
	PlasmaLimit     uint64        `json:"plasmaLimit"`
	TotalSize       uint64        `json:"totalSize"`
	ChunkCount      uint32        `json:"chunkCount"`
	StartHeight     uint64        `json:"startHeight"`
	ReceivedCount   uint32        `json:"receivedCount"`
	ExpiresAtHeight uint64        `json:"expiresAtHeight"`
	IsExpired       bool          `json:"isExpired"`
}

type SettlementPauseInfo struct {
	Global  *SettlementPauseState         `json:"global"`
	Domains []*SettlementDomainPauseState `json:"domains"`
}

type SettlementPeripheryConfig struct {
	ZnnPerByteOfPayload string `json:"znnPerByteOfPayload"`
	ZnnPerByteOfState   string `json:"znnPerByteOfState"`
	FallbackDelay       uint64 `json:"fallbackDelay"`
}

type SettlementExecutor struct {
	PillarName         string        `json:"pillarName"`
	ExecutorAddress    types.Address `json:"executorAddress"`
	RegistrationHeight uint64        `json:"registrationHeight"`
	Status             uint8         `json:"status"`
	TimedOut           bool          `json:"timedOut"`
	TimedOutEpoch      uint64        `json:"timedOutEpoch"`
}

type SettlementFeeEpoch struct {
	Epoch          uint64 `json:"epoch"`
	FinalityHeight uint64 `json:"finalityHeight"`
}

type SettlementFeeInfo struct {
	TotalFeesCollected    string              `json:"totalFeesCollected"`
	TotalFeesBurned       string              `json:"totalFeesBurned"`
	TotalFeesCredited     string              `json:"totalFeesCredited"`
	TotalRewardsCollected string              `json:"totalRewardsCollected"`
	PendingEpochHead      *SettlementFeeEpoch `json:"pendingEpochHead"`
}

type SettlementAssetInfo struct {
	DomainId                 uint32     `json:"domainId"`
	AssetId                  types.Hash `json:"assetId"`
	MaxBatchWithdrawal       string     `json:"maxBatchWithdrawal"`
	CumulativeDeposited      string     `json:"cumulativeDeposited"`
	CumulativeCredited       string     `json:"cumulativeCredited"`
	TotalDeposited           string     `json:"totalDeposited"`
	PendingWithdrawalReserve string     `json:"pendingWithdrawalReserve"`
	TotalReleased            string     `json:"totalReleased"`
}

type SettlementReleaseQueueEntry struct {
	RegistrationIndex uint64        `json:"registrationIndex"`
	Recipient         types.Address `json:"recipient"`
	AssetId           types.Hash    `json:"assetId"`
	Amount            string        `json:"amount"`
	OutboxId          types.Hash    `json:"outboxId"`
}

type SettlementReleaseQueue struct {
	Head  uint64                         `json:"head"`
	Tail  uint64                         `json:"tail"`
	Count int                            `json:"count"`
	List  []*SettlementReleaseQueueEntry `json:"list"`
}

type SettlementTimeChallenge struct {
	MethodName           string     `json:"methodName"`
	ParamsHash           types.Hash `json:"paramsHash"`
	ChallengeStartHeight uint64     `json:"challengeStartHeight"`
	// DueHeight is the first frontier height at which the apply passes.
	DueHeight uint64 `json:"dueHeight"`
	// ExpiresAtHeight is the first frontier height at which the apply
	// no longer passes; a call on the scope then starts a new
	// challenge. The record stays listed, with IsExpired true, until a
	// call on the scope or a covering pause set replaces it.
	ExpiresAtHeight uint64 `json:"expiresAtHeight"`
	IsExpired       bool   `json:"isExpired"`
}

type SettlementDomainInfoList struct {
	Count int                     `json:"count"`
	List  []*SettlementDomainInfo `json:"list"`
}

type SettlementBatchList struct {
	Count int                `json:"count"`
	List  []*SettlementBatch `json:"list"`
}

type SettlementChunkedInputRecordList struct {
	Count int                             `json:"count"`
	List  []*SettlementChunkedInputRecord `json:"list"`
}

type SettlementExecutorList struct {
	Count int                   `json:"count"`
	List  []*SettlementExecutor `json:"list"`
}

type SettlementTimeChallengeList struct {
	Count int                        `json:"count"`
	List  []*SettlementTimeChallenge `json:"list"`
}

func (a *SettlementApi) GetDomainInfo(domainId uint32) (*SettlementDomainInfo, error) {
	frontier, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	storage := context.Storage()
	record, err := definition.GetDomainRecord(storage, domainId)
	if err == constants.ErrDataNonExistent {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return toSettlementDomainInfo(storage, record, frontier.Height)
}

func (a *SettlementApi) GetAllDomains(pageIndex, pageSize uint32) (*SettlementDomainInfoList, error) {
	if pageSize > api.RpcMaxPageSize {
		return nil, api.ErrPageSizeParamTooBig
	}
	frontier, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	storage := context.Storage()
	count, err := definition.GetLastDomainId(storage)
	if err != nil {
		return nil, err
	}
	start, end := api.GetRange(pageIndex, pageSize, count)
	list := make([]*SettlementDomainInfo, 0)
	for i := start; i < end; i++ {
		record, err := definition.GetDomainRecord(storage, i+1)
		if err != nil {
			return nil, err
		}
		info, err := toSettlementDomainInfo(storage, record, frontier.Height)
		if err != nil {
			return nil, err
		}
		list = append(list, info)
	}
	return &SettlementDomainInfoList{Count: int(count), List: list}, nil
}

func (a *SettlementApi) GetBatch(domainId uint32, batchId uint64) (*SettlementBatch, error) {
	frontier, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	entry, err := definition.GetBatchEntry(context.Storage(), domainId, batchId)
	if err == constants.ErrDataNonExistent {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return toSettlementBatch(entry, frontier.Height), nil
}

func (a *SettlementApi) GetBatches(domainId, pageIndex, pageSize uint32) (*SettlementBatchList, error) {
	if pageSize > api.RpcMaxPageSize {
		return nil, api.ErrPageSizeParamTooBig
	}
	frontier, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	storage := context.Storage()
	cursor, err := definition.GetInputSequenceCursor(storage, domainId)
	if err != nil {
		return nil, err
	}
	count := cursor.NextBatchId
	start, end := api.GetRange(pageIndex, pageSize, pageCount(count))
	list := make([]*SettlementBatch, 0)
	for i := start; i < end; i++ {
		entry, err := definition.GetBatchEntry(storage, domainId, count-1-uint64(i))
		if err != nil {
			return nil, err
		}
		list = append(list, toSettlementBatch(entry, frontier.Height))
	}
	return &SettlementBatchList{Count: int(count), List: list}, nil
}

func (a *SettlementApi) GetChunkedInputRecord(domainId uint32, caller types.Address, payloadHash types.Hash) (*SettlementChunkedInputRecord, error) {
	frontier, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	record, err := definition.GetChunkedInputRecord(context.Storage(), domainId, caller, payloadHash)
	if err == constants.ErrDataNonExistent {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return toSettlementChunkedInputRecord(record, frontier.Height), nil
}

func (a *SettlementApi) GetChunkedInputRecordsByCaller(domainId uint32, caller types.Address, pageIndex, pageSize uint32) (*SettlementChunkedInputRecordList, error) {
	if pageSize > api.RpcMaxPageSize {
		return nil, api.ErrPageSizeParamTooBig
	}
	frontier, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	records, count, err := definition.GetChunkedInputRecordsByCallerPage(context.Storage(), domainId, caller, uint64(pageIndex)*uint64(pageSize), uint64(pageSize))
	if err != nil {
		return nil, err
	}
	list := make([]*SettlementChunkedInputRecord, 0)
	for _, record := range records {
		list = append(list, toSettlementChunkedInputRecord(record, frontier.Height))
	}
	return &SettlementChunkedInputRecordList{Count: int(count), List: list}, nil
}

// pageCount returns count, or math.MaxUint32 when count does not fit
// in 32 bits, as the list length api.GetRange pages over.
func pageCount(count uint64) uint32 {
	if count > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(count)
}

func toSettlementPauseState(state *definition.PauseState, height uint64) *SettlementPauseState {
	return &SettlementPauseState{
		SubmitPaused:    state.InForce(definition.PauseScopeSubmit, height),
		RelayPaused:     state.InForce(definition.PauseScopeRelay, height),
		SubmitEndHeight: state.EndHeight(definition.PauseScopeSubmit),
		RelayEndHeight:  state.EndHeight(definition.PauseScopeRelay),
	}
}

func (a *SettlementApi) GetPauseState() (*SettlementPauseInfo, error) {
	frontier, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	storage := context.Storage()
	global, err := definition.GetGlobalPauseState(storage)
	if err != nil {
		return nil, err
	}
	last, err := definition.GetLastDomainId(storage)
	if err != nil {
		return nil, err
	}
	domains := make([]*SettlementDomainPauseState, 0)
	for id := uint32(1); id <= last; id++ {
		record, err := definition.GetDomainRecord(storage, id)
		if err != nil {
			return nil, err
		}
		state, err := definition.GetDomainPauseState(storage, id)
		if err != nil {
			return nil, err
		}
		view := toSettlementPauseState(state, frontier.Height)
		domains = append(domains, &SettlementDomainPauseState{
			DomainId:        id,
			Status:          record.Status,
			SubmitPaused:    view.SubmitPaused,
			RelayPaused:     view.RelayPaused,
			SubmitEndHeight: view.SubmitEndHeight,
			RelayEndHeight:  view.RelayEndHeight,
		})
	}
	return &SettlementPauseInfo{
		Global:  toSettlementPauseState(global, frontier.Height),
		Domains: domains,
	}, nil
}

func (a *SettlementApi) GetPeripheryConfig() (*SettlementPeripheryConfig, error) {
	_, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	config, err := definition.GetPeripheryConfig(context.Storage())
	if err == constants.ErrDataNonExistent {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return &SettlementPeripheryConfig{
		ZnnPerByteOfPayload: config.ZnnPerByteOfPayload.String(),
		ZnnPerByteOfState:   config.ZnnPerByteOfState.String(),
		FallbackDelay:       config.FallbackDelay,
	}, nil
}

func (a *SettlementApi) GetExecutorSet() (*SettlementExecutorList, error) {
	_, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	members, err := definition.GetExecutorSet(context.Storage())
	if err != nil {
		return nil, err
	}
	list := make([]*SettlementExecutor, 0)
	for _, member := range members {
		list = append(list, &SettlementExecutor{
			PillarName:         member.PillarName,
			ExecutorAddress:    member.ExecutorAddress,
			RegistrationHeight: member.RegistrationHeight,
			Status:             member.Status,
			TimedOut:           member.TimedOut,
			TimedOutEpoch:      member.TimedOutEpoch,
		})
	}
	return &SettlementExecutorList{Count: len(list), List: list}, nil
}

func (a *SettlementApi) GetFeeInfo() (*SettlementFeeInfo, error) {
	_, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	storage := context.Storage()
	counters, err := definition.GetFeeCounters(storage)
	if err != nil {
		return nil, err
	}
	info := &SettlementFeeInfo{
		TotalFeesCollected:    counters.TotalFeesCollected.String(),
		TotalFeesBurned:       counters.TotalFeesBurned.String(),
		TotalFeesCredited:     counters.TotalFeesCredited.String(),
		TotalRewardsCollected: counters.TotalRewardsCollected.String(),
	}
	head, err := definition.GetFeeEpochQueueHead(storage)
	if err == nil {
		info.PendingEpochHead = &SettlementFeeEpoch{Epoch: head.Epoch, FinalityHeight: head.FinalityHeight}
	} else if err != constants.ErrDataNonExistent {
		return nil, err
	}
	return info, nil
}

func (a *SettlementApi) GetAssetInfo(domainId uint32, assetId types.Hash) (*SettlementAssetInfo, error) {
	_, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	storage := context.Storage()
	config, err := definition.GetAssetConfig(storage, domainId, assetId)
	if err == constants.ErrDataNonExistent {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	counters, err := definition.GetConservationCounters(storage, domainId, assetId)
	if err != nil {
		return nil, err
	}
	cumulative, err := definition.GetCumulativeDepositTotal(storage, domainId, assetId)
	if err != nil {
		return nil, err
	}
	return &SettlementAssetInfo{
		DomainId:                 domainId,
		AssetId:                  assetId,
		MaxBatchWithdrawal:       config.MaxBatchWithdrawal.String(),
		CumulativeDeposited:      cumulative.CumulativeDeposited.String(),
		CumulativeCredited:       cumulative.CumulativeCredited.String(),
		TotalDeposited:           counters.TotalDeposited.String(),
		PendingWithdrawalReserve: counters.PendingWithdrawalReserve.String(),
		TotalReleased:            counters.TotalReleased.String(),
	}, nil
}

func (a *SettlementApi) GetReleaseQueue(domainId, pageIndex, pageSize uint32) (*SettlementReleaseQueue, error) {
	if pageSize > api.RpcMaxPageSize {
		return nil, api.ErrPageSizeParamTooBig
	}
	_, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	storage := context.Storage()
	meta, err := definition.GetReleaseQueueMeta(storage, domainId)
	if err != nil {
		return nil, err
	}
	count := meta.Tail - meta.Head
	start, end := api.GetRange(pageIndex, pageSize, pageCount(count))
	list := make([]*SettlementReleaseQueueEntry, 0)
	for i := start; i < end; i++ {
		entry, err := definition.GetReleaseQueueEntry(storage, domainId, meta.Head+uint64(i))
		if err != nil {
			return nil, err
		}
		list = append(list, &SettlementReleaseQueueEntry{
			RegistrationIndex: entry.RegistrationIndex,
			Recipient:         entry.Recipient,
			AssetId:           entry.AssetId,
			Amount:            entry.Amount.String(),
			OutboxId:          entry.OutboxId,
		})
	}
	return &SettlementReleaseQueue{Head: meta.Head, Tail: meta.Tail, Count: int(count), List: list}, nil
}

func (a *SettlementApi) IsOutboxProcessed(outboxId types.Hash) (bool, error) {
	_, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return false, err
	}
	return definition.IsOutboxProcessed(context.Storage(), outboxId)
}

func (a *SettlementApi) GetTimeChallengesInfo() (*SettlementTimeChallengeList, error) {
	frontier, context, err := api.GetFrontierContext(a.chain, types.SettlementContract)
	if err != nil {
		return nil, err
	}
	challenges, err := definition.GetSettlementChallenges(context.Storage())
	if err != nil {
		return nil, err
	}
	list := make([]*SettlementTimeChallenge, 0)
	for _, challenge := range challenges {
		timing, err := definition.GetChallengeTiming(context.Storage(), challenge, frontier.Height)
		if err != nil {
			return nil, err
		}
		list = append(list, &SettlementTimeChallenge{
			MethodName:           challenge.Scope,
			ParamsHash:           challenge.ParamsHash,
			ChallengeStartHeight: challenge.StartHeight,
			DueHeight:            timing.DueHeight,
			ExpiresAtHeight:      timing.ExpiresAtHeight,
			IsExpired:            !timing.IsPending(frontier.Height),
		})
	}
	return &SettlementTimeChallengeList{Count: len(list), List: list}, nil
}

func toSettlementDomainInfo(storage db.DB, record *definition.DomainRecord, height uint64) (*SettlementDomainInfo, error) {
	config, err := definition.GetDomainConfig(storage, record.DomainId)
	if err != nil {
		return nil, err
	}
	modes, err := definition.GetApprovedDAModeSet(storage, record.DomainId)
	if err != nil {
		return nil, err
	}
	pause, err := definition.GetDomainPauseState(storage, record.DomainId)
	if err != nil {
		return nil, err
	}
	global, err := definition.GetGlobalPauseState(storage)
	if err != nil {
		return nil, err
	}
	cursor, err := definition.GetInputSequenceCursor(storage, record.DomainId)
	if err != nil {
		return nil, err
	}
	counter, err := definition.GetDomainInputCounter(storage, record.DomainId)
	if err != nil {
		return nil, err
	}
	head, err := definition.GetInputChainHead(storage, record.DomainId)
	if err != nil {
		return nil, err
	}
	info := &SettlementDomainInfo{
		DomainId:            record.DomainId,
		DomainClass:         record.DomainClass,
		RuntimeKind:         record.RuntimeKind,
		StfSpecHash:         record.StfSpecHash,
		GenesisStateRoot:    record.GenesisStateRoot,
		RuntimeConfig:       record.RuntimeConfig,
		InputSource:         record.InputSource,
		ExecProfile:         record.ExecProfile,
		ForeignProfile:      record.ForeignProfile,
		ProfileConfig:       record.ProfileConfig,
		ChainBinding:        record.ChainBinding,
		ProposerPolicy:      record.ProposerPolicy,
		FinalityModel:       record.FinalityModel,
		Status:              record.Status,
		BacklogSinceHeight:  definition.BacklogSince(record, global, pause, height),
		ActivationHeight:    record.ActivationHeight,
		WithdrawalDelay:     config.WithdrawalDelay,
		RuntimeUpgradeDelay: config.RuntimeUpgradeDelay,
		ApprovedDAModes:     make([]int, 0),
		PauseState:          toSettlementPauseState(pause, height),
		InputCursor: &SettlementInputCursor{
			ConsumedInputCount: cursor.ConsumedInputCount,
			NextBatchId:        cursor.NextBatchId,
		},
		ReceivedInputCount: counter.Count,
		InputChainHead:     head.Value,
	}
	for _, mode := range modes.Modes {
		info.ApprovedDAModes = append(info.ApprovedDAModes, int(mode))
	}
	return info, nil
}

func toSettlementBatch(entry *definition.BatchEntry, height uint64) *SettlementBatch {
	return &SettlementBatch{
		DomainId:          entry.DomainId,
		BatchId:           entry.BatchId,
		ProtocolVersion:   entry.ProtocolVersion,
		FirstInputSeq:     entry.FirstInputSeq,
		LastInputSeq:      entry.LastInputSeq,
		PreStateRoot:      entry.PreStateRoot,
		PostStateRoot:     entry.PostStateRoot,
		ReceiptRoot:       entry.ReceiptRoot,
		OutboxRoot:        entry.OutboxRoot,
		DaHash:            entry.DaHash,
		DaMode:            entry.DaMode,
		ExecutorPillar:    entry.ExecutorPillar,
		SubmittedAtHeight: entry.SubmittedAtHeight,
		FinalizeAtHeight:  entry.FinalizeAtHeight,
		AssetFlowSummary:  entry.AssetFlowSummary,
		FeeTotal:          entry.FeeTotal.String(),
		ProofData:         entry.ProofData,
		State:             entry.State,
		IsFinalized:       entry.IsFinalized(height),
	}
}

// toSettlementChunkedInputRecord applies the same expiry rule as the
// chunked-input handlers: a record expires once the height reaches
// StartHeight plus constants.ChunkedInputExpiryWindow.
func toSettlementChunkedInputRecord(record *definition.ChunkedInputRecord, height uint64) *SettlementChunkedInputRecord {
	expiresAt := record.StartHeight + constants.ChunkedInputExpiryWindow
	return &SettlementChunkedInputRecord{
		DomainId:        record.DomainId,
		Caller:          record.Caller,
		PayloadHash:     record.PayloadHash,
		TargetContract:  record.TargetContract,
		PlasmaLimit:     record.PlasmaLimit,
		TotalSize:       record.TotalSize,
		ChunkCount:      record.ChunkCount,
		StartHeight:     record.StartHeight,
		ReceivedCount:   record.ReceivedCount,
		ExpiresAtHeight: expiresAt,
		IsExpired:       height >= expiresAt,
	}
}
