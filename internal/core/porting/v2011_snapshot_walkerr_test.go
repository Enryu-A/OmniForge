package porting

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestV2011_2_1_RecordBeforeWriteFailsOnUnreadableSubdir(t *testing.T) {
	tmp := t.TempDir()
	snapStore, err := NewSnapshotStore(filepath.Join(tmp, "snaps"))
	if err != nil {
		t.Fatal(err)
	}

	targetDir := filepath.Join(tmp, "work", "app")
	subDir := filepath.Join(targetDir, "locked_sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "ok.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "secret.apk"), []byte("apk"), 0o644); err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS == "windows" {
		// On Windows NTFS, os.Chmod does not deny owner read; use icacls to deny read/list on locked_sub.
		user := os.Getenv("USERNAME")
		if user == "" {
			t.Skip("USERNAME not set")
		}
		denyCmd := exec.Command("icacls", subDir, "/deny", user+":(OI)(CI)(RX)")
		if out, err := denyCmd.CombinedOutput(); err != nil {
			t.Skipf("icacls deny failed (%v): %s", err, string(out))
		}
		t.Cleanup(func() {
			_ = exec.Command("icacls", subDir, "/remove:d", user).Run()
		})
	} else {
		if err := os.Chmod(subDir, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = os.Chmod(subDir, 0o755)
		})
		// Verify we actually cannot read it (skip if running as root).
		if _, err := os.ReadDir(subDir); err == nil {
			t.Skip("current user bypasses chmod 000")
		}
	}

	m := snapStore.Begin("board-1", "card-1", "debloat")
	err = snapStore.RecordBeforeWrite(m, targetDir)
	if err == nil {
		t.Fatalf("expected RecordBeforeWrite to fail when a subdirectory is unreadable, but it silently succeeded (entries=%d)", len(m.Entries))
	}
	pe := apperr.ToPublic(err)
	if pe.Code != apperr.CodeStateSaveFailed {
		t.Fatalf("expected error code %s, got %s (%v)", apperr.CodeStateSaveFailed, pe.Code, err)
	}
	if !strings.Contains(err.Error(), "locked_sub") {
		t.Fatalf("expected error to name unreadable path locked_sub, got: %v", err)
	}
}
