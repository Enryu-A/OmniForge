package sdat

import (
	"bytes"
	"io"
	"os/exec"
	"runtime"
	"testing"
	"time"
)

func TestBatch3_11_BrotliStderrCapAndBoundedCloseDrain(t *testing.T) {
	// 1. sdatCappedBuffer caps unbounded stderr spam at 16 KiB without returning write errors.
	const capBytes = 16 * 1024
	buf := &sdatCappedBuffer{max: capBytes}
	spam := bytes.Repeat([]byte("E"), 64*1024)
	for i := 0; i < 32; i++ {
		n, err := buf.Write(spam)
		if err != nil || n != len(spam) {
			t.Fatalf("sdatCappedBuffer.Write failed: n=%d err=%v", n, err)
		}
	}
	if buf.buf.Len() != capBytes {
		t.Fatalf("expected capped stderr length %d, got %d", capBytes, buf.buf.Len())
	}

	// 2. brotliStreamReader.Close kills child process if trailing stdout exceeds 64 KiB drain cap.
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		// Emit ~200 KiB to stdout continuously unless killed.
		cmd = exec.Command("powershell", "-NoProfile", "-Command", "$s='X'*4096; for($i=0;$i -lt 500;$i++){ Write-Output $s }")
	} else {
		cmd = exec.Command("sh", "-c", "yes XXXXXXXXXXXXXXXX | head -n 50000")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	r := &brotliStreamReader{
		cmd:    cmd,
		stdout: stdout,
		stderr: sdatCappedBuffer{max: capBytes},
	}
	cmd.Stderr = &r.stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Read just 16 bytes, then Close() while huge trailing data remains.
	head := make([]byte, 16)
	_, _ = io.ReadFull(stdout, head)
	t0 := time.Now()
	_ = r.Close()
	if time.Since(t0) > 5*time.Second {
		t.Fatalf("brotliStreamReader.Close hung instead of bounding drain and terminating process: %v", time.Since(t0))
	}
}
