package porting

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCheckELFDependenciesEmptyAndNonELFSafe(t *testing.T) {
	target := t.TempDir()
	donor := t.TempDir()
	_ = os.MkdirAll(filepath.Join(target, "lib64"), 0o755)
	_ = os.WriteFile(filepath.Join(target, "lib64", "libfake.so"), []byte("not-an-elf"), 0o644)

	rep, err := CheckELFDependencies(target, donor, nil)
	if err != nil {
		t.Fatalf("CheckELFDependencies should gracefully skip non-ELF files: %v", err)
	}
	if rep.ScannedBinaries != 0 || rep.MissingTotal != 0 {
		t.Fatalf("unexpected report: %+v", rep)
	}
}
