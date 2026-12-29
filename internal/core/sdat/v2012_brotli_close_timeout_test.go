package sdat

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Helper subprocess invoked by TestV2012_3_6_* via re-executing the test binary.
func TestV2012_3_6_HelperProcess(t *testing.T) {
	mode := os.Getenv("OMNIFORGE_SDAT_BROTLI_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "stall":
		// Write a tiny prefix to stdout, then stall without closing stdout or exiting.
		_, _ = os.Stdout.Write([]byte("OK"))
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "fast":
		_, _ = os.Stdout.Write([]byte("FAST"))
		os.Exit(0)
	default:
		os.Exit(2)
	}
}

func startFakeBrotliStream(t *testing.T, mode string) *brotliStreamReader {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestV2012_3_6_HelperProcess$")
	cmd.Env = append(os.Environ(), "OMNIFORGE_SDAT_BROTLI_HELPER="+mode)
	configureHiddenCmd(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	bsr := &brotliStreamReader{
		cmd:    cmd,
		stdout: stdout,
		stderr: sdatCappedBuffer{max: 4096},
	}
	cmd.Stderr = &bsr.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return bsr
}

func TestV2012_3_6_BrotliCloseTimesOutStalledProcessAndPreservesFastExit(t *testing.T) {
	origTimeout := brotliCloseTimeout
	brotliCloseTimeout = 200 * time.Millisecond
	t.Cleanup(func() { brotliCloseTimeout = origTimeout })

	// 1. Stalled subprocess: Close() must return timeout error promptly instead of hanging forever.
	stalled := startFakeBrotliStream(t, "stall")
	prefix := make([]byte, 2)
	if _, err := io.ReadFull(stalled, prefix); err != nil {
		t.Fatalf("read prefix from stalled helper failed: %v", err)
	}
	start := time.Now()
	err := stalled.Close()
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected timeout error when closing stalled brotli subprocess")
	}
	if !strings.Contains(err.Error(), "超时") {
		t.Fatalf("expected timeout message, got: %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("Close() took too long (%v) on stalled subprocess", elapsed)
	}

	// 2. Normal fast-exiting subprocess: Close() must succeed cleanly without killing it.
	fast := startFakeBrotliStream(t, "fast")
	got, err := io.ReadAll(fast)
	if err != nil {
		t.Fatalf("ReadAll fast helper failed: %v", err)
	}
	if string(got) != "FAST" {
		t.Fatalf("unexpected fast helper output: %q", string(got))
	}
	if err := fast.Close(); err != nil {
		t.Fatalf("expected clean Close() on fast helper, got: %v", fmt.Sprint(err))
	}
}
