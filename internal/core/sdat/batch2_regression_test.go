package sdat

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 2.8: Second-rename failure in ImgToSdat must preserve original paired (.new.dat + .transfer.list) intact;
// exact 64 MiB transfer.list must NOT be falsely rejected, while 64 MiB + 1 byte must be rejected.
func TestBatch2_8_SdatPairCommitRollbackAndExact64MiBBoundary(t *testing.T) {
	// (a) Simulate 2nd rename failure (transfer.list) while an existing pair is present.
	outDir := t.TempDir()
	oldDatPath := filepath.Join(outDir, "system.new.dat")
	oldListPath := filepath.Join(outDir, "system.transfer.list")
	if err := os.WriteFile(oldDatPath, []byte("OLD-DAT-BYTES"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldListPath, []byte("OLD-LIST-BYTES"), 0o644); err != nil {
		t.Fatal(err)
	}

	inImg := filepath.Join(t.TempDir(), "system.img")
	if err := os.WriteFile(inImg, bytes.Repeat([]byte{0x42}, int(BlockSize)*2), 0o644); err != nil {
		t.Fatal(err)
	}

	origRename := sdatRenameFn
	t.Cleanup(func() { sdatRenameFn = origRename })
	sdatRenameFn = func(oldpath, newpath string) error {
		if strings.HasSuffix(newpath, ".transfer.list") {
			return errors.New("simulated 2nd rename failure")
		}
		return os.Rename(oldpath, newpath)
	}

	_, err := ConvertImgToSdat(context.Background(), ImgToSdatRequest{
		InputImagePath: inImg,
		OutputDir:      outDir,
		Partition:      "system",
	}, nil)
	if err == nil {
		t.Fatal("expected ImgToSdat to fail when 2nd rename fails")
	}
	if got, rErr := os.ReadFile(oldDatPath); rErr != nil || string(got) != "OLD-DAT-BYTES" {
		t.Fatalf("old system.new.dat was lost/corrupted on 2nd rename failure: err=%v got=%q", rErr, string(got))
	}
	if got, rErr := os.ReadFile(oldListPath); rErr != nil || string(got) != "OLD-LIST-BYTES" {
		t.Fatalf("old system.transfer.list was modified: err=%v got=%q", rErr, string(got))
	}

	// (b) Exact 64 MiB transfer.list must succeed; 64 MiB + 1 byte must be rejected.
	const limit = 64 << 20
	header := "4\n1\n0\n0\nerase 2,0,1\n"
	// Pad with blank lines (each 1 byte '\n') up to exact 64 MiB (stays under 500k non-empty lines!).
	padLen := limit - len(header)
	exactReader := io.MultiReader(
		strings.NewReader(header),
		&repeatByteReader{b: '\n', remaining: padLen},
	)
	if _, err := parseTransferListReader(exactReader, "exact-64m.transfer.list"); err != nil {
		t.Fatalf("exact 64 MiB transfer.list was falsely rejected: %v", err)
	}

	overReader := io.MultiReader(
		strings.NewReader(header),
		&repeatByteReader{b: '\n', remaining: padLen + 1},
	)
	if _, err := parseTransferListReader(overReader, "over-64m.transfer.list"); err == nil {
		t.Fatal("64 MiB + 1 byte transfer.list should have been rejected")
	}
}

type repeatByteReader struct {
	b         byte
	remaining int
}

func (r *repeatByteReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if n > r.remaining {
		n = r.remaining
	}
	for i := 0; i < n; i++ {
		p[i] = r.b
	}
	r.remaining -= n
	return n, nil
}
