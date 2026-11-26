package light

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha512"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"testing"

	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common"
	"github.com/zenon-network/go-zenon/common/trie"
	"github.com/zenon-network/go-zenon/common/types"
)

const vectorsPath = "testdata/light-client-vectors.json"

// sentinels maps the Go name of each sentinel to its value.
var sentinels = map[string]error{
	"ErrScheduleSize":     ErrScheduleSize,
	"ErrScheduleHash":     ErrScheduleHash,
	"ErrScheduleTick":     ErrScheduleTick,
	"ErrHeaderHash":       ErrHeaderHash,
	"ErrVersion":          ErrVersion,
	"ErrChainIdentifier":  ErrChainIdentifier,
	"ErrSlotTimestamp":    ErrSlotTimestamp,
	"ErrSignature":        ErrSignature,
	"ErrNotScheduled":     ErrNotScheduled,
	"ErrNotLinked":        ErrNotLinked,
	"ErrScheduleDisagree": ErrScheduleDisagree,
	"ErrNotFinal":         ErrNotFinal,
	"ErrContentHash":      ErrContentHash,
	"ErrBlockHash":        ErrBlockHash,
	"ErrNotInContent":     ErrNotInContent,
	"ErrStateProof":       ErrStateProof,
}

type vectorFile struct {
	Suite     string                      `json:"suite"`
	Encoding  string                      `json:"encoding"`
	Params    Params                      `json:"params"`
	Schedules map[string]vectorSchedule   `json:"schedules"`
	Headers   []*nom.SignedMomentumHeader `json:"headers"`
	Cases     []vectorCase                `json:"cases"`
}

type vectorSchedule struct {
	Tick      uint64          `json:"tick"`
	Producers []types.Address `json:"producers"`
	Hash      types.Hash      `json:"hash"`
	Source    string          `json:"source"`
}

type vectorCase struct {
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	Check   string `json:"check"`
	Expect  string `json:"expect"`

	Schedule      string              `json:"schedule,omitempty"`
	Want          *types.Hash         `json:"want,omitempty"`
	Header        *int                `json:"header,omitempty"`
	Schedules     []string            `json:"schedules,omitempty"`
	Run           []int               `json:"run,omitempty"`
	DirectlyFinal *int                `json:"directlyFinal,omitempty"`
	Trusted       *types.Hash         `json:"trusted,omitempty"`
	NextTick      *uint64             `json:"nextTick,omitempty"`
	Next          *types.Hash         `json:"next,omitempty"`
	Content       nom.MomentumContent `json:"content,omitempty"`
	Block         *nom.AccountBlock   `json:"block,omitempty"`
	Key           []byte              `json:"key,omitempty"`
	Value         []byte              `json:"value,omitempty"`
	Absent        bool                `json:"absent,omitempty"`
	Proof         []byte              `json:"proof,omitempty"`
}

func (f *vectorFile) schedule(name string) (*nom.ProducerSchedule, error) {
	s, ok := f.Schedules[name]
	if !ok {
		return nil, fmt.Errorf("unknown schedule %q", name)
	}
	return &nom.ProducerSchedule{Tick: s.Tick, Producers: s.Producers}, nil
}

func (f *vectorFile) trusted(name string) (*TrustedSchedule, error) {
	s, err := f.schedule(name)
	if err != nil {
		return nil, err
	}
	return VerifySchedule(f.Params, s, f.Schedules[name].Hash)
}

func (f *vectorFile) header(i *int) (*nom.SignedMomentumHeader, error) {
	if i == nil || *i < 0 || *i >= len(f.Headers) {
		return nil, errors.New("header index out of range")
	}
	return f.Headers[*i], nil
}

// evalCase runs one case through the package. It returns a non-empty
// problem when the verdict or an accepted result differs from the case.
func evalCase(f *vectorFile, c vectorCase) (problem string) {
	var verdict error
	switch c.Check {
	case "schedule":
		s, err := f.schedule(c.Schedule)
		if err != nil || c.Want == nil {
			return fmt.Sprintf("bad schedule case: %v", err)
		}
		_, verdict = VerifySchedule(f.Params, s, *c.Want)
	case "header":
		ts, err := f.trusted(c.Schedule)
		if err != nil {
			return fmt.Sprintf("schedule %q does not verify: %v", c.Schedule, err)
		}
		h, err := f.header(c.Header)
		if err != nil {
			return err.Error()
		}
		verdict = VerifyHeader(f.Params, ts, h)
	case "finality":
		trusted := make(map[uint64]*TrustedSchedule)
		for _, name := range c.Schedules {
			ts, err := f.trusted(name)
			if err != nil {
				return fmt.Sprintf("schedule %q does not verify: %v", name, err)
			}
			trusted[ts.Tick()] = ts
		}
		run := make([]*nom.SignedMomentumHeader, len(c.Run))
		for i, idx := range c.Run {
			if idx < 0 || idx >= len(f.Headers) {
				return "run index out of range"
			}
			run[i] = f.Headers[idx]
		}
		var directlyFinal int
		directlyFinal, verdict = VerifyFinal(f.Params, trusted, run)
		if verdict == nil && (c.DirectlyFinal == nil || *c.DirectlyFinal != directlyFinal) {
			return fmt.Sprintf("directlyFinal = %d, want %v", directlyFinal, c.DirectlyFinal)
		}
	case "checkpoint":
		h, err := f.header(c.Header)
		if err != nil || c.Trusted == nil {
			return "bad checkpoint case"
		}
		var nextTick uint64
		var next types.Hash
		nextTick, next, verdict = Checkpoint(f.Params, *c.Trusted, h)
		if verdict == nil && (c.NextTick == nil || c.Next == nil || *c.NextTick != nextTick || *c.Next != next) {
			return fmt.Sprintf("checkpoint = (%d, %s), want (%v, %v)", nextTick, next, c.NextTick, c.Next)
		}
	case "accountBlock":
		h, err := f.header(c.Header)
		if err != nil {
			return err.Error()
		}
		verdict = VerifyAccountBlock(h, c.Content, c.Block)
	case "state":
		h, err := f.header(c.Header)
		if err != nil {
			return err.Error()
		}
		var value []byte
		if !c.Absent {
			value = append([]byte{}, c.Value...)
		}
		verdict = VerifyState(h, c.Key, value, c.Proof)
	default:
		return fmt.Sprintf("unknown check %q", c.Check)
	}

	if c.Expect == "accept" {
		if verdict != nil {
			return fmt.Sprintf("rejected with %v, want accept", verdict)
		}
		return ""
	}
	want, ok := sentinels[c.Expect]
	if !ok {
		return fmt.Sprintf("unknown sentinel %q", c.Expect)
	}
	if !errors.Is(verdict, want) {
		return fmt.Sprintf("verdict %v, want %s", verdict, c.Expect)
	}
	return ""
}

// generator collects the headers and cases of the vector file.
type generator struct {
	t     *testing.T
	f     *vectorFile
	index map[*nom.SignedMomentumHeader]int
}

func (g *generator) addSchedule(name string, s *nom.ProducerSchedule, source string) {
	g.f.Schedules[name] = vectorSchedule{Tick: s.Tick, Producers: s.Producers, Hash: s.Hash(), Source: source}
}

// hdr returns the index of h in the file's header list, adding it once.
func (g *generator) hdr(h *nom.SignedMomentumHeader) int {
	if i, ok := g.index[h]; ok {
		return i
	}
	g.f.Headers = append(g.f.Headers, h)
	g.index[h] = len(g.f.Headers) - 1
	return g.index[h]
}

func (g *generator) run(hs []*nom.SignedMomentumHeader) []int {
	out := make([]int, len(hs))
	for i, h := range hs {
		out[i] = g.hdr(h)
	}
	return out
}

func (g *generator) add(c vectorCase) {
	g.f.Cases = append(g.f.Cases, c)
}

func ptr[V any](v V) *V { return &v }

func (g *generator) scheduleCase(name, purpose, candidate string, want types.Hash, expect string) {
	g.add(vectorCase{Name: name, Purpose: purpose, Check: "schedule", Expect: expect, Schedule: candidate, Want: &want})
}

func (g *generator) headerCase(name, purpose, schedule string, h *nom.SignedMomentumHeader, expect string) {
	g.add(vectorCase{Name: name, Purpose: purpose, Check: "header", Expect: expect, Schedule: schedule, Header: ptr(g.hdr(h))})
}

// finalityCase records a VerifyFinal case; directlyFinal matters only
// when expect is "accept".
func (g *generator) finalityCase(name, purpose string, schedules []string, run []*nom.SignedMomentumHeader, expect string, directlyFinal int) {
	c := vectorCase{Name: name, Purpose: purpose, Check: "finality", Expect: expect, Schedules: schedules, Run: g.run(run)}
	if expect == "accept" {
		c.DirectlyFinal = ptr(directlyFinal)
	}
	g.add(c)
}

func concat(parts ...[]*nom.SignedMomentumHeader) []*nom.SignedMomentumHeader {
	var out []*nom.SignedMomentumHeader
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// variant returns a copy of h after edit. A non-nil key re-hashes and
// re-signs the copy.
func variant(h *nom.SignedMomentumHeader, key ed25519.PrivateKey, edit func(*nom.SignedMomentumHeader)) *nom.SignedMomentumHeader {
	c := *h
	c.PublicKey = append(ed25519.PublicKey(nil), h.PublicKey...)
	c.Signature = append([]byte(nil), h.Signature...)
	if edit != nil {
		edit(&c)
	}
	if key != nil {
		return resign(&c, key)
	}
	return &c
}

func distinct(s *nom.ProducerSchedule) []types.Address {
	seen := make(map[types.Address]bool)
	var out []types.Address
	for _, a := range s.Producers {
		if !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	return out
}

func contains(list []types.Address, a types.Address) bool {
	for _, x := range list {
		if x == a {
			return true
		}
	}
	return false
}

func balanceKey(a types.Address, zts types.ZenonTokenStandard) []byte {
	return common.JoinBytes([]byte{0x03}, a.Bytes(), []byte{0x03}, zts.Bytes())
}

// edwardsOrder is the order of the Ed25519 base point group.
var edwardsOrder, _ = new(big.Int).SetString("7237005577332262213973186563042994240857116359379907606001950938285454250989", 10)

// ed25519Keys holds public keys that decode to the identity point:
// y = 1, and y = p + 1 which is not canonical.
var ed25519Keys = map[string]ed25519.PublicKey{
	"identity": append([]byte{1}, make([]byte, 31)...),
	"alias":    append(append([]byte{0xee}, bytes.Repeat([]byte{0xff}, 30)...), 0x7f),
}

// ed25519BasePoint is the compressed Ed25519 base point B.
var ed25519BasePoint = append([]byte{0x58}, bytes.Repeat([]byte{0x66}, 31)...)

// ed25519Prime is the field prime 2^255 - 19.
var ed25519Prime = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))

func reverse(b []byte) []byte {
	out := make([]byte, len(b))
	for i := range b {
		out[len(b)-1-i] = b[i]
	}
	return out
}

// secretScalar returns the clamped secret scalar of key.
func secretScalar(key ed25519.PrivateKey) *big.Int {
	d := sha512.Sum512(key.Seed())
	d[0] &= 248
	d[31] &= 127
	d[31] |= 64
	return new(big.Int).SetBytes(reverse(d[:32]))
}

// negatePoint returns the encoding of (-x, -y) for the point (x, y),
// which is the point plus the order 2 point (0, -1).
func negatePoint(point []byte) []byte {
	sign := point[31] >> 7
	y := new(big.Int).SetBytes(reverse(append(append([]byte(nil), point[:31]...), point[31]&0x7f)))
	y.Sub(ed25519Prime, y)
	out := reverse(y.FillBytes(make([]byte, 32)))
	out[31] |= (sign ^ 1) << 7
	return out
}

// signWithR signs msg under key with the commitment bytes r, where
// rScalar is the discrete logarithm of r's prime-order part: the
// signature scalar is rScalar + H(r, key, msg) * a mod the group order.
func signWithR(key ed25519.PrivateKey, msg, r []byte, rScalar *big.Int) []byte {
	k := sha512.Sum512(bytes.Join([][]byte{r, key.Public().(ed25519.PublicKey), msg}, nil))
	kInt := new(big.Int).Mod(new(big.Int).SetBytes(reverse(k[:])), edwardsOrder)
	s := kInt.Mul(kInt, secretScalar(key))
	s.Add(s, rScalar).Mod(s, edwardsOrder)
	return append(append([]byte(nil), r...), reverse(s.FillBytes(make([]byte, 32)))...)
}

// buildVectors builds the vector file, checks every case against the
// package and returns its encoding.
func buildVectors(t *testing.T) []byte {
	t.Helper()
	const T = 1000
	g := &generator{
		t: t,
		f: &vectorFile{
			Suite:     "LIGHT-CLIENT-V1",
			Encoding:  "Hashes are hex, addresses are bech32 and byte slices are base64, as the RPC serves nom.SignedMomentumHeader, nom.AccountBlock and api.StateProof.",
			Params:    testParams,
			Schedules: make(map[string]vectorSchedule),
		},
		index: make(map[*nom.SignedMomentumHeader]int),
	}
	parent := hashOf("parent", 0)
	source := func(pillars int, height uint64) string {
		return fmt.Sprintf("SelectProducers, %d pillars, proof height %d", pillars, height)
	}

	// Schedules.
	var h30 uint64
	for h := uint64(1); h <= 1000 && h30 == 0; h++ {
		a, b := selectedSchedule(t, T, 30, h), selectedSchedule(t, T+1, 30, h+1)
		if contains(a.Producers[:10], b.Producers[0]) {
			h30 = h
		}
	}
	if h30 == 0 {
		t.Fatal("no proof height below 1000 gives d30-T1 a slot-0 producer from slots 0 to 9 of d30-T")
	}
	d30T, d30T1 := selectedSchedule(t, T, 30, h30), selectedSchedule(t, T+1, 30, h30+1)
	d30After := selectedSchedule(t, T+2, 30, h30+2).Hash()
	g.addSchedule("d30-T", d30T, source(30, h30))
	g.addSchedule("d30-T1", d30T1, source(30, h30+1))

	var h3 uint64
	for h := uint64(1); h <= 1000 && h3 == 0; h++ {
		if s := selectedSchedule(t, T, 3, h); s.Producers[0] == s.Producers[1] {
			h3 = h
		}
	}
	if h3 == 0 {
		t.Fatal("no proof height below 1000 gives d3-T the same producer in slots 0 and 1")
	}
	d3T := selectedSchedule(t, T, 3, h3)
	d3Next := selectedSchedule(t, T+1, 3, h3+1).Hash()
	d2T, d2Next := selectedSchedule(t, T, 2, 1), selectedSchedule(t, T+1, 2, 2).Hash()
	d1T, d1Next := selectedSchedule(t, T, 1, 1), selectedSchedule(t, T+1, 1, 2).Hash()
	g.addSchedule("d3-T", d3T, source(3, h3))
	g.addSchedule("d2-T", d2T, source(2, 1))
	g.addSchedule("d1-T", d1T, source(1, 1))

	var h60 uint64
	for h := uint64(1); h <= 1000 && h60 == 0; h++ {
		a, b := selectedSchedule(t, T, 60, h), selectedSchedule(t, T+1, 60, h+1)
		absent := 0
		for _, addr := range distinct(a) {
			if !contains(b.Producers, addr) {
				absent++
			}
		}
		if absent >= 12 {
			h60 = h
		}
	}
	if h60 == 0 {
		t.Fatal("no proof height below 1000 leaves 12 addresses of p60-T out of p60-T1")
	}
	p60T, p60T1 := selectedSchedule(t, T, 60, h60), selectedSchedule(t, T+1, 60, h60+1)
	p60After := selectedSchedule(t, T+2, 60, h60+2).Hash()
	g.addSchedule("p60-T", p60T, source(60, h60))
	g.addSchedule("p60-T1", p60T1, source(60, h60+1))

	short := &nom.ProducerSchedule{Tick: T, Producers: d30T.Producers[:29]}
	relabelled := &nom.ProducerSchedule{Tick: T + 1, Producers: d30T.Producers}
	swapped := &nom.ProducerSchedule{Tick: T, Producers: append([]types.Address(nil), d30T.Producers...)}
	swapped.Producers[0], swapped.Producers[1] = swapped.Producers[1], swapped.Producers[0]
	g.addSchedule("d30-T-29", short, "d30-T without its last entry")
	g.addSchedule("d30-T-relabelled", relabelled, "d30-T producers under tick T+1")
	g.addSchedule("d30-T-swapped", swapped, "d30-T with slots 0 and 1 swapped")

	// Schedules whose slot 5 producer is an identity public key, in
	// canonical and non-canonical encoding.
	for _, k := range []struct{ name, key, source string }{
		{"d30-T-identity-key", "identity", "d30-T with the address of the identity point key in slot 5"},
		{"d30-T-non-canonical-key", "alias", "d30-T with the address of the non-canonical identity key in slot 5"},
	} {
		keyed := &nom.ProducerSchedule{Tick: T, Producers: append([]types.Address(nil), d30T.Producers...)}
		keyed.Producers[5] = types.PubKeyToAddress(ed25519Keys[k.key])
		g.addSchedule(k.name, keyed, k.source)
	}

	// Schedule cases.
	d30Hash := d30T.Hash()
	g.scheduleCase("schedule-match", "a schedule that hashes to the trusted hash is accepted", "d30-T", d30Hash, "accept")
	g.scheduleCase("schedule-other-hash", "a schedule checked against another tick's hash is rejected", "d30-T", d30T1.Hash(), "ErrScheduleHash")
	g.scheduleCase("schedule-29-entries", "a schedule one producer short is rejected before its hash is compared", "d30-T-29", short.Hash(), "ErrScheduleSize")
	g.scheduleCase("schedule-relabelled-tick", "the same producers under another tick hash differently", "d30-T-relabelled", d30Hash, "ErrScheduleHash")
	g.scheduleCase("schedule-swapped-slots", "the same producers in another slot order hash differently", "d30-T-swapped", d30Hash, "ErrScheduleHash")

	// The d30 chain: every slot of ticks T and T+1.
	d30 := newChain(parent, 0)
	d30.addTick(T, 0, 29, d30T, d30T1.Hash())
	d30.addTick(T+1, 0, 29, d30T1, d30After)
	tickT := func(from, to int) []*nom.SignedMomentumHeader { return d30.out[from : to+1] }
	tickT1 := func(from, to int) []*nom.SignedMomentumHeader { return d30.out[30+from : 30+to+1] }
	slot5 := d30.out[5]
	slot5Key := keysByAddress[d30T.Producers[5]]
	slot6Key := keysByAddress[d30T.Producers[6]]

	// Header cases.
	g.headerCase("header-valid", "a header signed by its slot's scheduled producer is accepted", "d30-T", slot5, "accept")
	g.headerCase("header-member-wrong-slot", "a schedule member signing another member's slot is rejected", "d30-T", variant(slot5, slot6Key, nil), "ErrNotScheduled")
	g.headerCase("header-non-member", "a valid signature from a key outside the schedule is rejected", "d30-T", variant(slot5, vectorKey(1000), nil), "ErrNotScheduled")
	g.headerCase("header-tampered-field", "a field changed after signing no longer matches the hash", "d30-T",
		variant(slot5, nil, func(h *nom.SignedMomentumHeader) { h.ChangesHash = hashOf("tampered", 5) }), "ErrHeaderHash")
	g.headerCase("header-bad-signature", "one flipped signature byte fails verification", "d30-T",
		variant(slot5, nil, func(h *nom.SignedMomentumHeader) { h.Signature[0] ^= 1 }), "ErrSignature")
	g.headerCase("header-off-slot", "a timestamp off the slot grid is rejected", "d30-T",
		variant(slot5, slot5Key, func(h *nom.SignedMomentumHeader) { h.TimestampUnix++ }), "ErrSlotTimestamp")
	g.headerCase("header-before-genesis", "a timestamp before genesis is rejected", "d30-T",
		variant(slot5, slot5Key, func(h *nom.SignedMomentumHeader) { h.TimestampUnix = testParams.GenesisUnix - 10 }), "ErrSlotTimestamp")
	version2 := variant(slot5, slot5Key, func(h *nom.SignedMomentumHeader) { h.Version = 2 })
	g.headerCase("header-version-2", "a version-2 header commits to no schedule and is rejected", "d30-T", version2, "ErrVersion")
	g.headerCase("header-chain-identifier", "a header of another chain is rejected", "d30-T",
		variant(slot5, slot5Key, func(h *nom.SignedMomentumHeader) { h.ChainIdentifier = 3 }), "ErrChainIdentifier")
	g.headerCase("header-other-tick", "a header of tick T+1 is rejected against the tick-T schedule", "d30-T", tickT1(5, 5)[0], "ErrScheduleTick")
	g.headerCase("header-signature-s-high", "a signature whose scalar is at or above the group order is rejected", "d30-T",
		variant(slot5, nil, func(h *nom.SignedMomentumHeader) {
			le := h.Signature[32:]
			be := make([]byte, 32)
			for i := range le {
				be[31-i] = le[i]
			}
			s := new(big.Int).Add(new(big.Int).SetBytes(be), edwardsOrder)
			out := s.FillBytes(make([]byte, 32))
			for i := range le {
				le[i] = out[31-i]
			}
		}), "ErrSignature")
	g.headerCase("header-key-31-bytes", "a public key of the wrong length is rejected without verifying", "d30-T",
		variant(slot5, nil, func(h *nom.SignedMomentumHeader) { h.PublicKey = h.PublicKey[:31] }), "ErrSignature")

	// Ed25519 acceptance rules. The identity key verifies the
	// signature (B, 1) for any message, so these two headers are
	// accepted without anyone holding a secret key.
	forged := func(key ed25519.PublicKey) *nom.SignedMomentumHeader {
		return variant(slot5, nil, func(h *nom.SignedMomentumHeader) {
			h.PublicKey = append(ed25519.PublicKey(nil), key...)
			h.Signature = append(append([]byte(nil), ed25519BasePoint...), 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
		})
	}
	g.headerCase("header-key-identity", "an identity public key is accepted: signature (B, 1) verifies for any message", "d30-T-identity-key", forged(ed25519Keys["identity"]), "accept")
	g.headerCase("header-key-non-canonical", "a non-canonical encoding of the identity key is accepted", "d30-T-non-canonical-key", forged(ed25519Keys["alias"]), "accept")
	g.headerCase("header-r-non-canonical", "a signature whose R is a non-canonical encoding is rejected, as R is compared as bytes", "d30-T",
		variant(slot5, nil, func(h *nom.SignedMomentumHeader) {
			h.Signature = signWithR(slot5Key, h.Hash.Bytes(), ed25519Keys["alias"], new(big.Int))
		}), "ErrSignature")
	g.headerCase("header-mixed-order", "a signature whose R carries a small-order component is rejected, as verification is cofactorless", "d30-T",
		variant(slot5, nil, func(h *nom.SignedMomentumHeader) {
			rKey := ed25519.NewKeyFromSeed(types.NewHash([]byte("light-vector-mixed-order")).Bytes())
			h.Signature = signWithR(slot5Key, h.Hash.Bytes(), negatePoint(rKey.Public().(ed25519.PublicKey)), secretScalar(rKey))
		}), "ErrSignature")

	// Finality cases on the d30 chain.
	T0, both := []string{"d30-T"}, []string{"d30-T", "d30-T1"}
	g.finalityCase("d30-slot9-direct", "21 distinct signers of one tick make the first header directly final", T0, tickT(9, 29), "accept", 0)
	g.finalityCase("d30-slot9-one-short", "20 distinct signers are one below the quorum", T0, tickT(9, 28), "ErrNotFinal", 0)
	g.finalityCase("d30-slot10-in-tick", "slot 10 has only 20 signers left in its tick", both, tickT(10, 29), "ErrNotFinal", 0)
	g.finalityCase("d30-slot10-next-tick", "slot 10 is final through a header of the next tick that is directly final",
		both, concat(tickT(10, 29), tickT1(0, 20)), "accept", 20)
	g.finalityCase("d30-slot10-next-tick-one-short", "the next tick one signer short leaves slot 10 not final",
		both, concat(tickT(10, 29), tickT1(0, 19)), "ErrNotFinal", 0)
	g.finalityCase("d30-q-minus-one", "20 signers over the first 20 slots are not final", T0, tickT(0, 19), "ErrNotFinal", 0)

	// Small schedules.
	g.smallFinality("d3", d3T, d3Next, parent)
	g.smallFinality("d2", d2T, d2Next, parent)
	{
		c := newChain(parent, 0)
		c.addScheduled(T, 0, d1T, d1Next, nil)
		g.finalityCase("d1-direct", "with one producer the slot-0 header alone is final", []string{"d1-T"}, c.out, "accept", 0)
	}

	// Rule edges.
	g.finalityCase("d30-later-tick-not-counted", "a later tick's signer never counts toward an earlier tick's quorum",
		both, concat(tickT(10, 29), tickT1(0, 0)), "ErrNotFinal", 0)
	g.finalityCase("d30-no-next-schedule", "checking stops at the first header of an untrusted tick",
		T0, concat(tickT(10, 29), tickT1(0, 20)), "ErrNotFinal", 0)
	{
		c := newChain(parent, 0)
		for slot := 0; slot < 30; slot++ {
			next := d30T1.Hash()
			if slot == 15 {
				next = hashOf("other-schedule", 0)
			}
			c.addScheduled(T, uint64(slot), d30T, next, nil)
		}
		g.finalityCase("d30-disagree-in-tick", "two headers of one tick stamping different next schedules are rejected",
			T0, c.out[9:30], "ErrScheduleDisagree", 0)
	}
	{
		c := newChain(parent, 0)
		c.addTick(T, 0, 29, d30T, d30Hash)
		c.addTick(T+1, 0, 29, d30T1, d30After)
		g.finalityCase("d30-disagree-with-trusted", "a tick stamping a next schedule other than the trusted one is rejected",
			both, concat(c.out[10:30], c.out[30:51]), "ErrScheduleDisagree", 0)
	}
	{
		out := tickT(9, 29)
		unlinked := concat(out[:3], out[4:])
		g.finalityCase("d30-unlinked", "a run missing a header is not one linked run", T0, unlinked, "ErrNotLinked", 0)
	}
	{
		fork := &chain{hash: d30.out[11].Hash, height: d30.out[11].Height, out: append([]*nom.SignedMomentumHeader(nil), d30.out[:12]...)}
		fork.addScheduled(T, 12, d30T, d30T1.Hash(), func(h *nom.SignedMomentumHeader) { h.ChangesHash = hashOf("changes-fork", 12) })
		fork.addTick(T, 13, 29, d30T, d30T1.Hash())
		g.finalityCase("d30-spliced", "heights stay consecutive while the previous hash breaks at the splice",
			T0, concat(tickT(9, 12), fork.out[13:30]), "ErrNotLinked", 0)
	}
	g.finalityCase("d30-forged-quorum-signer", "one unscheduled signer among 21 otherwise valid signers rejects the run", T0,
		concat(tickT(9, 28), []*nom.SignedMomentumHeader{variant(d30.out[29], vectorKey(1000), nil)}), "ErrNotScheduled", 0)

	// The partition.
	{
		a, b := p60T, p60T1
		var ordered []types.Address
		for _, addr := range distinct(a) {
			if !contains(b.Producers, addr) {
				ordered = append(ordered, addr)
			}
		}
		for _, addr := range distinct(a) {
			if !contains(ordered, addr) {
				ordered = append(ordered, addr)
			}
		}
		pa := ordered[:21]
		branchA := newChain(parent, 0)
		for slot := uint64(0); slot < 30; slot++ {
			if contains(pa, a.Producers[slot]) {
				branchA.addScheduled(T, slot, a, b.Hash(), nil)
			}
		}
		branchB := newChain(parent, 0)
		first := true
		for slot := uint64(0); slot < 30 && first; slot++ {
			if !contains(pa, a.Producers[slot]) {
				branchB.addScheduled(T, slot, a, b.Hash(), nil)
				first = false
			}
		}
		for slot := uint64(0); slot < 30; slot++ {
			if !contains(pa, b.Producers[slot]) {
				branchB.addScheduled(T+1, slot, b, p60After, nil)
			}
		}
		pair := []string{"p60-T", "p60-T1"}
		g.finalityCase("partition-branch-a", "21 producers of tick T finalize a momentum with no tick-(T+1) signer",
			pair, branchA.out, "accept", 0)
		g.finalityCase("partition-branch-b", "the other producers finalize a conflicting momentum through tick T+1",
			pair, branchB.out, "accept", 1)
	}

	// Checkpoint cases.
	g.add(vectorCase{Name: "checkpoint-valid", Purpose: "a header with the trusted hash yields the next tick and its schedule hash",
		Check: "checkpoint", Expect: "accept", Header: ptr(g.hdr(slot5)), Trusted: ptr(slot5.Hash), NextTick: ptr(uint64(T + 1)), Next: ptr(d30T1.Hash())})
	g.add(vectorCase{Name: "checkpoint-other-hash", Purpose: "a header whose hash is not the trusted one is rejected",
		Check: "checkpoint", Expect: "ErrHeaderHash", Header: ptr(g.hdr(slot5)), Trusted: ptr(hashOf("other", 0))})
	g.add(vectorCase{Name: "checkpoint-version-2", Purpose: "a version-2 checkpoint commits to no schedule and is rejected",
		Check: "checkpoint", Expect: "ErrVersion", Header: ptr(g.hdr(version2)), Trusted: ptr(version2.Hash)})

	// Account block cases.
	{
		send := func(i int, amount int64) *nom.AccountBlock {
			b := &nom.AccountBlock{
				Version: 1, ChainIdentifier: 1, BlockType: nom.BlockTypeUserSend, Height: 1,
				Address: vectorAddress(100 + i), ToAddress: vectorAddress(200),
				TokenStandard: types.ZnnTokenStandard, Amount: big.NewInt(amount),
			}
			b.Hash = b.ComputeHash()
			return b
		}
		blocks := []*nom.AccountBlock{send(0, 1000), send(1, 2000), send(2, 3000)}
		content := nom.NewMomentumContent(blocks)
		c := newChain(parent, 0)
		h := c.addScheduled(T, 5, d30T, d30T1.Hash(), func(h *nom.SignedMomentumHeader) { h.ContentHash = content.Hash() })
		hi := ptr(g.hdr(h))
		blockCase := func(name, purpose string, content nom.MomentumContent, block *nom.AccountBlock, expect string) {
			g.add(vectorCase{Name: name, Purpose: purpose, Check: "accountBlock", Expect: expect, Header: hi, Content: content, Block: block})
		}
		blockCase("block-valid", "a listed block under the committed content is accepted", content, blocks[1], "accept")
		blockCase("block-forged-content", "a content list missing an entry no longer hashes to the header's content hash", content[1:], blocks[1], "ErrContentHash")
		blockCase("block-not-listed", "a valid block the content does not list is rejected", content, send(3, 4000), "ErrNotInContent")
		tampered := *blocks[1]
		tampered.Amount = big.NewInt(2001)
		blockCase("block-hash-mismatch", "a listed block whose amount changed under its hash is rejected", content, &tampered, "ErrBlockHash")
		negated := *blocks[1]
		negated.Amount = big.NewInt(-2000)
		blockCase("block-negative-amount", "a listed block whose amount sign was flipped keeps its hash and is rejected", content, &negated, "ErrBlockHash")
		nullEntry := append(nom.MomentumContent(nil), content...)
		nullEntry[0] = nil
		blockCase("block-null-entry", "a null content entry is rejected without a panic", nullEntry, blocks[1], "ErrContentHash")
	}

	// State cases.
	{
		var keys, values [][]byte
		var paths []trie.Path
		for i, addr := range []types.Address{vectorAddress(100), vectorAddress(101)} {
			for j, zts := range []types.ZenonTokenStandard{types.ZnnTokenStandard, types.QsrTokenStandard} {
				keys = append(keys, balanceKey(addr, zts))
				values = append(values, common.BigIntToBytes(big.NewInt(int64(1000*(i+1)+j+1))))
			}
		}
		for _, k := range keys {
			paths = append(paths, trie.Path(types.NewHash(k)))
		}
		root, err := trie.RootOfLeaves(paths, values)
		if err != nil {
			t.Fatal(err)
		}
		changed := append([][]byte(nil), values...)
		changed[2] = common.BigIntToBytes(big.NewInt(1))
		otherRoot, err := trie.RootOfLeaves(paths, changed)
		if err != nil {
			t.Fatal(err)
		}
		withRoot := func(r types.Hash, version uint64) *nom.SignedMomentumHeader {
			c := newChain(parent, 0)
			return c.addScheduled(T, 5, d30T, d30T1.Hash(), func(h *nom.SignedMomentumHeader) {
				h.StateRoot = r
				h.Version = version
			})
		}
		good, wrong := withRoot(root, 3), withRoot(otherRoot, 3)
		v2 := variant(good, slot5Key, func(h *nom.SignedMomentumHeader) { h.Version = 2 })
		present, value, proof, err := trie.ProveByPath(paths, values, paths[1])
		if err != nil || !present {
			t.Fatalf("ProveByPath present = %v, %v", present, err)
		}
		absentKey := balanceKey(vectorAddress(102), types.ZnnTokenStandard)
		absent, _, absentProof, err := trie.ProveByPath(paths, values, trie.Path(types.NewHash(absentKey)))
		if err != nil || absent {
			t.Fatalf("ProveByPath absent = %v, %v", absent, err)
		}
		g.add(vectorCase{Name: "state-present", Purpose: "a balance leaf proves against the header's state root", Check: "state", Expect: "accept",
			Header: ptr(g.hdr(good)), Key: keys[1], Value: value, Proof: proof})
		g.add(vectorCase{Name: "state-absent", Purpose: "a key outside the tree proves absent", Check: "state", Expect: "accept",
			Header: ptr(g.hdr(good)), Key: absentKey, Absent: true, Proof: absentProof})
		g.add(vectorCase{Name: "state-wrong-root", Purpose: "a proof against a root with one changed leaf is rejected", Check: "state", Expect: "ErrStateProof",
			Header: ptr(g.hdr(wrong)), Key: keys[1], Value: value, Proof: proof})
		g.add(vectorCase{Name: "state-version-2", Purpose: "a version-2 header has no state root to prove against", Check: "state", Expect: "ErrVersion",
			Header: ptr(g.hdr(v2)), Key: keys[1], Value: value, Proof: proof})
	}

	for _, c := range g.f.Cases {
		if problem := evalCase(g.f, c); problem != "" {
			t.Errorf("case %s: %s", c.Name, problem)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	out, err := json.MarshalIndent(g.f, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(out, '\n')
}

// smallFinality adds the direct and one-short cases of a schedule with
// few distinct producers, and for three producers the case with only
// two of them signing.
func (g *generator) smallFinality(prefix string, s *nom.ProducerSchedule, next, parent types.Hash) {
	name := []string{prefix + "-T"}
	distinctAddrs := distinct(s)
	seen := make(map[types.Address]bool)
	last := 0
	for slot, a := range s.Producers {
		seen[a] = true
		if len(seen) == len(distinctAddrs) {
			last = slot
			break
		}
	}
	c := newChain(parent, 0)
	c.addTick(s.Tick, 0, last, s, next)
	g.finalityCase(prefix+"-direct", "every distinct producer signing makes the first header directly final", name, c.out, "accept", 0)
	g.finalityCase(prefix+"-one-short", "all but the last new producer leaves the first header not final", name, c.out[:last], "ErrNotFinal", 0)
	if prefix == "d3" {
		two := newChain(parent, 0)
		for slot := uint64(0); slot < 30; slot++ {
			if s.Producers[slot] == distinctAddrs[0] || s.Producers[slot] == distinctAddrs[1] {
				two.addScheduled(s.Tick, slot, s, next, nil)
			}
		}
		g.finalityCase("d3-two-producers", "twenty headers from two producers are still below the quorum of three", name, two.out, "ErrNotFinal", 0)
	}
}

func TestGenerateLightClientVectors(t *testing.T) {
	out := os.Getenv("LIGHT_VECTORS_OUT")
	if out == "" {
		t.Skip("LIGHT_VECTORS_OUT is not set")
	}
	if err := os.WriteFile(out, buildVectors(t), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readVectors(t *testing.T) (*vectorFile, []byte) {
	t.Helper()
	data, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	f := new(vectorFile)
	if err := json.Unmarshal(data, f); err != nil {
		t.Fatal(err)
	}
	return f, data
}

func TestLightClientVectors(t *testing.T) {
	f, _ := readVectors(t)
	names := make(map[string]bool)
	expected := make(map[string]bool)
	for _, c := range f.Cases {
		if names[c.Name] {
			t.Errorf("duplicate case name %q", c.Name)
		}
		names[c.Name] = true
		expected[c.Expect] = true
		t.Run(c.Name, func(t *testing.T) {
			if problem := evalCase(f, c); problem != "" {
				t.Error(problem)
			}
		})
	}
	for name := range sentinels {
		if !expected[name] {
			t.Errorf("no case expects %s", name)
		}
	}

	byName := make(map[string]vectorCase)
	for _, c := range f.Cases {
		byName[c.Name] = c
	}
	a, b := byName["partition-branch-a"], byName["partition-branch-b"]
	if len(a.Run) == 0 || len(b.Run) == 0 {
		t.Fatal("partition cases are missing")
	}
	ha, hb := f.Headers[a.Run[0]], f.Headers[b.Run[0]]
	if ha.Height != hb.Height || ha.PreviousHash != hb.PreviousHash || ha.Hash == hb.Hash {
		t.Error("partition branches must start at one height and parent with different hashes")
	}
	signers := make(map[types.Address]bool)
	for _, i := range a.Run {
		signers[types.PubKeyToAddress(f.Headers[i].PublicKey)] = true
	}
	for _, i := range b.Run {
		if signers[types.PubKeyToAddress(f.Headers[i].PublicKey)] {
			t.Error("partition branches share a signer")
		}
	}
}

func TestLightClientVectorsMatchGenerator(t *testing.T) {
	_, committed := readVectors(t)
	if !bytes.Equal(buildVectors(t), committed) {
		t.Errorf("%s differs from a fresh generation; regenerate it with LIGHT_VECTORS_OUT=$PWD/%s go test -count=1 ./light -run TestGenerateLightClientVectors", vectorsPath, vectorsPath)
	}
}
