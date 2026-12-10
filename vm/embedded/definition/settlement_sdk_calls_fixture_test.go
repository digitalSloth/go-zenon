package definition_test

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"testing"

	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/dp"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
)

// TestDumpSettlementSdkFixture writes the packed calldata, the
// time-challenge params hashes and the plasma constants the TypeScript
// SDK asserts against. It runs only when SETTLEMENT_SDK_FIXTURE_OUT
// names an output file.
func TestDumpSettlementSdkFixture(t *testing.T) {
	out := os.Getenv("SETTLEMENT_SDK_FIXTURE_OUT")
	if out == "" {
		t.Skip("SETTLEMENT_SDK_FIXTURE_OUT not set")
	}

	hashA := types.NewHash([]byte("a"))
	hashB := types.NewHash([]byte("b"))
	addr := types.ParseAddressPanic("z1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqsggv2f")
	big1 := new(big.Int).Mul(big.NewInt(123456789), big.NewInt(1_000_000_000_000))
	big2 := big.NewInt(42)
	bytesA := []byte{0x01, 0x02, 0x03, 0xff}
	bytesB := []byte{}
	runtimeConfigA := (&definition.RuntimeConfig{
		MaxCallPayload: 8192, MaxInputGas: 100_000_000, MaxReturnData: 4096, MaxExecutionResult: 32768,
		MaxStateValueSize: 16384, MaxEventsPerExecution: 64, MaxEventDataSize: 1024, MaxTopicsPerEvent: 4,
		MaxOutboxPerExecution: 32, MaxChunkedPayload: 262144, StorageFees: definition.StorageFeesSettlementQuota,
	}).Encode()

	type call struct {
		Method string        `json:"method"`
		Args   []interface{} `json:"-"`
		Data   string        `json:"data"`
	}
	calls := []call{
		{Method: "Update", Args: nil},
		{Method: "CollectReward", Args: nil},
		{Method: "ReleaseWithdrawals", Args: []interface{}{uint32(7)}},
		{Method: "RegisterExecutor", Args: []interface{}{addr}},
		{Method: "SetPeripheryConfig", Args: []interface{}{big1, big2, uint64(60)}},
		{Method: "RegisterDomain", Args: []interface{}{uint32(3), uint8(0), uint8(0), hashA, runtimeConfigA, uint8(0), uint8(2), uint8(0), bytesA, bytesB, uint8(0), uint8(2), uint8(0), uint64(100800), uint64(201600)}},
		{Method: "SetDomainConfig", Args: []interface{}{uint32(3), uint64(100800), uint64(201600)}},
		{Method: "SetAssetConfig", Args: []interface{}{uint32(3), hashB, big1}},
		{Method: "SetApprovedDAModes", Args: []interface{}{uint32(3), []byte{0}}},
		{Method: "Pause", Args: []interface{}{uint32(3), true, uint8(1), false}},
		{Method: "Deposit", Args: []interface{}{uint32(3), hashA, uint64(500000)}},
		{Method: "RelayMessage", Args: []interface{}{uint32(3), uint64(9), bytesA, bytesA}},
		{Method: "ChunkedInputStart", Args: []interface{}{uint32(3), hashA, uint64(500000), hashB, uint64(40000), uint32(3)}},
		{Method: "ChunkedInputChunk", Args: []interface{}{uint32(3), hashB, uint32(2), types.NewHash(bytesA), bytesA}},
		{Method: "ChunkedInputFinalize", Args: []interface{}{uint32(3), hashB}},
		{Method: "CallL2", Args: []interface{}{uint32(3), hashA, uint64(500000), bytesA}},
		{Method: "BuyStorage", Args: []interface{}{uint32(3), hashA, uint64(1024)}},
	}
	for i := range calls {
		data, err := definition.ABISettlement.PackMethod(calls[i].Method, calls[i].Args...)
		if err != nil {
			t.Fatalf("%s: %v", calls[i].Method, err)
		}
		calls[i].Data = hex.EncodeToString(data)
	}

	registerDomainSpecHash := (&definition.DomainRecord{
		RuntimeKind: 0, GenesisStateRoot: hashA, RuntimeConfig: runtimeConfigA,
		DomainClass: 0, InputSource: 0, ExecProfile: 2, ForeignProfile: 0,
		ProfileConfig: bytesA, ChainBinding: bytesB,
	}).ComputeStfSpecHash()
	paramsHashes := map[string]string{
		"RegisterDomain":     definition.RegisterDomainParamsHash(3, registerDomainSpecHash, 100800, 201600).String(),
		"SetDomainConfig":    definition.SetDomainConfigParamsHash(3, 100800, 201600).String(),
		"SetAssetConfig":     definition.SetAssetConfigParamsHash(3, hashB, big1).String(),
		"SetApprovedDAModes": definition.SetApprovedDAModesParamsHash(3, []byte{0}).String(),
		"SetPeripheryConfig": definition.SetPeripheryConfigParamsHash(big1, big2, 60).String(),
	}

	plasma := map[string]uint64{
		"AccountBlockBasePlasma":      uint64(constants.AccountBlockBasePlasma),
		"ABByteDataPlasma":            uint64(constants.ABByteDataPlasma),
		"EmbeddedSimplePlasma":        uint64(constants.EmbeddedSimplePlasma),
		"EmbeddedWDoubleResponse":     uint64(constants.EmbeddedWDoubleResponse),
		"PlasmaPerFusionUnit":         uint64(constants.PlasmaPerFusionUnit),
		"CostPerFusionUnit":           uint64(constants.CostPerFusionUnit),
		"MaxPoWPlasmaForAccountBlock": uint64(dp.MaxPoWPlasmaForAccountBlock),
		"MinResourcePrice":            uint64(dp.MinResourcePrice),
	}

	fixture := map[string]interface{}{
		"calls":        calls,
		"paramsHashes": paramsHashes,
		"plasma":       plasma,
	}
	raw, err := json.MarshalIndent(fixture, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}
