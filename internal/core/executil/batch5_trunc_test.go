package executil

import (
	"bytes"
	"context"
	"runtime"
	"strings"
	"testing"
)

func TestBatch5_5_55_OutputTruncationFlagReported(t *testing.T) {
	var buf bytes.Buffer
	capW := &cappedOutput{buffer: &buf, limit: 32}
	_, _ = capW.Write([]byte(strings.Repeat("A", 128)))
	if !capW.truncated {
		t.Fatalf("expected cappedOutput.truncated to be true when limit exceeded")
	}

	runner := NewRunner(nil)
	var req Request
	if runtime.GOOS == "windows" {
		req = Request{
			BinaryPath:  "cmd.exe",
			Args:        []string{"/c", "echo " + strings.Repeat("X", 200)},
			OutputLimit: 32,
		}
	} else {
		req = Request{
			BinaryPath:  "sh",
			Args:        []string{"-c", "printf '%200s' ''"},
			OutputLimit: 32,
		}
	}
	res, err := runner.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Runner.Run failed: %v", err)
	}
	if !res.StdoutTruncated {
		t.Fatalf("expected Result.StdoutTruncated == true when stdout exceeds OutputLimit")
	}
}
