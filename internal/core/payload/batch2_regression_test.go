package payload

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// 2.7: Short op output (no partition SHA) and multi-chunk small-write overflow must both fail cleanly.
func TestBatch2_7_ExtentWriterShortAndMultiChunkOverflow(t *testing.T) {
	// (a) Direct multi-chunk small-write overflow (< blockSize per Write) must fail immediately.
	f, err := os.CreateTemp(t.TempDir(), "ew-*.img")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ew := newExtentWriter(f, []Extent{{StartBlock: 0, NumBlocks: 1}}, 4096, nil)
	if _, err := ew.Write(make([]byte, 4096)); err != nil {
		t.Fatalf("filling exact capacity should succeed: %v", err)
	}
	// Now write small 16-byte chunks (< blockSize) past the end: MUST error!
	if _, err := ew.Write(make([]byte, 16)); err == nil {
		t.Fatal("expected small-chunk overflow past extent capacity to fail")
	}

	// (b) End-to-end short op without partition SHA-256 must fail and NOT leave output .img behind.
	payloadPath := filepath.Join(t.TempDir(), "short-op.bin")
	shortBlob := bytes.Repeat([]byte{0xAB}, 100) // Only 100 bytes for a 4096-byte extent!
	manifest := &DeltaArchiveManifest{
		BlockSize:    4096,
		MinorVersion: 0,
		Partitions: []PartitionUpdate{{
			PartitionName:    "boot",
			NewPartitionInfo: &PartitionInfoMeta{Size: 4096}, // No Hash!
			Operations: []InstallOperation{{
				Type:       OpReplace,
				DataOffset: 0,
				DataLength: uint64(len(shortBlob)),
				DstExtents: []Extent{{StartBlock: 0, NumBlocks: 1}},
			}},
		}},
	}
	mRaw := MarshalManifest(manifest)
	var hdr [24]byte
	copy(hdr[0:4], []byte(PayloadMagic))
	binary.BigEndian.PutUint64(hdr[4:12], PayloadVersion2)
	binary.BigEndian.PutUint64(hdr[12:20], uint64(len(mRaw)))
	var buf bytes.Buffer
	buf.Write(hdr[:])
	buf.Write(mRaw)
	buf.Write(shortBlob)
	if err := os.WriteFile(payloadPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(t.TempDir(), "out")
	_, err = ExtractPartitions(context.Background(), payloadPath, []string{"boot"}, outDir, ExtractOptions{}, nil)
	if err == nil {
		t.Fatal("expected short REPLACE op without partition SHA to fail, but extraction succeeded")
	}
	if _, statErr := os.Stat(filepath.Join(outDir, "images", "boot.img")); !os.IsNotExist(statErr) {
		t.Fatalf("corrupted boot.img should not remain on disk after short op error")
	}
}

// 2.9: BuildStructuralPayload must reject output==input and allow concurrent builds in the same dir without tmp collision.
func TestBatch2_9_StructuralPayloadRejectsOverwriteAndConcurrentBuilds(t *testing.T) {
	dir := t.TempDir()
	// (a) Input file literally named payload.bin in outDir -> must be rejected and untouched.
	inPayload := filepath.Join(dir, "payload.bin")
	origBytes := []byte("original-payload-content-do-not-overwrite")
	if err := os.WriteFile(inPayload, origBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildStructuralPayload(context.Background(), []string{inPayload}, dir, 4096, nil); err == nil {
		t.Fatal("expected BuildStructuralPayload to reject output==input path")
	}
	if got, _ := os.ReadFile(inPayload); !bytes.Equal(got, origBytes) {
		t.Fatalf("input payload.bin was corrupted: got %q", string(got))
	}

	// (b) Concurrent structural builds into the same directory must not collide on fixed tmp name.
	srcImg := filepath.Join(t.TempDir(), "boot.img")
	if err := os.WriteFile(srcImg, bytes.Repeat([]byte{0x5A}, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	sharedOut := t.TempDir()
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	paths := make(chan string, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, bErr := BuildStructuralPayload(context.Background(), []string{srcImg}, sharedOut, 4096, nil)
			if bErr != nil {
				errs <- bErr
				return
			}
			paths <- res.OutputPath
		}()
	}
	wg.Wait()
	close(errs)
	close(paths)
	for e := range errs {
		t.Fatalf("concurrent BuildStructuralPayload failed: %v", e)
	}
	seen := map[string]bool{}
	for p := range paths {
		if seen[p] {
			t.Fatalf("duplicate payload output path: %s", p)
		}
		seen[p] = true
		if _, err := Inspect(context.Background(), p); err != nil {
			t.Fatalf("resulting payload %s invalid after concurrent builds: %v", p, err)
		}
	}
	if len(seen) != 4 {
		t.Fatalf("expected 4 distinct payload outputs, got %d", len(seen))
	}
}
