package trie

import (
	"testing"

	"github.com/zenon-network/go-zenon/common/db"
	"github.com/zenon-network/go-zenon/common/types"
)

func buildTree(t *testing.T, kv map[string][]byte) (*Tree, types.HashHeight, types.Hash) {
	t.Helper()
	tr := newMemTree(t)
	p := db.NewPatch()
	for k, v := range kv {
		p.Put([]byte(k), v)
	}
	if err := tr.Update(p); err != nil {
		t.Fatal(err)
	}
	id := hh(1)
	if err := tr.Commit(id); err != nil {
		t.Fatal(err)
	}
	root, err := tr.Root(id)
	if err != nil {
		t.Fatal(err)
	}
	return tr, id, root
}

func TestProofInclusionRoundTrip(t *testing.T) {
	kv := map[string][]byte{
		string(accountKey(0x03, 0x01)): []byte("one"),
		string(accountKey(0x03, 0x02)): []byte("two"),
		string(accountKey(0x04, 0x03)): []byte("three"),
	}
	tr, id, root := buildTree(t, kv)

	for k, v := range kv {
		value, proof, err := tr.Prove(id, []byte(k))
		if err != nil {
			t.Fatalf("Prove(%x): %v", k, err)
		}
		if string(value) != string(v) {
			t.Fatalf("Prove value = %q, want %q", value, v)
		}
		ok, err := VerifyProof(root, []byte(k), value, proof)
		if err != nil || !ok {
			t.Fatalf("VerifyProof(%x) ok=%v err=%v", k, ok, err)
		}

		// Tampering must be caught.
		if ok, _ := VerifyProof(root, []byte(k), []byte("wrong"), proof); ok {
			t.Fatalf("verify accepted a wrong value")
		}
		bad := root
		bad[0] ^= 0xff
		if ok, _ := VerifyProof(bad, []byte(k), value, proof); ok {
			t.Fatalf("verify accepted a wrong root")
		}
		tampered := append([]byte{}, proof...)
		tampered[len(tampered)-1] ^= 0xff // flip a bit of the last sibling or the level bitmap
		if ok, _ := VerifyProof(root, []byte(k), value, tampered); ok {
			t.Fatalf("verify accepted a tampered proof")
		}
	}
}

func TestProofAbsenceRoundTrip(t *testing.T) {
	kv := map[string][]byte{
		string(accountKey(0x03, 0x01)): []byte("one"),
		string(accountKey(0x04, 0x02)): []byte("two"),
	}
	tr, id, root := buildTree(t, kv)

	absent := []byte{0x09, 0xaa, 0xbb}
	value, proof, err := tr.Prove(id, absent)
	if err != nil {
		t.Fatalf("Prove(absent): %v", err)
	}
	if value != nil {
		t.Fatalf("absent key returned a value: %q", value)
	}
	ok, err := VerifyAbsence(root, absent, proof)
	if err != nil || !ok {
		t.Fatalf("VerifyAbsence ok=%v err=%v", ok, err)
	}

	// An absence proof must not verify as an inclusion proof, and vice versa.
	if ok, _ := VerifyProof(root, absent, []byte("x"), proof); ok {
		t.Fatalf("absence proof verified as inclusion")
	}
	if _, incProof, _ := tr.Prove(id, accountKey(0x03, 0x01)); true {
		if ok, _ := VerifyAbsence(root, accountKey(0x03, 0x01), incProof); ok {
			t.Fatalf("inclusion proof verified as absence")
		}
	}
}

func TestProofRejectsUnknownKind(t *testing.T) {
	tr, id, root := buildTree(t, map[string][]byte{string(accountKey(0x03, 0x01)): []byte("v")})
	absent := []byte{0x09, 0x99}
	_, proof, err := tr.Prove(id, absent)
	if err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte{}, proof...)
	tampered[0] = 3
	if _, err := VerifyAbsence(root, absent, tampered); err != ErrProofMalformed {
		t.Fatalf("expected ErrProofMalformed for kind 3, got %v", err)
	}
}

// TestDecodeProofLengths pins the decoder's length rules at the
// boundaries.
func TestDecodeProofLengths(t *testing.T) {
	kind2 := func(levels int, tail int) []byte {
		b := make([]byte, proofHeaderBytes+levels*types.HashSize+tail)
		b[0] = proofKindAbsent
		for i := 0; i < levels; i++ {
			bitmapSet(b[1:proofHeaderBytes], i)
			for j := 0; j < types.HashSize; j++ {
				b[proofHeaderBytes+i*types.HashSize+j] = 1
			}
		}
		return b
	}
	cases := []struct {
		name  string
		proof []byte
		ok    bool
	}{
		{"empty input", nil, false},
		{"32 bytes", make([]byte, 32), false},
		{"kind 2, one level, 67-byte tail", kind2(1, otherLeafBytes-1), false},
		{"kind 2, all 256 levels, 8293 bytes", kind2(256, otherLeafBytes), true},
		{"kind 2, all 256 levels, one trailing byte", append(kind2(256, otherLeafBytes), 0), false},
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
	if n := len(kind2(256, otherLeafBytes)); n != 8293 {
		t.Fatalf("longest proof is %d bytes, want 8293", n)
	}
}

func TestProofRejectsTrailingBytes(t *testing.T) {
	tr, id, root := buildTree(t, map[string][]byte{string(accountKey(0x03, 0x01)): []byte("v")})
	absent := []byte{0x09, 0x99}
	_, proof, err := tr.Prove(id, absent)
	if err != nil {
		t.Fatal(err)
	}
	// Append a trailing byte — must be rejected.
	tampered := append(append([]byte{}, proof...), 0x00)
	if _, err := VerifyAbsence(root, absent, tampered); err != ErrProofMalformed {
		t.Fatalf("expected ErrProofMalformed for trailing bytes, got %v", err)
	}
}

func TestProofWrongKeyRejected(t *testing.T) {
	kv := map[string][]byte{string(accountKey(0x03, 0x01)): []byte("v")}
	tr, id, root := buildTree(t, kv)
	_, proof, err := tr.Prove(id, accountKey(0x03, 0x01))
	if err != nil {
		t.Fatal(err)
	}
	// Same proof, different key: the leaf hash binds the path, so the
	// root does not match.
	if ok, err := VerifyProof(root, accountKey(0x03, 0x02), []byte("v"), proof); ok || err != nil {
		t.Fatalf("expected (false, nil), got (%v, %v)", ok, err)
	}
}

func TestProofSizeWithinCap(t *testing.T) {
	const maxDataLength = 16384 // vm/constants/plasma.go MaxDataLength
	tr := newMemTree(t)
	p := db.NewPatch()
	for i := 0; i < 500; i++ {
		k := accountKey(0x03, byte(i), byte(i>>8))
		p.Put(k, []byte{byte(i)})
	}
	if err := tr.Update(p); err != nil {
		t.Fatal(err)
	}
	id := hh(1)
	if err := tr.Commit(id); err != nil {
		t.Fatal(err)
	}
	_, proof, err := tr.Prove(id, accountKey(0x03, 0x00, 0x00))
	if err != nil {
		t.Fatal(err)
	}
	if len(proof) > maxDataLength {
		t.Fatalf("proof size %d exceeds 16KB cap", len(proof))
	}
}
