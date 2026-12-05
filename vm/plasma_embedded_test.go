package vm

import (
	"testing"

	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/verifier"
	"github.com/zenon-network/go-zenon/vm/constants"
	"github.com/zenon-network/go-zenon/vm/vm_context"
)

type settlementPlasmaContext struct{ vm_context.AccountVmContext }

func (settlementPlasmaContext) IsAcceleratorSporkEnforced() bool        { return false }
func (settlementPlasmaContext) IsBridgeAndLiquiditySporkEnforced() bool { return false }
func (settlementPlasmaContext) IsHtlcSporkEnforced() bool               { return false }
func (settlementPlasmaContext) IsDynamicPlasmaSporkEnforced() bool      { return false }
func (settlementPlasmaContext) IsPtlcSporkEnforced() bool               { return false }
func (settlementPlasmaContext) IsOffchainExecutionSporkEnforced() bool  { return true }

func TestSettlementBasePlasmaDataLength(t *testing.T) {
	block := &nom.AccountBlock{
		ToAddress: types.SettlementContract,
		Data:      make([]byte, constants.MaxDataLength+1),
	}
	ctx := settlementPlasmaContext{}
	if _, err := GetBasePlasmaForAccountBlock(ctx, block); err != verifier.ErrABDataTooBig {
		t.Fatalf("above the limit: got %v, want %v", err, verifier.ErrABDataTooBig)
	}

	// At the limit the bytes reach method lookup and fail as an unknown selector.
	block.Data = block.Data[:constants.MaxDataLength]
	if _, err := GetBasePlasmaForAccountBlock(ctx, block); err != constants.ErrContractMethodNotFound {
		t.Fatalf("at the limit: got %v, want %v", err, constants.ErrContractMethodNotFound)
	}
}

// EmbeddedSendBasePlasma prices the argument bytes of an embedded send past
// the 4-byte selector and bounds the whole Data at MaxDataLength.
func TestEmbeddedSendBasePlasma(t *testing.T) {
	const tier = constants.EmbeddedSimplePlasma
	cases := []struct {
		dataLength int
		want       uint64
		err        error
	}{
		{0, tier, nil},
		{4, tier, nil},
		{5, tier + constants.ABByteDataPlasma, nil},
		{4 + 32, tier + 32*constants.ABByteDataPlasma, nil},
		{constants.MaxDataLength, tier + (constants.MaxDataLength-4)*constants.ABByteDataPlasma, nil},
		{constants.MaxDataLength + 1, 0, verifier.ErrABDataTooBig},
	}
	for _, c := range cases {
		got, err := EmbeddedSendBasePlasma(tier, c.dataLength)
		if err != c.err {
			t.Fatalf("data length %d: error %v, want %v", c.dataLength, err, c.err)
		}
		if got != c.want {
			t.Fatalf("data length %d: plasma %d, want %d", c.dataLength, got, c.want)
		}
	}
}
