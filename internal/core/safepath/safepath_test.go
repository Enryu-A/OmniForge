package safepath

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func createDirLink(t *testing.T, linkPath, targetPath string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		cmd := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
		}
		return
	}
	if err := os.Symlink(targetPath, linkPath); err != nil {
		t.Fatalf("symlink failed: %v", err)
	}
}

func TestSafePathBlocksParentJunctionEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(sentinel, []byte("KEEP_ME"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pre-plant a junction inside root pointing outside.
	junc := filepath.Join(root, "sub")
	createDirLink(t, junc, outside)

	target := filepath.Join(root, "sub", "victim.txt")
	if err := EnsureSafeTarget(root, target); err == nil {
		t.Fatalf("expected EnsureSafeTarget to reject parent junction")
	}
	if err := MkdirAllInRoot(root, filepath.Join(root, "sub", "nested"), 0o755); err == nil {
		t.Fatalf("expected MkdirAllInRoot to reject parent junction")
	}
	if f, err := OpenWriteFileInRoot(root, target, 0o644); err == nil {
		_ = f.Close()
		t.Fatalf("expected OpenWriteFileInRoot to reject parent junction")
	}
	if err := WriteFileInRoot(root, target, []byte("PWNED"), 0o644); err == nil {
		t.Fatalf("expected WriteFileInRoot to reject parent junction")
	}

	got, err := os.ReadFile(sentinel)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "KEEP_ME" {
		t.Fatalf("outside file was modified through junction: got %q", string(got))
	}

	// Legitimate nested write inside root succeeds.
	okTarget := filepath.Join(root, "safe", "nested", "ok.txt")
	if err := WriteFileInRoot(root, okTarget, []byte("OK"), 0o644); err != nil {
		t.Fatalf("expected normal nested write to succeed, got %v", err)
	}
}
