package payload

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func makeTestPayloadFile(t *testing.T, partName string, data []byte) string {
	t.Helper()
	root := t.TempDir()
	img := filepath.Join(root, partName+".img")
	if err := os.WriteFile(img, data, 0o644); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(root, "built")
	res, err := BuildStructuralPayload(context.Background(), []string{img}, outDir, 4096, nil)
	if err != nil {
		t.Fatalf("BuildStructuralPayload failed: %v", err)
	}
	return res.OutputPath
}

func TestBatch3_1_OverflowWrapAndCumulativeBudgetLocalAndRemote(t *testing.T) {
	// 1. uint64 wraparound in extent / partition size sum must be rejected.
	wrapParts := []PartitionUpdate{
		{
			PartitionName: "wrap_a",
			NewPartitionInfo: &PartitionInfoMeta{
				Size: math.MaxUint64 - 4096,
			},
		},
		{
			PartitionName: "wrap_b",
			NewPartitionInfo: &PartitionInfoMeta{
				Size: 8192,
			},
		},
	}
	if _, err := estimateSelectedPayloadBytes(wrapParts, 4096); err == nil {
		t.Fatalf("expected uint64 wraparound partition sum to be rejected")
	}

	wrapExtent := []PartitionUpdate{
		{
			PartitionName: "wrap_ext",
			Operations: []InstallOperation{
				{
					Type: OpZero,
					DstExtents: []Extent{
						{StartBlock: 0, NumBlocks: (math.MaxUint64 / 4096) + 2},
					},
				},
			},
		},
	}
	if _, err := estimateSelectedPayloadBytes(wrapExtent, 4096); err == nil {
		t.Fatalf("expected uint64 extent multiplication overflow to be rejected")
	}

	// 2. Local + remote extraction aborted during write when cumulative cap is exceeded, cleaning up partials.
	data := bytes.Repeat([]byte("A"), 64*1024)
	payloadPath := makeTestPayloadFile(t, "boot", data)
	payloadBytes, err := os.ReadFile(payloadPath)
	if err != nil {
		t.Fatal(err)
	}

	origCap := maxTotalPayloadExtractBytes
	maxTotalPayloadExtractBytes = 16 * 1024 // 16 KiB cap for test
	defer func() { maxTotalPayloadExtractBytes = origCap }()

	localOut := filepath.Join(t.TempDir(), "local_out")
	if _, err := ExtractPartitions(context.Background(), payloadPath, nil, localOut, ExtractOptions{Workers: 1}, nil); err == nil {
		t.Fatalf("expected local ExtractPartitions to abort when exceeding cumulative cap")
	}
	if entries, _ := os.ReadDir(filepath.Join(localOut, "images")); len(entries) != 0 {
		t.Fatalf("expected partial local image cleanup, found %d files", len(entries))
	}

	// Remote HTTP Range server serving the 64 KiB payload under 16 KiB cap.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		parts := strings.Split(rng, "-")
		start, _ := strconv.ParseInt(parts[0], 10, 64)
		end, _ := strconv.ParseInt(parts[1], 10, 64)
		if end >= int64(len(payloadBytes)) {
			end = int64(len(payloadBytes)) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payloadBytes)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payloadBytes[start : end+1])
	}))
	defer srv.Close()

	remoteOut := filepath.Join(t.TempDir(), "remote_out")
	if _, err := ExtractRemotePayload(context.Background(), RemoteExtractRequest{
		URL:        srv.URL + "/payload.bin",
		OutputDir:  remoteOut,
		Workers:    1,
		HTTPTimeoutSec: 5,
	}, nil); err == nil {
		t.Fatalf("expected ExtractRemotePayload to abort when exceeding cumulative cap")
	}
	if entries, _ := os.ReadDir(filepath.Join(remoteOut, "images")); len(entries) != 0 {
		t.Fatalf("expected partial remote image cleanup, found %d files", len(entries))
	}

	// Also directly verify streaming budget enforcement inside extentWriter (bypassing pre-estimate).
	budget := newPayloadWriteBudget(8192)
	tmpF, err := os.CreateTemp(t.TempDir(), "ew-*.img")
	if err != nil {
		t.Fatal(err)
	}
	defer tmpF.Close()
	ew := newExtentWriter(tmpF, []Extent{{StartBlock: 0, NumBlocks: 4}}, 4096, budget)
	if _, err := ew.Write(make([]byte, 12*1024)); err == nil {
		t.Fatalf("expected extentWriter.Write to abort mid-write when budget exceeded")
	}
}

func TestBatch3_2_ManifestDecodeAbortsMidStreamOnExtentBomb(t *testing.T) {
	// Build a compact protobuf manifest with 1 partition and 1 op containing >2,000,000 empty DstExtents
	// (each empty Extent message in protobuf is only 2 bytes: tag 0x32 + len 0x00!).
	// Lowering maxManifestTotalExtents isn't even needed — 2M+1 * 2 bytes = ~4 MB, fast to test!
	var extBuf bytes.Buffer
	extBuf.Grow((maxManifestTotalExtents + 10) * 2)
	for i := 0; i < maxManifestTotalExtents+10; i++ {
		extBuf.WriteByte((6 << 3) | 2) // field 6 (dst_extents), wire type 2
		extBuf.WriteByte(0)            // empty Extent message
	}
	opBytes := extBuf.Bytes()

	var partBuf bytes.Buffer
	// field 1: partition_name = "bomb"
	partBuf.WriteByte((1 << 3) | 2)
	partBuf.WriteByte(4)
	partBuf.WriteString("bomb")
	// field 8: operations (length-delimited)
	partBuf.WriteByte((8 << 3) | 2)
	var lenVarint [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(lenVarint[:], uint64(len(opBytes)))
	partBuf.Write(lenVarint[:n])
	partBuf.Write(opBytes)

	var manBuf bytes.Buffer
	// field 13: partitions
	manBuf.WriteByte((13 << 3) | 2)
	n = binary.PutUvarint(lenVarint[:], uint64(partBuf.Len()))
	manBuf.Write(lenVarint[:n])
	manBuf.Write(partBuf.Bytes())

	start := time.Now()
	_, err := UnmarshalManifest(manBuf.Bytes())
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected UnmarshalManifest to reject extent bomb mid-decode")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("manifest bomb rejection took too long: %v", elapsed)
	}
}

func TestBatch3_10_RemoteRangeMissingHeaderMismatchAndSlowDrip(t *testing.T) {
	data := bytes.Repeat([]byte("R"), 16*1024)
	payloadPath := makeTestPayloadFile(t, "boot", data)
	payloadBytes, err := os.ReadFile(payloadPath)
	if err != nil {
		t.Fatal(err)
	}

	// Case 1: Probe succeeds, subsequent Range returns 206 WITHOUT Content-Range header -> must reject.
	srvMissingCR := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		if rng == "0-0" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payloadBytes)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payloadBytes[:1])
			return
		}
		// Omit Content-Range intentionally.
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payloadBytes[:min(len(payloadBytes), 65536)])
	}))
	defer srvMissingCR.Close()

	if _, err := ExtractRemotePayload(context.Background(), RemoteExtractRequest{
		URL:            srvMissingCR.URL + "/payload.bin",
		OutputDir:      filepath.Join(t.TempDir(), "missing_cr"),
		HTTPTimeoutSec: 3,
	}, nil); err == nil {
		t.Fatalf("expected missing Content-Range header to be rejected")
	}

	// Case 2: Wrong Content-Range interval -> must reject.
	srvWrongCR := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		if rng == "0-0" {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-0/%d", len(payloadBytes)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payloadBytes[:1])
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 9999-10000/%d", len(payloadBytes)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payloadBytes[:min(len(payloadBytes), 65536)])
	}))
	defer srvWrongCR.Close()

	if _, err := ExtractRemotePayload(context.Background(), RemoteExtractRequest{
		URL:            srvWrongCR.URL + "/payload.bin",
		OutputDir:      filepath.Join(t.TempDir(), "wrong_cr"),
		HTTPTimeoutSec: 3,
	}, nil); err == nil {
		t.Fatalf("expected mismatched Content-Range to be rejected")
	}

	// Case 3: Slow-drip / stalled body -> must abort via idle timeout and leave no output image.
	srvDrip := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := strings.TrimPrefix(r.Header.Get("Range"), "bytes=")
		parts := strings.Split(rng, "-")
		start, _ := strconv.ParseInt(parts[0], 10, 64)
		end, _ := strconv.ParseInt(parts[1], 10, 64)
		if end >= int64(len(payloadBytes)) {
			end = int64(len(payloadBytes)) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payloadBytes)))
		w.WriteHeader(http.StatusPartialContent)
		if rng == "0-0" {
			_, _ = w.Write(payloadBytes[:1])
			return
		}
		// Write 1 byte and stall until client closes connection.
		_, _ = w.Write(payloadBytes[start : start+1])
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}))
	defer srvDrip.Close()

	ra, err := newHTTPRangeReaderAt(context.Background(), srvDrip.URL+"/payload.bin", 150*time.Millisecond)
	if err != nil {
		t.Fatalf("probe failed unexpectedly: %v", err)
	}
	defer ra.Close()
	t0 := time.Now()
	_, err = ra.fetchRange(0, int64(len(payloadBytes)-1))
	elapsed := time.Since(t0)
	if err == nil {
		t.Fatalf("expected slow-drip range fetch to time out")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("slow-drip timeout took too long: %v", elapsed)
	}
}
