package fastboot

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestV2014_5_1_PreviewCacheInvalidatesOnInteriorSamplingGapByteEdit verifies that editing a single
// byte inside what used to be a sampling gap between 32-point windows (with identical file size and
// identical mtime) still invalidates the preview cache and returns the updated archive SHA-256.
func TestV2014_5_1_PreviewCacheInvalidatesOnInteriorSamplingGapByteEdit(t *testing.T) {
	archivePath := filepath.Join(t.TempDir(), "gap_rom.tgz")

	// Build a ~2 MiB archive so 32-point sampling windows (4 KiB every ~64 KiB) would leave ~60 KiB gaps.
	payloadA := bytes.Repeat([]byte("A"), 2<<20)
	payloadB := append([]byte(nil), payloadA...)

	// Flip 1 byte at ~32 KiB inside payload (right in the middle of the gap between old sample point 0 and 1).
	gapIndex := 32 * 1024
	payloadB[gapIndex] = 'Q'

	bytesA := buildPaddedFastbootTGZBytes(t, payloadA)
	bytesB := buildPaddedFastbootTGZBytes(t, payloadB)
	if len(bytesA) != len(bytesB) {
		t.Fatalf("expected identical archive sizes, got %d vs %d", len(bytesA), len(bytesB))
	}

	if err := os.WriteFile(archivePath, bytesA, 0o644); err != nil {
		t.Fatal(err)
	}
	stA, err := os.Stat(archivePath)
	if err != nil {
		t.Fatal(err)
	}

	prev1, err := Inspect(context.Background(), archivePath, nil)
	if err != nil {
		t.Fatalf("first Inspect failed: %v", err)
	}

	// Overwrite with gap-edited bytes while preserving exact same size and mtime.
	if err := os.WriteFile(archivePath, bytesB, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(archivePath, stA.ModTime(), stA.ModTime()); err != nil {
		t.Fatal(err)
	}

	prev2, err := Inspect(context.Background(), archivePath, nil)
	if err != nil {
		t.Fatalf("second Inspect failed: %v", err)
	}
	if prev1.SHA256 == prev2.SHA256 {
		t.Fatalf("preview cache returned stale SHA256 %s after sampling-gap byte modification with identical size+mtime", prev2.SHA256)
	}
}
