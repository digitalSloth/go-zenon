package db

import (
	"path/filepath"
	"testing"

	"github.com/zenon-network/go-zenon/common"
)

func TestNewReadOnlyLevelDBManagerReadsExistingLedger(t *testing.T) {
	dir := t.TempDir()
	writer := mustNewLevelDBManager(t, dir)
	for seed := int64(1); seed <= 3; seed++ {
		common.FailIfErr(t, writer.Add(newMockTransaction(seed, writer.Frontier())))
	}
	want := GetFrontierIdentifier(writer.Frontier())
	common.Expect(t, want.Height, uint64(3))
	common.FailIfErr(t, writer.Stop())

	reader, err := NewReadOnlyLevelDBManager(dir)
	common.FailIfErr(t, err)
	t.Cleanup(func() { common.FailIfErr(t, reader.Stop()) })

	common.Expect(t, GetFrontierIdentifier(reader.Frontier()), want)
	common.ExpectTrue(t, reader.Get(want) != nil)
	common.ExpectTrue(t, reader.GetPatch(want) != nil)
}

func TestNewReadOnlyLevelDBManagerRejectsWrites(t *testing.T) {
	dir := t.TempDir()
	writer := mustNewLevelDBManager(t, dir)
	common.FailIfErr(t, writer.Add(newMockTransaction(1, writer.Frontier())))
	common.FailIfErr(t, writer.Stop())

	reader, err := NewReadOnlyLevelDBManager(dir)
	common.FailIfErr(t, err)
	t.Cleanup(func() { common.FailIfErr(t, reader.Stop()) })

	before := GetFrontierIdentifier(reader.Frontier())
	common.ExpectTrue(t, reader.Add(newMockTransaction(2, reader.Frontier())) != nil)
	common.ExpectTrue(t, reader.Pop() != nil)
	common.Expect(t, GetFrontierIdentifier(reader.Frontier()), before)
}

func TestNewReadOnlyLevelDBManagerFailsOnMissingDir(t *testing.T) {
	m, err := NewReadOnlyLevelDBManager(filepath.Join(t.TempDir(), "absent"))
	common.ExpectTrue(t, err != nil)
	common.ExpectTrue(t, m == nil)
}
