package trie

// Conformance test against testdata/smt-v2-test-vectors.json.
//
// Vector "key" fields are already the 32-byte PATH (tree position), not
// raw application keys, so proofs are checked through the path-native
// API (VerifyProofByPath / VerifyAbsenceByPath). The key-hashing
// VerifyProof / VerifyAbsence wrappers are tested separately in
// proof_test.go.
//
// A disagreement between this package and a vector is reported with the
// vector id and is never resolved by adjusting the code to a guess.

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/zenon-network/go-zenon/common/crypto"
	"github.com/zenon-network/go-zenon/common/types"
)

// vectorFileSHA3 pins the vector file's bytes.
const vectorFileSHA3 = "85581b9dd487d38102f82b35d4b330223ce8602094a3644cd42a5bafe3cb64f9"

// ---------- JSON schema ----------

type smtVectorFile struct {
	SentinelConstants struct {
		SHA3EmptyHex string `json:"sha3_256_empty_input_hex"`
	} `json:"sentinel_constants"`
	Vectors []smtVector `json:"vectors"`
}

type smtVector struct {
	ID             string             `json:"id"`
	ResultingState map[string]string  `json:"resulting_state"` // hex path -> hex value ("" = present-empty)
	InitialState   map[string]string  `json:"initial_state"`
	ExpectedRoot   string             `json:"expected_root"`
	RootBefore     string             `json:"root_before"`
	RootAfter      string             `json:"root_after"`
	ExpLeafHashes  map[string]string  `json:"expected_leaf_hashes"`
	LeafHashEmpty  string             `json:"leaf_hash_present_empty"`
	ExpectedNodes  *[]smtNode         `json:"expected_nodes"`
	InclusionProof *smtProofVector    `json:"expected_inclusion_proof"`
	NonIncProof    *smtProofVector    `json:"expected_non_inclusion_proof"`
	AssertDistinct bool               `json:"assert_distinct"`
	RootAbsent     string             `json:"root_absent"`
	RootPresentEmp string             `json:"root_present_empty"`
	Steps          []smtStep          `json:"steps"`
	Operations     []smtOp            `json:"operations"`
	DiffSteps      []cvApplyStep      `json:"diff_steps"` // CV-APPLY-2
	InvalidProofs  []smtInvalidProof  `json:"invalid_proofs"`
	AppliesTo      []string           `json:"applies_to"`
	PreStateRoot   string             `json:"pre_state_root"`
	PostStateRoot  string             `json:"expected_post_state_root"`
	StateDiff      []cvApplyDiffEntry `json:"statediff"`
	Witnesses      []smtWitness       `json:"witnesses"`
}

type smtNode struct {
	Level int    `json:"level"`
	Left  string `json:"left"`
	Right string `json:"right"`
	Hash  string `json:"hash"`
}

type smtInvalidProof struct {
	Reason     string  `json:"reason"`
	Root       string  `json:"root"`
	Key        string  `json:"key"`
	Claim      string  `json:"claim"`
	Value      *string `json:"value"`
	Serialized string  `json:"serialized"`
	RejectedAt string  `json:"rejected_at"`
}

type smtWitness struct {
	Key   string  `json:"key"`
	Value *string `json:"value"`
	Proof string  `json:"proof"`
}

// cvApplyStep is one step of a CV-APPLY-2-style vector: a StateDiff (possibly several
// entries applied together) plus the state and root expected after it.
type cvApplyStep struct {
	Diff            []cvApplyDiffEntry `json:"diff"`
	ResultingState  map[string]string  `json:"resulting_state"`
	IncrementalRoot string             `json:"incremental_root"`
}

// cvApplyDiffEntry mirrors the wire-level StateDiff entry: NewValue "EMPTY" is
// the 0xFFFFFFFF delete sentinel; any other value (including "") is a present write.
type cvApplyDiffEntry struct {
	Key      string `json:"key"`
	NewValue string `json:"new_value"`
}

type smtProofVector struct {
	Key           string  `json:"key"`
	Present       bool    `json:"present"`
	Value         *string `json:"value"` // nil => absent; "" => present-empty
	Serialized    string  `json:"serialized"`
	SerializedLen int     `json:"serialized_len"`
}

type smtStep struct {
	AfterKey        string `json:"after_insert_key"`
	IncrementalRoot string `json:"incremental_root"`
	FullRoot        string `json:"full_recompute_root"`
}

type smtOp struct {
	Op       string `json:"op"`
	Key      string `json:"key"`
	Value    string `json:"value"`     // empty string for absent in delete ops
	NewValue string `json:"new_value"` // apply_statediff_entry only; "EMPTY" deletes
}

// ---------- helpers ----------

func mustDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("bad hex %q: %v", s, err)
	}
	return b
}

func mustHash(t *testing.T, hexStr string) types.Hash {
	t.Helper()
	b := mustDecodeHex(t, hexStr)
	if len(b) != types.HashSize {
		t.Fatalf("expected 32-byte hash, got %d bytes from %q", len(b), hexStr)
	}
	var h types.Hash
	copy(h[:], b)
	return h
}

// hexValue decodes a vector value; "" is a present-empty []byte{}.
func hexValue(t *testing.T, s string) []byte {
	t.Helper()
	if s == "" {
		return []byte{}
	}
	return mustDecodeHex(t, s)
}

// stateToLeaves converts a state map (hex path -> hex value) into a
// []leaf.
func stateToLeaves(t *testing.T, state map[string]string) []leaf {
	t.Helper()
	leaves := make([]leaf, 0, len(state))
	for pathHex, valHex := range state {
		leaves = append(leaves, leaf{path: mustHash(t, pathHex), value: hexValue(t, valHex)})
	}
	return leaves
}

func copyState(state map[string]string) map[string]string {
	out := make(map[string]string, len(state))
	for k, v := range state {
		out[k] = v
	}
	return out
}

// applyOp applies one vector operation to a state map.
func applyOp(t *testing.T, state map[string]string, op smtOp) {
	t.Helper()
	switch op.Op {
	case "insert", "update":
		state[op.Key] = op.Value
	case "delete":
		delete(state, op.Key)
	case "apply_statediff_entry":
		if op.NewValue == "EMPTY" {
			delete(state, op.Key)
		} else {
			state[op.Key] = op.NewValue
		}
	default:
		t.Fatalf("unknown vector op %q", op.Op)
	}
}

// applyOpTree applies one vector operation to a CompactTree.
func applyOpTree(t *testing.T, ct *CompactTree, op smtOp) {
	t.Helper()
	key := Path(mustHash(t, op.Key))
	switch op.Op {
	case "insert", "update":
		ct.Insert(key, hexValue(t, op.Value))
	case "delete":
		ct.Delete(key)
	case "apply_statediff_entry":
		if op.NewValue == "EMPTY" {
			ct.Delete(key)
		} else {
			ct.Insert(key, hexValue(t, op.NewValue))
		}
	default:
		t.Fatalf("unknown vector op %q", op.Op)
	}
}

// nodeKey identifies an internal node by its level, child hashes and
// own hash, all hex.
type nodeKey struct {
	level             int
	left, right, hash string
}

// collectNodes gathers every cInternal at or below n.
func collectNodes(n cNode, out map[nodeKey]bool) {
	v, ok := n.(*cInternal)
	if !ok {
		return
	}
	l, r := hashOf(v.left), hashOf(v.right)
	out[nodeKey{v.level, hex.EncodeToString(l[:]), hex.EncodeToString(r[:]), hex.EncodeToString(v.hash[:])}] = true
	collectNodes(v.left, out)
	collectNodes(v.right, out)
}

// checkProofVector checks one expected_*_proof against both provers and
// the verifiers.
func checkProofVector(t *testing.T, id string, p *smtProofVector, root types.Hash, paths []Path, values [][]byte, ct *CompactTree) {
	t.Helper()
	key := Path(mustHash(t, p.Key))
	want := mustDecodeHex(t, p.Serialized)
	if len(want) != p.SerializedLen {
		t.Errorf("%s: vector serialized_len = %d, bytes = %d", id, p.SerializedLen, len(want))
	}
	var wantValue []byte
	if p.Present {
		wantValue = hexValue(t, *p.Value)
	}

	present, value, proof, err := ProveByPath(paths, values, key)
	if err != nil {
		t.Fatalf("%s: ProveByPath: %v", id, err)
	}
	if present != p.Present || !bytes.Equal(value, wantValue) || !bytes.Equal(proof, want) {
		t.Errorf("%s: ProveByPath(%s) present=%v value=%x proof=%x\n  want present=%v value=%x proof=%x",
			id, p.Key, present, value, proof, p.Present, wantValue, want)
	}
	cPresent, cValue, cProof := ct.ProveByPath(key)
	if cPresent != p.Present || !bytes.Equal(cValue, wantValue) || !bytes.Equal(cProof, want) {
		t.Errorf("%s: CompactTree.ProveByPath(%s) present=%v value=%x proof=%x\n  want present=%v value=%x proof=%x",
			id, p.Key, cPresent, cValue, cProof, p.Present, wantValue, want)
	}

	var ok bool
	if p.Present {
		ok, err = VerifyProofByPath(root, key, wantValue, want)
	} else {
		ok, err = VerifyAbsenceByPath(root, key, want)
	}
	if err != nil || !ok {
		t.Errorf("%s: verifier on %s ok=%v err=%v, want accepted", id, p.Key, ok, err)
	}
}

// ---------- main conformance test ----------

func TestConformance(t *testing.T) {
	data, err := os.ReadFile("testdata/smt-v2-test-vectors.json")
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	var vf smtVectorFile
	if err := json.Unmarshal(data, &vf); err != nil {
		t.Fatalf("parse vectors: %v", err)
	}

	t.Run("VectorFilePinned", func(t *testing.T) {
		if got := hex.EncodeToString(crypto.Hash(data)); got != vectorFileSHA3 {
			t.Fatalf("SHA3-256(vector file) = %s, want %s", got, vectorFileSHA3)
		}
	})

	// Sanity: SHA3-256("") must match the pinned constant in the vectors file.
	t.Run("SHA3Sanity", func(t *testing.T) {
		got := hex.EncodeToString(crypto.Hash())
		want := vf.SentinelConstants.SHA3EmptyHex
		if got != want {
			t.Fatalf("SHA3-256(\"\") = %s, want %s (Keccak vs SHA3 mismatch?)", got, want)
		}
	})

	byID := map[string]smtVector{}
	for _, vec := range vf.Vectors {
		byID[vec.ID] = vec
	}

	for _, vec := range vf.Vectors {
		vec := vec
		switch {
		case vec.ExpectedRoot != "":
			t.Run(vec.ID, func(t *testing.T) { checkRootVector(t, vec) })
		case len(vec.InvalidProofs) > 0:
			t.Run(vec.ID, func(t *testing.T) { checkInvalidProofs(t, vec) })
		case len(vec.AppliesTo) > 0:
			t.Run(vec.ID, func(t *testing.T) { checkAppliesTo(t, vec, byID) })
		case len(vec.DiffSteps) > 0:
			t.Run(vec.ID, func(t *testing.T) { checkDiffSteps(t, vec) })
		case vec.PreStateRoot != "":
			t.Run(vec.ID, func(t *testing.T) { checkStateless(t, vec, vf.Vectors) })
		default:
			t.Run(vec.ID, func(t *testing.T) { t.Fatalf("%s: unhandled vector", vec.ID) })
		}
	}
}

// checkRootVector covers every vector that carries an expected_root.
func checkRootVector(t *testing.T, vec smtVector) {
	id := vec.ID
	leaves := stateToLeaves(t, vec.ResultingState)
	expectedRoot := mustHash(t, vec.ExpectedRoot)

	// 1. Root computation.
	if got := rootOfLeaves(leaves); got != expectedRoot {
		t.Errorf("%s: rootOfLeaves = %x, want %x", id, got, expectedRoot)
	}

	// 2. Leaf hashes.
	for pathHex, lhHex := range vec.ExpLeafHashes {
		valHex, ok := vec.ResultingState[pathHex]
		if !ok {
			t.Errorf("%s: expected_leaf_hashes key %s not in resulting_state", id, pathHex)
			continue
		}
		if got, want := LeafHash(mustHash(t, pathHex), hexValue(t, valHex)), mustHash(t, lhHex); got != want {
			t.Errorf("%s: LeafHash(%s) = %x, want %x", id, pathHex, got, want)
		}
	}
	if vec.LeafHashEmpty != "" {
		if got, want := LeafHash(types.Hash{}, []byte{}), mustHash(t, vec.LeafHashEmpty); got != want {
			t.Errorf("%s: LeafHash(zero path, empty value) = %x, want %x", id, got, want)
		}
	}

	// 3. Roots before and after.
	if vec.RootBefore != "" {
		if got, want := rootOfLeaves(stateToLeaves(t, vec.InitialState)), mustHash(t, vec.RootBefore); got != want {
			t.Errorf("%s: root of initial_state = %x, want root_before %x", id, got, want)
		}
	}
	if vec.RootAfter != "" && mustHash(t, vec.RootAfter) != expectedRoot {
		t.Errorf("%s: root_after %s != expected_root %s", id, vec.RootAfter, vec.ExpectedRoot)
	}

	// 4. CompactTree driven by the vector's operations.
	ct := NewCompactTree()
	if len(vec.Operations) > 0 {
		for pathHex, valHex := range vec.InitialState {
			ct.Insert(Path(mustHash(t, pathHex)), hexValue(t, valHex))
		}
		if vec.RootBefore != "" {
			if got, want := ct.Root(), mustHash(t, vec.RootBefore); got != want {
				t.Errorf("%s: CompactTree root_before = %x, want %x", id, got, want)
			}
		}
		acc := copyState(vec.InitialState)
		for i, op := range vec.Operations {
			applyOpTree(t, ct, op)
			applyOp(t, acc, op)
			if len(vec.Steps) > 0 {
				step := vec.Steps[i]
				if got, want := ct.Root(), mustHash(t, step.IncrementalRoot); got != want {
					t.Errorf("%s: CompactTree step %d: root = %x, want %x", id, i+1, got, want)
				}
				if got, want := rootOfLeaves(stateToLeaves(t, acc)), mustHash(t, step.FullRoot); got != want {
					t.Errorf("%s: step %d: full recompute = %x, want %x", id, i+1, got, want)
				}
			}
		}
	} else {
		for pathHex, valHex := range vec.ResultingState {
			ct.Insert(Path(mustHash(t, pathHex)), hexValue(t, valHex))
		}
	}
	if got := ct.Root(); got != expectedRoot {
		t.Errorf("%s: CompactTree root = %x, want %x", id, got, expectedRoot)
	}

	// 5. Nodes.
	if vec.ExpectedNodes != nil {
		want := map[nodeKey]bool{}
		for _, n := range *vec.ExpectedNodes {
			l, r, h := mustHash(t, n.Left), mustHash(t, n.Right), mustHash(t, n.Hash)
			if got := InternalHash(uint8(n.Level), l, r); got != h {
				t.Errorf("%s: InternalHash(%d, %s, %s) = %x, want %s", id, n.Level, n.Left, n.Right, got, n.Hash)
			}
			want[nodeKey{n.Level, n.Left, n.Right, n.Hash}] = true
		}
		got := map[nodeKey]bool{}
		collectNodes(ct.root, got)
		if len(got) != len(want) {
			t.Errorf("%s: CompactTree has %d internal nodes, vector has %d", id, len(got), len(want))
		}
		for k := range want {
			if !got[k] {
				t.Errorf("%s: vector node level=%d left=%s right=%s hash=%s missing from CompactTree",
					id, k.level, k.left, k.right, k.hash)
			}
		}
	}

	// 6. Proofs.
	paths := make([]Path, 0, len(leaves))
	values := make([][]byte, 0, len(leaves))
	for _, l := range leaves {
		paths = append(paths, Path(l.path))
		values = append(values, l.value)
	}
	for _, p := range []*smtProofVector{vec.InclusionProof, vec.NonIncProof} {
		if p != nil {
			checkProofVector(t, id, p, expectedRoot, paths, values, ct)
		}
	}

	// 7. Present-empty vs absent.
	if vec.AssertDistinct {
		rootAbsent, rootPresEmp := mustHash(t, vec.RootAbsent), mustHash(t, vec.RootPresentEmp)
		if rootAbsent == rootPresEmp {
			t.Errorf("%s: root_absent == root_present_empty, expected distinct", id)
		}
		if expectedRoot != rootPresEmp {
			t.Errorf("%s: expected_root %x != root_present_empty %x", id, expectedRoot, rootPresEmp)
		}
		nonEmpty := map[string]string{}
		for k, v := range vec.ResultingState {
			if v != "" {
				nonEmpty[k] = v
			}
		}
		if got := rootOfLeaves(stateToLeaves(t, nonEmpty)); got != rootAbsent {
			t.Errorf("%s: root without zero-length entries = %x, want root_absent %x", id, got, rootAbsent)
		}
	}

	// 8. CV-PATH-1: the path-native verifier accepts the vector key as
	//    a path; the key-hashing verifier does not accept the identical
	//    bytes used as a raw key.
	if id == "CV-PATH-1" && vec.InclusionProof != nil {
		p := vec.InclusionProof
		key := mustHash(t, p.Key)
		value := hexValue(t, *p.Value)
		proof := mustDecodeHex(t, p.Serialized)
		if ok, err := VerifyProofByPath(expectedRoot, Path(key), value, proof); err != nil || !ok {
			t.Errorf("CV-PATH-1: VerifyProofByPath ok=%v err=%v, want accepted", ok, err)
		}
		if ok, err := VerifyProof(expectedRoot, key[:], value, proof); err == nil && ok {
			t.Errorf("CV-PATH-1: VerifyProof(path-as-key) accepted, want rejected (double-hash)")
		}
	}
}

// checkInvalidProofs: every listed byte string is rejected at its
// stage.
func checkInvalidProofs(t *testing.T, vec smtVector) {
	for _, ip := range vec.InvalidProofs {
		proof := mustDecodeHex(t, ip.Serialized)
		root, key := mustHash(t, ip.Root), Path(mustHash(t, ip.Key))

		_, derr := decodeProof(proof)
		if (derr != nil) != (ip.RejectedAt == "decode") {
			t.Errorf("%s (%s): decodeProof err = %v, rejected_at = %q", vec.ID, ip.Reason, derr, ip.RejectedAt)
		}

		var ok bool
		var err error
		switch ip.Claim {
		case "present":
			var value []byte
			if ip.Value != nil {
				value = hexValue(t, *ip.Value)
			}
			ok, err = VerifyProofByPath(root, key, value, proof)
		case "absent":
			ok, err = VerifyAbsenceByPath(root, key, proof)
		default:
			t.Fatalf("%s (%s): unknown claim %q", vec.ID, ip.Reason, ip.Claim)
		}
		if ok {
			t.Errorf("%s (%s): verifier accepted", vec.ID, ip.Reason)
		}
		if ip.RejectedAt == "decode" && err != ErrProofMalformed {
			t.Errorf("%s (%s): err = %v, want ErrProofMalformed", vec.ID, ip.Reason, err)
		}
		if ip.RejectedAt == "verify" && err != nil {
			t.Errorf("%s (%s): err = %v, want nil", vec.ID, ip.Reason, err)
		}
	}
}

// checkAppliesTo: the exported path-native API reproduces every listed
// expected_root.
func checkAppliesTo(t *testing.T, vec smtVector, byID map[string]smtVector) {
	for _, id := range vec.AppliesTo {
		target, ok := byID[id]
		if !ok {
			t.Errorf("%s: applies_to %s has no matching vector", vec.ID, id)
			continue
		}
		paths := make([]Path, 0, len(target.ResultingState))
		values := make([][]byte, 0, len(target.ResultingState))
		for pathHex, valHex := range target.ResultingState {
			paths = append(paths, Path(mustHash(t, pathHex)))
			values = append(values, hexValue(t, valHex))
		}
		got, err := RootOfLeaves(paths, values)
		if err != nil {
			t.Errorf("%s: RootOfLeaves: %v", id, err)
			continue
		}
		if want := mustHash(t, target.ExpectedRoot); got != want {
			t.Errorf("%s: RootOfLeaves = %x, want %x", id, got, want)
		}
	}
}

// checkDiffSteps: incremental application equals full recompute at
// every step, for a sequence that batches multiple entries per
// StateDiff and mixes an EMPTY delete with a present-empty write within
// one diff.
func checkDiffSteps(t *testing.T, vec smtVector) {
	acc := map[string]string{}
	ct := NewCompactTree()
	for i, step := range vec.DiffSteps {
		for _, entry := range step.Diff {
			if entry.NewValue == "EMPTY" {
				delete(acc, entry.Key)
				ct.Delete(Path(mustHash(t, entry.Key)))
				continue
			}
			acc[entry.Key] = entry.NewValue
			ct.Insert(Path(mustHash(t, entry.Key)), hexValue(t, entry.NewValue))
		}
		wantRoot := mustHash(t, step.IncrementalRoot)
		if got := ct.Root(); got != wantRoot {
			t.Errorf("%s step %d: CompactTree root = %x, want %x", vec.ID, i, got, wantRoot)
		}
		if got := rootOfLeaves(stateToLeaves(t, acc)); got != wantRoot {
			t.Errorf("%s step %d: incremental root = %x, want %x", vec.ID, i, got, wantRoot)
		}
		// The vector's own declared per-step state must give the same
		// root.
		if got := rootOfLeaves(stateToLeaves(t, step.ResultingState)); got != wantRoot {
			t.Errorf("%s step %d: declared resulting_state root = %x, want incremental_root %x",
				vec.ID, i, got, wantRoot)
		}
	}
}

// checkStateless: each witness verifies against the pre-state root and
// is the canonical proof; applying the statediff gives the post-state
// root.
func checkStateless(t *testing.T, vec smtVector, all []smtVector) {
	pre := mustHash(t, vec.PreStateRoot)

	var state map[string]string
	for _, v := range all {
		for _, cand := range []map[string]string{v.InitialState, v.ResultingState} {
			if cand != nil && rootOfLeaves(stateToLeaves(t, cand)) == pre {
				state = cand
			}
		}
		if state != nil {
			break
		}
	}
	if state == nil {
		t.Fatalf("%s: no vector state hashes to pre_state_root %s", vec.ID, vec.PreStateRoot)
	}

	leaves := stateToLeaves(t, state)
	paths := make([]Path, 0, len(leaves))
	values := make([][]byte, 0, len(leaves))
	for _, l := range leaves {
		paths = append(paths, Path(l.path))
		values = append(values, l.value)
	}

	for _, w := range vec.Witnesses {
		key := Path(mustHash(t, w.Key))
		proof := mustDecodeHex(t, w.Proof)
		var ok bool
		var err error
		if w.Value != nil {
			if state[w.Key] != *w.Value {
				t.Errorf("%s: witness %s value %q != pre-state %q", vec.ID, w.Key, *w.Value, state[w.Key])
			}
			ok, err = VerifyProofByPath(pre, key, hexValue(t, *w.Value), proof)
		} else {
			if _, in := state[w.Key]; in {
				t.Errorf("%s: absence witness %s is present in the pre-state", vec.ID, w.Key)
			}
			ok, err = VerifyAbsenceByPath(pre, key, proof)
		}
		if err != nil || !ok {
			t.Errorf("%s: witness %s ok=%v err=%v, want accepted", vec.ID, w.Key, ok, err)
		}
		_, _, want, perr := ProveByPath(paths, values, key)
		if perr != nil {
			t.Fatalf("%s: ProveByPath: %v", vec.ID, perr)
		}
		if !bytes.Equal(proof, want) {
			t.Errorf("%s: witness %s is not the canonical proof:\n  got  %x\n  want %x", vec.ID, w.Key, proof, want)
		}
	}

	post := copyState(state)
	ct := NewCompactTree()
	for k, v := range state {
		ct.Insert(Path(mustHash(t, k)), hexValue(t, v))
	}
	for _, e := range vec.StateDiff {
		if e.NewValue == "EMPTY" {
			delete(post, e.Key)
			ct.Delete(Path(mustHash(t, e.Key)))
		} else {
			post[e.Key] = e.NewValue
			ct.Insert(Path(mustHash(t, e.Key)), hexValue(t, e.NewValue))
		}
	}
	wantPost := mustHash(t, vec.PostStateRoot)
	if got := rootOfLeaves(stateToLeaves(t, post)); got != wantPost {
		t.Errorf("%s: post-state root = %x, want %x", vec.ID, got, wantPost)
	}
	if got := ct.Root(); got != wantPost {
		t.Errorf("%s: CompactTree post-state root = %x, want %x", vec.ID, got, wantPost)
	}
}
