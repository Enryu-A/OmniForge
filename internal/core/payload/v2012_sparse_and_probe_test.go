package payload

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestV2012_3_2_ZeroDeclaredSizeSparseOffsetBombRejected(t *testing.T) {
	// 1. Pre-estimate rejects StartBlock + NumBlocks exceeding budget even when NewPartitionInfo is nil / Size == 0.
	sparseParts := []PartitionUpdate{
		{
			PartitionName:    "sparse_bomb",
			NewPartitionInfo: &PartitionInfoMeta{Size: 0},
			Operations: []InstallOperation{
				{
					Type:       OpZero,
					DstExtents: []Extent{{StartBlock: 1_000_000_000, NumBlocks: 1}}, // 4 TB offset, only 4 KiB written!
				},
			},
		},
	}
	if _, err := estimateSelectedPayloadBytes(sparseParts, 4096); err == nil {
		t.Fatalf("estimateSelectedPayloadBytes must reject huge StartBlock sparse offset even when Size == 0")
	}

	// 2. validateExtentBounds rejects huge StartBlock even when declaredSize == 0.
	smallBudget := newPayloadWriteBudget(64 * 1024)
	if err := validateExtentBounds(Extent{StartBlock: 1000, NumBlocks: 1}, 4096, 0, smallBudget); err == nil {
		t.Fatalf("validateExtentBounds must reject StartBlock exceeding budget when declaredSize == 0")
	}

	// 3. Runtime extentWriter & zeroExtents reject huge sparse offset BEFORE WriteAt touches disk.
	tmp := t.TempDir()
	outF, err := os.Create(filepath.Join(tmp, "out.img"))
	if err != nil {
		t.Fatal(err)
	}
	defer outF.Close()

	ew := newExtentWriter(outF, []Extent{{StartBlock: 1000, NumBlocks: 1}}, 4096, smallBudget)
	if _, err := ew.Write(bytes.Repeat([]byte("A"), 4096)); err == nil {
		t.Fatalf("extentWriter.Write must reject huge sparse offset before WriteAt")
	}
	if err := zeroExtents(outF, []Extent{{StartBlock: 1000, NumBlocks: 1}}, 4096, smallBudget); err == nil {
		t.Fatalf("zeroExtents must reject huge sparse offset before WriteAt")
	}
	st, err := outF.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != 0 {
		t.Fatalf("file must remain 0 bytes (rejected BEFORE WriteAt), got %d bytes", st.Size())
	}

	// 4. Cumulative logical span across multiple partitions rejects before exceeding budget.
	cumBudget := newPayloadWriteBudget(64 * 1024)
	f1, err := os.Create(filepath.Join(tmp, "p1.img"))
	if err != nil {
		t.Fatal(err)
	}
	defer f1.Close()
	f2, err := os.Create(filepath.Join(tmp, "p2.img"))
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()

	var p1Max, p2Max int64
	// Partition 1 writes 4 KiB at block 9 -> end offset 40 KiB (<= 64 KiB).
	ew1 := newExtentWriter(f1, []Extent{{StartBlock: 9, NumBlocks: 1}}, 4096, cumBudget)
	ew1.partMaxEnd = &p1Max
	if _, err := ew1.Write(bytes.Repeat([]byte("1"), 4096)); err != nil {
		t.Fatalf("partition 1 within budget failed: %v", err)
	}
	// Partition 2 writes 4 KiB at block 9 -> end offset 40 KiB -> cumulative logical span 80 KiB > 64 KiB -> reject!
	ew2 := newExtentWriter(f2, []Extent{{StartBlock: 9, NumBlocks: 1}}, 4096, cumBudget)
	ew2.partMaxEnd = &p2Max
	if _, err := ew2.Write(bytes.Repeat([]byte("2"), 4096)); err == nil {
		t.Fatalf("partition 2 cumulative sparse span (80 KiB > 64 KiB) must be rejected")
	}
	if st2, _ := f2.Stat(); st2.Size() != 0 {
		t.Fatalf("partition 2 must remain 0 bytes after pre-write rejection, got %d", st2.Size())
	}
}

func TestV2012_3_5_RemoteProbeBodyStallTimesOutPromptly(t *testing.T) {
	release := make(chan struct{})
	defer close(release)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-0/1048576")
		w.Header().Set("Content-Length", "1")
		w.WriteHeader(http.StatusPartialContent)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		// Stall body indefinitely after sending 206 headers.
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()

	start := time.Now()
	_, err := newHTTPRangeReaderAt(context.Background(), srv.URL+"/payload.bin", 200*time.Millisecond)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected newHTTPRangeReaderAt to fail with timeout when probe body stalls")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("probe body stall took too long (%v); timeout did not bound probe body read", elapsed)
	}
}
