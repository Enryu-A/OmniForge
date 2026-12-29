package app

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"omniforge/internal/core/updater"
)

func TestBatch5_5_12_UpdateApplyingResetsIfQuitFailsAllowingRetry(t *testing.T) {
	origDelay := updatePostQuitResetDelay
	updatePostQuitResetDelay = 30 * time.Millisecond
	defer func() { updatePostQuitResetDelay = origDelay }()

	dataRoot := t.TempDir()
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())

	stageDir := filepath.Join(dataRoot, "updates", "stage")
	extractDir := filepath.Join(stageDir, "extracted")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stagedExe := filepath.Join(extractDir, "OmniForge.exe")
	if err := os.WriteFile(stagedExe, []byte("MZ_FAKE"), 0o755); err != nil {
		t.Fatal(err)
	}

	var launchCalls atomic.Int32
	var quitCalls atomic.Int32
	svc.updateMu.Lock()
	svc.stagedUpdate = &updater.StagedUpdate{
		Tag:        "v9.9.9",
		Version:    "9.9.9",
		StagingDir: stageDir,
		ExtractDir: extractDir,
	}
	svc.updateLauncher = func(_ updater.ApplyPlan) error {
		launchCalls.Add(1)
		return nil
	}
	// Simulate quitFn returning WITHOUT exiting the process (e.g. quit failed).
	svc.appQuitFn = func() {
		quitCalls.Add(1)
	}
	svc.updateMu.Unlock()
	if err := os.MkdirAll(filepath.Join(dataRoot, "install"), 0o755); err != nil {
		t.Fatal(err)
	}

	resp1 := svc.ApplyStagedUpdate()
	if !resp1.OK {
		t.Fatalf("first ApplyStagedUpdate failed: %+v", resp1.Error)
	}

	// Wait for post-quit reset window (250ms + 30ms + margin).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !svc.updateApplying.Load() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if svc.updateApplying.Load() {
		t.Fatalf("expected updateApplying to reset to false after process survived quit attempt")
	}

	// Retry MUST succeed instead of being permanently locked out!
	resp2 := svc.ApplyStagedUpdate()
	if !resp2.OK {
		t.Fatalf("retry ApplyStagedUpdate failed after reset: %+v", resp2.Error)
	}
	if launchCalls.Load() < 2 {
		t.Fatalf("expected launcher to be called twice on retry, got %d", launchCalls.Load())
	}
	// Wait briefly for second goroutine before Shutdown.
	time.Sleep(350 * time.Millisecond)
}
