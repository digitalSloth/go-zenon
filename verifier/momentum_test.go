package verifier

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

	"github.com/pkg/errors"

	"github.com/zenon-network/go-zenon/chain"
	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/chain/store"
	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/types"
	"github.com/zenon-network/go-zenon/consensus"
	"github.com/zenon-network/go-zenon/dp"
	"github.com/zenon-network/go-zenon/vm/embedded/definition"
)

// stubMomentumStore satisfies store.Momentum by embedding a nil interface and
// overriding only the methods content() exercises.
type stubMomentumStore struct {
	store.Momentum
}

func (*stubMomentumStore) GetFrontierAccountBlock(types.Address) (*nom.AccountBlock, error) {
	return nil, nil
}

func (*stubMomentumStore) GetMomentumByHash(types.Hash) (*nom.Momentum, error) {
	return &nom.Momentum{Version: 1}, nil
}

func (*stubMomentumStore) GetPlasmaVariables() (*definition.PlasmaVariables, error) {
	return &definition.PlasmaVariables{
		MaxBasePlasmaInMomentum: 1_000_000_000,
		FusedPlasmaTarget:       21000,
		PowPlasmaTarget:         21000,
		MaxPriceChangePercent:   10,
		PriceChangeDenominator:  20,
	}, nil
}

// tinyBudgetMomentumStore caps MaxBasePlasmaInMomentum at exactly one
// user block's worth of plasma, so the derived content-size bound is 1.
type tinyBudgetMomentumStore struct {
	stubMomentumStore
}

func (*tinyBudgetMomentumStore) GetPlasmaVariables() (*definition.PlasmaVariables, error) {
	return &definition.PlasmaVariables{MaxBasePlasmaInMomentum: 21000}, nil
}

// A momentum content header with no matching entry in the prefetched
// account-blocks must be rejected with an error, not dereference a nil block.
func TestRawMomentumVerifier_Content_MissingAccountBlock_ReturnsError(t *testing.T) {
	address := types.ParseAddressPanic("z1qph8dkja68pg3g6j4spwk9re0kjdkul0amwqnt")
	headerHash := types.NewHash([]byte("header"))
	blockHash := types.NewHash([]byte("different-block"))

	momentum := &nom.Momentum{
		Content: nom.MomentumContent{
			{
				Address: address,
				HashHeight: types.HashHeight{
					Hash:   headerHash,
					Height: 1,
				},
			},
		},
	}
	accountBlocks := []*nom.AccountBlock{
		{
			Address: address,
			Hash:    blockHash,
			Height:  1,
		},
	}

	rmv := &rawMomentumVerifier{
		momentum:      momentum,
		accountBlocks: accountBlocks,
		momentumStore: &stubMomentumStore{},
	}

	err := rmv.content(false)
	if err == nil {
		t.Fatal("expected an error for a content header missing its account block, got nil")
	}
}

// A momentum content header must not be satisfied by more than one prefetched
// account-block, or dynamic-plasma price accounting could count it more than once.
func TestRawMomentumVerifier_Content_DuplicateAccountBlock_ReturnsError(t *testing.T) {
	address := types.ParseAddressPanic("z1qph8dkja68pg3g6j4spwk9re0kjdkul0amwqnt")
	blockHash := types.NewHash([]byte("block"))

	momentum := &nom.Momentum{
		Content: nom.MomentumContent{
			{
				Address: address,
				HashHeight: types.HashHeight{
					Hash:   blockHash,
					Height: 1,
				},
			},
		},
	}
	block := &nom.AccountBlock{
		Address: address,
		Hash:    blockHash,
		Height:  1,
	}
	accountBlocks := []*nom.AccountBlock{block, block}

	rmv := &rawMomentumVerifier{
		momentum:      momentum,
		accountBlocks: accountBlocks,
		momentumStore: &stubMomentumStore{},
	}

	err := rmv.content(true)
	if err == nil {
		t.Fatal("expected an error for a duplicated prefetched account-block, got nil")
	}
}

// Two content headers pointing at the same identifier must not both resolve to the
// same prefetched account-block, even when a distinct filler block keeps the
// lookup and content sizes equal.
func TestRawMomentumVerifier_Content_DuplicateContentHeader_ReturnsError(t *testing.T) {
	address := types.PlasmaContract
	blockAHash := types.NewHash([]byte("block-a"))
	blockBHash := types.NewHash([]byte("block-b"))

	header := types.AccountHeader{
		Address: address,
		HashHeight: types.HashHeight{
			Hash:   blockAHash,
			Height: 1,
		},
	}
	momentum := &nom.Momentum{
		Content: nom.MomentumContent{&header, &header},
	}
	// Batched contract sends skip chain-order validation, isolating the lookup-consumption check.
	accountBlocks := []*nom.AccountBlock{
		{BlockType: nom.BlockTypeContractSend, Address: address, Hash: blockAHash, Height: 1},
		{Address: address, Hash: blockBHash, Height: 2},
	}

	rmv := &rawMomentumVerifier{
		momentum:      momentum,
		accountBlocks: accountBlocks,
		momentumStore: &stubMomentumStore{},
	}

	err := rmv.content(false)
	if err == nil {
		t.Fatal("expected an error for duplicate content headers resolving to the same account block, got nil")
	}
}

// A content header must be rejected if its address doesn't match the address of the
// prefetched account-block sharing its hash/height identifier.
func TestRawMomentumVerifier_Content_AddressMismatch_ReturnsError(t *testing.T) {
	headerAddress := types.ParseAddressPanic("z1qph8dkja68pg3g6j4spwk9re0kjdkul0amwqnt")
	blockAddress := types.ParseAddressPanic("z1qqmqp40duzvtxvg7dwxph7724mq63t3mru297p")
	blockHash := types.NewHash([]byte("block"))

	momentum := &nom.Momentum{
		Content: nom.MomentumContent{
			{
				Address: headerAddress,
				HashHeight: types.HashHeight{
					Hash:   blockHash,
					Height: 1,
				},
			},
		},
	}
	accountBlocks := []*nom.AccountBlock{
		{Address: blockAddress, Hash: blockHash, Height: 1},
	}

	rmv := &rawMomentumVerifier{
		momentum:      momentum,
		accountBlocks: accountBlocks,
		momentumStore: &stubMomentumStore{},
	}

	err := rmv.content(false)
	if err == nil {
		t.Fatal("expected an error for a content header address mismatching its account block, got nil")
	}
}

// content() must recompute a block's price from the injected canonical base
// plasma rather than trusting the wire BasePlasma, so a momentum whose prices
// were derived by a byzantine producer from a forged wire value is rejected.
func TestRawMomentumVerifier_Content_ForgedBasePlasma_ReturnsError(t *testing.T) {
	const (
		canonical = uint64(21000)
		forged    = uint64(100000)
	)

	address := types.ParseAddressPanic("z1qph8dkja68pg3g6j4spwk9re0kjdkul0amwqnt")
	blockHash := types.NewHash([]byte("block"))

	block := &nom.AccountBlock{
		Address:     address,
		Hash:        blockHash,
		Height:      1,
		Difficulty:  0,
		BasePlasma:  forged,
		FusedPlasma: canonical,
	}

	momentum := &nom.Momentum{
		Version: 2,
		Content: nom.MomentumContent{
			{
				Address: address,
				HashHeight: types.HashHeight{
					Hash:   blockHash,
					Height: 1,
				},
			},
		},
	}

	config := &definition.PlasmaVariables{
		MaxBasePlasmaInMomentum: 1_000_000_000,
		FusedPlasmaTarget:       canonical,
		PowPlasmaTarget:         canonical,
		MaxPriceChangePercent:   10,
		PriceChangeDenominator:  20,
	}

	// The prices a byzantine producer would have derived from the forged wire
	// BasePlasma.
	forgedBlock := &nom.AccountBlock{
		Address:     address,
		Hash:        blockHash,
		Height:      1,
		Difficulty:  0,
		BasePlasma:  forged,
		FusedPlasma: canonical,
	}
	byzantinePlasma := dp.NewDynamicPlasma(&nom.Momentum{Version: 1}, config)
	byzantineBasePlasma := types.BasePlasma{Fusion: 0, Pow: 0}
	byzantineBasePlasma.Add(byzantinePlasma.ComputeBasePlasma(forgedBlock))
	momentum.NextFusionPrice = byzantinePlasma.NextFusionPrice(byzantineBasePlasma.Fusion)
	momentum.NextWorkPrice = byzantinePlasma.NextWorkPrice(byzantineBasePlasma.Pow)

	accountBlocks := []*nom.AccountBlock{block}

	rmv := &rawMomentumVerifier{
		momentum:      momentum,
		accountBlocks: accountBlocks,
		momentumStore: &stubMomentumStore{},
		chain:         nil,
		canonicalBasePlasma: func(chain.Chain, *nom.AccountBlock) (uint64, error) {
			return canonical, nil
		},
	}

	err := rmv.content(true)
	if err == nil {
		t.Fatal("expected an error for a momentum whose prices were derived from a forged wire base plasma, got nil")
	}
}

// content() must not mutate the caller's account-block: it recomputes
// canonical base plasma into a local copy for its own price checks, but
// the BasePlasma field on the block the caller passed in (part of
// detailed.AccountBlocks) must be left exactly as received.
func TestRawMomentumVerifier_Content_DoesNotMutateInputBlock(t *testing.T) {
	const (
		wireBasePlasma = uint64(999999) // deliberately different from canonical
		canonical      = uint64(21000)  // matches stubMomentumStore's FusedPlasmaTarget/PowPlasmaTarget
	)

	address := types.ParseAddressPanic("z1qph8dkja68pg3g6j4spwk9re0kjdkul0amwqnt")
	blockHash := types.NewHash([]byte("block"))

	block := &nom.AccountBlock{
		Address:     address,
		Hash:        blockHash,
		Height:      1,
		Difficulty:  0,
		BasePlasma:  wireBasePlasma,
		FusedPlasma: canonical,
	}

	momentum := &nom.Momentum{
		Version: 2,
		Content: nom.MomentumContent{
			{
				Address: address,
				HashHeight: types.HashHeight{
					Hash:   blockHash,
					Height: 1,
				},
			},
		},
	}

	config := &definition.PlasmaVariables{
		MaxBasePlasmaInMomentum: 1_000_000_000,
		FusedPlasmaTarget:       canonical,
		PowPlasmaTarget:         canonical,
		MaxPriceChangePercent:   10,
		PriceChangeDenominator:  20,
	}

	// What content() itself computes internally once fixed to use the
	// canonical value rather than the wire one.
	honestBlock := &nom.AccountBlock{
		Address:     address,
		Hash:        blockHash,
		Height:      1,
		Difficulty:  0,
		BasePlasma:  canonical,
		FusedPlasma: canonical,
	}
	honestPlasma := dp.NewDynamicPlasma(&nom.Momentum{Version: 1}, config)
	honestBasePlasma := types.BasePlasma{Fusion: 0, Pow: 0}
	honestBasePlasma.Add(honestPlasma.ComputeBasePlasma(honestBlock))
	momentum.NextFusionPrice = honestPlasma.NextFusionPrice(honestBasePlasma.Fusion)
	momentum.NextWorkPrice = honestPlasma.NextWorkPrice(honestBasePlasma.Pow)

	accountBlocks := []*nom.AccountBlock{block}

	rmv := &rawMomentumVerifier{
		momentum:      momentum,
		accountBlocks: accountBlocks,
		momentumStore: &stubMomentumStore{},
		chain:         nil,
		canonicalBasePlasma: func(chain.Chain, *nom.AccountBlock) (uint64, error) {
			return canonical, nil
		},
	}

	if err := rmv.content(true); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if block.BasePlasma != wireBasePlasma {
		t.Fatalf("content() mutated the caller's block: BasePlasma = %d, want unchanged %d", block.BasePlasma, wireBasePlasma)
	}
}

// content()'s dynamic-plasma path must reject an oversized content list
// with ErrMContentTooBig before doing any block-matching work, using a
// cheap bound derived from the plasma config (there's no fixed
// block-count constant once dynamic plasma is active, unlike the legacy
// path). accountBlocks is deliberately left empty: the size-mismatch
// check further down would also produce *an* error for this input, but
// a different one - asserting the specific sentinel pins down that
// rejection happens at the new early bound check, not incidentally
// later.
func TestRawMomentumVerifier_Content_DynamicPlasma_OversizedContentRejected(t *testing.T) {
	momentum := &nom.Momentum{
		Version: 2,
		Content: nom.MomentumContent{
			{Address: types.ZeroAddress, HashHeight: types.HashHeight{Hash: types.NewHash([]byte("a")), Height: 1}},
			{Address: types.ZeroAddress, HashHeight: types.HashHeight{Hash: types.NewHash([]byte("b")), Height: 1}},
		},
	}

	rmv := &rawMomentumVerifier{
		momentum:      momentum,
		accountBlocks: nil,
		momentumStore: &tinyBudgetMomentumStore{},
	}

	if err := rmv.content(true); err != ErrMContentTooBig {
		t.Fatalf("expected ErrMContentTooBig for oversized dynamic-plasma content, got %v", err)
	}
}

// content()'s dynamic-plasma loop must not recompute canonical base plasma for
// embedded-address blocks: ComputeBasePlasma already special-cases embedded
// addresses to zero, so the injected canonicalBasePlasma func must never be
// invoked for them.
func TestRawMomentumVerifier_Content_EmbeddedAddress_SkipsCanonicalRecompute(t *testing.T) {
	address := types.PlasmaContract
	blockHash := types.NewHash([]byte("block"))

	block := &nom.AccountBlock{
		BlockType: nom.BlockTypeContractReceive,
		Address:   address,
		Hash:      blockHash,
		Height:    1,
	}

	momentum := &nom.Momentum{
		Version:         2,
		NextFusionPrice: 1000,
		NextWorkPrice:   1000,
		Content: nom.MomentumContent{
			{
				Address: address,
				HashHeight: types.HashHeight{
					Hash:   blockHash,
					Height: 1,
				},
			},
		},
	}

	accountBlocks := []*nom.AccountBlock{block}

	rmv := &rawMomentumVerifier{
		momentum:      momentum,
		accountBlocks: accountBlocks,
		momentumStore: &stubMomentumStore{},
		chain:         nil,
		canonicalBasePlasma: func(chain.Chain, *nom.AccountBlock) (uint64, error) {
			t.Fatal("canonicalBasePlasma must not be called for an embedded-address block")
			return 0, nil
		},
	}

	if err := rmv.content(true); err != nil {
		t.Fatalf("expected no error for an untouched embedded-address block, got %v", err)
	}
}

func TestVersionRuleTriState(t *testing.T) {
	cases := []struct {
		name    string
		dp, sr  bool
		version uint64
		wantErr error
	}{
		{"missing version", false, false, 0, ErrMVersionMissing},

		{"legacy ok", false, false, 1, nil},
		{"legacy rejects v2", false, false, 2, ErrMVersionInvalid},
		{"legacy rejects v3", false, false, 3, ErrMVersionInvalid},

		{"dp ok", true, false, 2, nil},
		{"dp rejects v1", true, false, 1, ErrMVersionInvalid},
		{"dp rejects v3", true, false, 3, ErrMVersionInvalid},

		{"state-root ok", true, true, 3, nil},
		{"state-root rejects v2", true, true, 2, ErrMVersionInvalid},
		{"state-root rejects v1", true, true, 1, ErrMVersionInvalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rmv := &rawMomentumVerifier{momentum: &nom.Momentum{Version: c.version}}
			if got := rmv.version(c.dp, c.sr); got != c.wantErr {
				t.Fatalf("version(dp=%v,sr=%v,v=%d) = %v, want %v", c.dp, c.sr, c.version, got, c.wantErr)
			}
		})
	}
}

type fakeStateRoot struct {
	root types.Hash
	err  error
}

func (f fakeStateRoot) ComputeStateRoot(previous types.HashHeight, changes db.Patch) (types.Hash, error) {
	return f.root, f.err
}

func newTxVerifier(active bool, srv stateRootVerifier, m *nom.Momentum) *momentumTransactionVerifier {
	return &momentumTransactionVerifier{
		transaction:       &nom.MomentumTransaction{Momentum: m, Changes: db.NewPatch()},
		stateRoot:         srv,
		isStateRootActive: active,
	}
}

func TestVerifyStateRootInactive(t *testing.T) {
	// Before activation, a zero StateRoot is required.
	m := &nom.Momentum{Version: 2, Height: 5}
	if err := newTxVerifier(false, nil, m).verifyStateRoot(&nom.MomentumTransaction{Momentum: m}); err != nil {
		t.Fatalf("inactive + zero StateRoot should pass, got %v", err)
	}

	m.StateRoot = types.NewHash([]byte("x"))
	v := newTxVerifier(false, nil, m)
	if err := v.verifyStateRoot(v.transaction); err != ErrMStateRootMustBeZero {
		t.Fatalf("inactive + non-zero StateRoot = %v, want ErrMStateRootMustBeZero", err)
	}
}

func TestVerifyStateRootActive(t *testing.T) {
	root := types.NewHash([]byte("computed-root"))

	// Matching root passes.
	m := &nom.Momentum{Version: 3, Height: 5, StateRoot: root}
	v := newTxVerifier(true, fakeStateRoot{root: root}, m)
	if err := v.verifyStateRoot(v.transaction); err != nil {
		t.Fatalf("active + matching root should pass, got %v", err)
	}

	// Mismatched root is rejected.
	bad := &nom.Momentum{Version: 3, Height: 5, StateRoot: types.NewHash([]byte("wrong"))}
	vb := newTxVerifier(true, fakeStateRoot{root: root}, bad)
	if err := vb.verifyStateRoot(vb.transaction); err != ErrMStateRootInvalid {
		t.Fatalf("active + mismatched root = %v, want ErrMStateRootInvalid", err)
	}
}

// recordingStateRoot records whether ComputeStateRoot was invoked, so tests can assert the
// expensive fold never runs once a cheap check has already failed.
type recordingStateRoot struct {
	called bool
	root   types.Hash
}

func (r *recordingStateRoot) ComputeStateRoot(previous types.HashHeight, changes db.Patch) (types.Hash, error) {
	r.called = true
	return r.root, nil
}

// TestAllRunsVerifyStateRootLast asserts that all() returns the cheap-check error (an invalid
// hash) before ever invoking verifyStateRoot, so a multiply-invalid momentum never pays for the
// full SMT fold.
func TestAllRunsVerifyStateRootLast(t *testing.T) {
	m := &nom.Momentum{Version: 3, Height: 5}
	m.ChangesHash = db.PatchHash(db.NewPatch())
	// Leave m.Hash as its zero value: ComputeHash() over the rest of the fields will not match,
	// so the cheap hash check fails first.

	srv := &recordingStateRoot{root: types.NewHash([]byte("state-root"))}
	schedule := &fakeSchedule{schedule: testSchedule()}
	mv := &momentumTransactionVerifier{
		transaction:       &nom.MomentumTransaction{Momentum: m, Changes: db.NewPatch()},
		stateRoot:         srv,
		schedule:          schedule,
		isStateRootActive: true,
	}

	err := mv.all()
	if err != ErrMHashInvalid {
		t.Fatalf("all() = %v, want ErrMHashInvalid", err)
	}
	if srv.called {
		t.Fatalf("all() invoked ComputeStateRoot before the cheap hash check failed")
	}
	if schedule.called {
		t.Fatalf("all() asked for the schedule before the cheap hash check failed")
	}
}

// fakeSchedule returns a fixed schedule or error and records its call.
type fakeSchedule struct {
	schedule *nom.ProducerSchedule
	err      error

	called    bool
	previous  types.HashHeight
	timestamp time.Time
}

func (f *fakeSchedule) NextScheduleAt(previous types.HashHeight, timestamp time.Time) (*nom.ProducerSchedule, error) {
	f.called = true
	f.previous = previous
	f.timestamp = timestamp
	return f.schedule, f.err
}

func testSchedule() *nom.ProducerSchedule {
	return &nom.ProducerSchedule{Tick: 4, Producers: []types.Address{{1}, {2}, {3}}}
}

func newScheduleVerifier(active bool, source scheduleSource, m *nom.Momentum) *momentumTransactionVerifier {
	return &momentumTransactionVerifier{
		transaction:       &nom.MomentumTransaction{Momentum: m, Changes: db.NewPatch()},
		schedule:          source,
		isStateRootActive: active,
	}
}

func TestVerifyNextScheduleHashInactive(t *testing.T) {
	source := &fakeSchedule{schedule: testSchedule()}
	m := &nom.Momentum{Version: 2, Height: 5}
	v := newScheduleVerifier(false, source, m)
	if err := v.verifyNextScheduleHash(v.transaction); err != nil {
		t.Fatalf("inactive + zero field should pass, got %v", err)
	}
	if source.called {
		t.Fatalf("inactive verification called the schedule source")
	}

	m.NextScheduleHash = types.NewHash([]byte("x"))
	if err := v.verifyNextScheduleHash(v.transaction); err != ErrMNextScheduleHashMustBeZero {
		t.Fatalf("inactive + non-zero field = %v, want ErrMNextScheduleHashMustBeZero", err)
	}
}

func TestVerifyNextScheduleHashActive(t *testing.T) {
	schedule := testSchedule()
	m := &nom.Momentum{
		Version:          3,
		Height:           5,
		PreviousHash:     types.NewHash([]byte("prev")),
		TimestampUnix:    1700000000,
		NextScheduleHash: schedule.Hash(),
	}
	source := &fakeSchedule{schedule: schedule}
	v := newScheduleVerifier(true, source, m)
	if err := v.verifyNextScheduleHash(v.transaction); err != nil {
		t.Fatalf("active + matching hash should pass, got %v", err)
	}
	if !source.called || source.previous != m.Previous() || !source.timestamp.Equal(time.Unix(int64(m.TimestampUnix), 0)) {
		t.Fatalf("source called with (%v, %v), want (%v, %v)", source.previous, source.timestamp, m.Previous(), time.Unix(int64(m.TimestampUnix), 0))
	}

	bad := *m
	bad.NextScheduleHash = types.NewHash([]byte("wrong"))
	vb := newScheduleVerifier(true, &fakeSchedule{schedule: schedule}, &bad)
	if err := vb.verifyNextScheduleHash(vb.transaction); err != ErrMNextScheduleHashInvalid {
		t.Fatalf("active + different hash = %v, want ErrMNextScheduleHashInvalid", err)
	}

	failing := newScheduleVerifier(true, &fakeSchedule{err: errors.New("no election")}, m)
	if err := failing.verifyNextScheduleHash(failing.transaction); !errors.Is(err, ErrVerifierInternal) {
		t.Fatalf("source error = %v, want ErrVerifierInternal", err)
	}
}

// producerOnly overrides only VerifyMomentumProducer.
type producerOnly struct {
	consensus.Consensus
	accept bool
}

func (p producerOnly) VerifyMomentumProducer(*nom.Momentum) (bool, error) {
	return p.accept, nil
}

// TestAllOrdersProducerScheduleStateRoot asserts that all() checks the
// producer before the schedule and the schedule before the state root.
func TestAllOrdersProducerScheduleStateRoot(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	schedule := testSchedule()
	m := &nom.Momentum{
		Version:          3,
		ChainIdentifier:  1,
		Height:           5,
		TimestampUnix:    1700000000,
		Content:          nom.NewMomentumContent(nil),
		ChangesHash:      db.PatchHash(db.NewPatch()),
		StateRoot:        types.NewHash([]byte("state-root")),
		NextScheduleHash: types.NewHash([]byte("wrong")),
		PublicKey:        publicKey,
	}
	m.Hash = m.ComputeHash()
	m.Signature = ed25519.Sign(privateKey, m.Hash.Bytes())

	build := func(accept bool) (*momentumTransactionVerifier, *fakeSchedule, *recordingStateRoot) {
		source := &fakeSchedule{schedule: schedule}
		root := &recordingStateRoot{root: m.StateRoot}
		return &momentumTransactionVerifier{
			transaction:       &nom.MomentumTransaction{Momentum: m, Changes: db.NewPatch()},
			consensus:         producerOnly{accept: accept},
			schedule:          source,
			stateRoot:         root,
			isStateRootActive: true,
		}, source, root
	}

	refused, source, root := build(false)
	if err := refused.all(); err != ErrMProducerInvalid {
		t.Fatalf("refused producer: all() = %v, want ErrMProducerInvalid", err)
	}
	if source.called || root.called {
		t.Fatalf("refused producer: schedule called = %v, state root called = %v", source.called, root.called)
	}

	accepted, _, root := build(true)
	if err := accepted.all(); err != ErrMNextScheduleHashInvalid {
		t.Fatalf("mismatching schedule: all() = %v, want ErrMNextScheduleHashInvalid", err)
	}
	if root.called {
		t.Fatalf("mismatching schedule: all() computed the state root")
	}
}
