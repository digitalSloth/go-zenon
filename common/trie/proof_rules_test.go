package trie

import (
	"testing"

	"github.com/zenon-network/go-zenon/common/types"
)

// proofRulesFixture is a three-leaf tree with its path-native proofs.
func proofRulesFixture(t *testing.T) (root types.Hash, paths []Path, values [][]byte) {
	t.Helper()
	for i := 0; i < 3; i++ {
		paths = append(paths, Path(types.NewHash([]byte{0xC0, byte(i)})))
		values = append(values, []byte{byte(i), 7})
	}
	root, err := RootOfLeaves(paths, values)
	if err != nil {
		t.Fatal(err)
	}
	return root, paths, values
}

// TestDecodeProofStructuralRules checks each decoder rule on its own byte string.
func TestDecodeProofStructuralRules(t *testing.T) {
	_, paths, values := proofRulesFixture(t)
	_, _, inclusion, err := ProveByPath(paths, values, paths[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(inclusion) < proofHeaderBytes+types.HashSize {
		t.Fatalf("fixture proof has %d bytes, want at least one sibling", len(inclusion))
	}

	zeroSibling := append([]byte{}, inclusion...)
	for i := proofHeaderBytes; i < proofHeaderBytes+types.HashSize; i++ {
		zeroSibling[i] = 0
	}
	emptyWithLevel := make([]byte, proofHeaderBytes+types.HashSize)
	emptyWithLevel[1] = 0x80
	for i := proofHeaderBytes; i < len(emptyWithLevel); i++ {
		emptyWithLevel[i] = 1
	}
	kind3 := append([]byte{}, inclusion...)
	kind3[0] = 3
	kind255 := append([]byte{}, inclusion...)
	kind255[0] = 255
	cases := []struct {
		name  string
		proof []byte
		ok    bool
	}{
		{"valid inclusion", inclusion, true},
		{"kind 0, no levels", make([]byte, proofHeaderBytes), true},
		{"kind 0, a level set", emptyWithLevel, false},
		{"kind 3", kind3, false},
		{"kind 255", kind255, false},
		{"zero sibling", zeroSibling, false},
		{"one sibling missing", inclusion[:len(inclusion)-types.HashSize], false},
		{"one byte short", inclusion[:len(inclusion)-1], false},
		{"one byte long", append(append([]byte{}, inclusion...), 0), false},
		{"header only with a level set", append([]byte{1, 0x80}, make([]byte, 31)...), false},
	}
	for _, c := range cases {
		_, err := decodeProof(c.proof)
		if c.ok && err != nil {
			t.Errorf("%s: unexpected error %v", c.name, err)
		}
		if !c.ok && err != ErrProofMalformed {
			t.Errorf("%s: err = %v, want ErrProofMalformed", c.name, err)
		}
	}
}

// TestDecodeProofRoundTrip checks that decodeProof inverts encodeProof, with levels ascending.
func TestDecodeProofRoundTrip(t *testing.T) {
	_, paths, values := proofRulesFixture(t)
	for _, target := range append(append([]Path{}, paths...), Path(types.NewHash([]byte("absent")))) {
		_, _, proof, err := ProveByPath(paths, values, target)
		if err != nil {
			t.Fatal(err)
		}
		w, err := decodeProof(proof)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		for i := 1; i < len(w.levels); i++ {
			if w.levels[i] <= w.levels[i-1] {
				t.Fatalf("levels not ascending: %v", w.levels)
			}
		}
		if got := encodeProof(w); string(got) != string(proof) {
			t.Fatalf("re-encoded proof differs:\n  got  %x\n  want %x", got, proof)
		}
	}
}

// TestVerifyWellFormedMismatchIsFalseNil checks that a well-formed proof that does not prove the
// claim returns (false, nil), never an error.
func TestVerifyWellFormedMismatchIsFalseNil(t *testing.T) {
	root, paths, values := proofRulesFixture(t)
	absent := Path(types.NewHash([]byte("absent")))
	_, _, inclusion, _ := ProveByPath(paths, values, paths[0])
	_, _, absence, _ := ProveByPath(paths, values, absent)
	_, _, emptyProof, _ := ProveByPath(nil, nil, absent)

	check := func(name string, ok bool, err error) {
		t.Helper()
		if ok || err != nil {
			t.Errorf("%s: got (%v, %v), want (false, nil)", name, ok, err)
		}
	}
	ok, err := VerifyAbsenceByPath(root, paths[0], inclusion)
	check("absence claim on an inclusion proof", ok, err)
	ok, err = VerifyProofByPath(root, absent, []byte("x"), absence)
	check("presence claim on an absence proof", ok, err)
	ok, err = VerifyAbsenceByPath(root, absent, emptyProof)
	check("empty-tree proof against a non-empty root", ok, err)
	ok, err = VerifyProofByPath(emptyHash, absent, []byte("x"), emptyProof)
	check("presence claim on an empty-tree proof", ok, err)
	ok, err = VerifyAbsenceByPath(root, paths[0], absence)
	check("absence proof for a different path", ok, err)

	if ok, err := VerifyAbsenceByPath(emptyHash, absent, emptyProof); !ok || err != nil {
		t.Errorf("empty-tree absence: got (%v, %v), want (true, nil)", ok, err)
	}
}

// TestVerifyAbsenceRejectsOtherLeafOffPath checks that a kind 2 proof whose other leaf does not
// share the target's bits at every recorded level is rejected.
func TestVerifyAbsenceRejectsOtherLeafOffPath(t *testing.T) {
	root, paths, values := proofRulesFixture(t)
	absent := Path(types.NewHash([]byte("absent")))
	_, _, absence, err := ProveByPath(paths, values, absent)
	if err != nil {
		t.Fatal(err)
	}
	w, err := decodeProof(absence)
	if err != nil || w.kind != proofKindAbsent || len(w.levels) == 0 {
		t.Fatalf("fixture is not a kind 2 proof with levels: %v %v", w, err)
	}
	if ok, err := VerifyAbsenceByPath(root, absent, absence); !ok || err != nil {
		t.Fatalf("untampered absence proof: got (%v, %v)", ok, err)
	}
	w.otherPath[w.levels[0]>>3] ^= 1 << (7 - uint(w.levels[0]&7))
	if ok, err := VerifyAbsenceByPath(root, absent, encodeProof(w)); ok || err != nil {
		t.Fatalf("other leaf off the walk: got (%v, %v), want (false, nil)", ok, err)
	}
}

// TestHashDomainSeparation checks that leaf and node preimages are tagged and that a node hash
// binds its level.
func TestHashDomainSeparation(t *testing.T) {
	a, b := types.NewHash([]byte("a")), types.NewHash([]byte("b"))
	if InternalHash(3, a, b) == InternalHash(4, a, b) {
		t.Error("InternalHash ignores the level")
	}
	if InternalHash(3, a, b) == InternalHash(3, b, a) {
		t.Error("InternalHash ignores child order")
	}
	if LeafHash(a, nil) == emptyHash || InternalHash(0, a, b) == emptyHash {
		t.Error("a hash equals the empty root")
	}
	if LeafHash(a, []byte{}) != LeafHash(a, nil) {
		t.Error("nil and empty values hash differently")
	}
	if LeafHash(a, []byte{1}) == LeafHash(a, []byte{1, 0}) {
		t.Error("LeafHash ignores the value length")
	}
}
