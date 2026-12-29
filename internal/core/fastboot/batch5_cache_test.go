package fastboot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func buildPaddedFastbootTGZBytes(t *testing.T, imgPayload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.NoCompression)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(gz)
	writeEntry := func(name string, data []byte) {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	// Surround the middle payload with >8 KiB head and >8 KiB tail so head/tail 4 KiB bytes stay identical!
	writeEntry("rom/flash_all.bat", bytes.Repeat([]byte("REM HEADER LINE\r\n"), 600))
	writeEntry("rom/images/boot.img", imgPayload)
	writeEntry("rom/tail_pad.txt", bytes.Repeat([]byte("TAIL PADDING DATA\n"), 600))
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBatch5_1_PreviewCacheInvalidatesOnMiddleByteEditSameSizeMtime(t *testing.T) {
	archivePath := filepath.Join(t.TempDir(), "rom.tgz")

	payloadA := bytes.Repeat([]byte("A"), 16*1024)
	payloadB := bytes.Repeat([]byte("A"), 16*1024)
	payloadB[len(payloadB)/2] = 'Z' // Modify middle byte only, keeping exact same uncompressed & compressed size!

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

	// Overwrite with middle-modified archive AND restore exact same mtime!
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
		t.Fatalf("preview cache returned stale SHA256 %s after middle-byte modification with identical size+mtime", prev2.SHA256)
	}

	// Also verify multi-point stratified sampling mode (> fullHashCacheThresholdBytes) catches middle-byte changes.
	origThresh := fullHashCacheThresholdBytes
	fullHashCacheThresholdBytes = 1024
	defer func() { fullHashCacheThresholdBytes = origThresh }()

	fpB, okB := computeArchiveFingerprint(archivePath, int64(len(bytesB)))
	if !okB {
		t.Fatal("computeArchiveFingerprint failed on B")
	}
	if err := os.WriteFile(archivePath, bytesA, 0o644); err != nil {
		t.Fatal(err)
	}
	fpA, okA := computeArchiveFingerprint(archivePath, int64(len(bytesA)))
	if !okA {
		t.Fatal("computeArchiveFingerprint failed on A")
	}
	if fpA == fpB {
		t.Fatalf("32-point stratified fingerprint failed to detect middle-byte change")
	}
}
