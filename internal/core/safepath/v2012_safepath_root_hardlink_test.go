package safepath

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestV2012_3_1_RejectsJunctionOrSymlinkRoot(t *testing.T) {
	tmp := t.TempDir()
	outsideDir := filepath.Join(tmp, "outside_real")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rootLink := filepath.Join(tmp, "root_link")

	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd", "/c", "mklink", "/J", rootLink, outsideDir).CombinedOutput()
		if err != nil {
			t.Fatalf("mklink /J failed (%v): %s", err, string(out))
		}
		t.Cleanup(func() {
			_ = exec.Command("cmd", "/c", "rmdir", rootLink).Run()
		})
	} else {
		if err := os.Symlink(outsideDir, rootLink); err != nil {
			t.Fatal(err)
		}
	}

	target := filepath.Join(rootLink, "escaped.txt")
	if err := EnsureSafeTarget(rootLink, target); err == nil {
		t.Fatalf("EnsureSafeTarget must reject symlink/junction rootDir")
	} else if apperr.ToPublic(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath, got %v", err)
	}

	if err := MkdirAllInRoot(rootLink, filepath.Join(rootLink, "sub"), 0o755); err == nil {
		t.Fatalf("MkdirAllInRoot must reject symlink/junction rootDir")
	}
	if err := MkdirAllInRoot(rootLink, rootLink, 0o755); err == nil {
		t.Fatalf("MkdirAllInRoot(rootLink, rootLink) must reject symlink/junction rootDir")
	}
	if err := WriteFileInRoot(rootLink, target, []byte("PWNED"), 0o644); err == nil {
		t.Fatalf("WriteFileInRoot must reject symlink/junction rootDir")
	}

	if _, err := os.Stat(filepath.Join(outsideDir, "escaped.txt")); !os.IsNotExist(err) {
		t.Fatalf("outsideDir must remain untouched, got stat err=%v", err)
	}
}

func TestV2012_3_1_RejectsPrePlantedHardlinkToOutsideFile(t *testing.T) {
	tmp := t.TempDir()
	outsideFile := filepath.Join(tmp, "outside_secret.txt")
	if err := os.WriteFile(outsideFile, []byte("ORIGINAL_OUTSIDE_CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}

	rootDir := filepath.Join(tmp, "extract_root")
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plantedHardlink := filepath.Join(rootDir, "boot.img")
	if err := os.Link(outsideFile, plantedHardlink); err != nil {
		t.Fatalf("os.Link failed: %v", err)
	}

	if f, err := OpenWriteFileInRoot(rootDir, plantedHardlink, 0o644); err == nil {
		_ = f.Close()
		t.Fatalf("OpenWriteFileInRoot must reject pre-planted hardlink with nlink > 1")
	} else if apperr.ToPublic(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath, got %v", err)
	}

	if err := WriteFileInRoot(rootDir, plantedHardlink, []byte("CORRUPTED"), 0o644); err == nil {
		t.Fatalf("WriteFileInRoot must reject pre-planted hardlink with nlink > 1")
	}

	got, err := os.ReadFile(outsideFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "ORIGINAL_OUTSIDE_CONTENT" {
		t.Fatalf("outside file was modified via pre-planted hardlink! got=%q", string(got))
	}

	// Normal single-link overwrite inside rootDir must continue working cleanly.
	normalFile := filepath.Join(rootDir, "normal.txt")
	if err := WriteFileInRoot(rootDir, normalFile, []byte("v1"), 0o644); err != nil {
		t.Fatalf("initial WriteFileInRoot failed: %v", err)
	}
	if err := WriteFileInRoot(rootDir, normalFile, []byte("v2"), 0o644); err != nil {
		t.Fatalf("overwrite of normal nlink=1 file failed: %v", err)
	}
	gotNormal, err := os.ReadFile(normalFile)
	if err != nil || string(gotNormal) != "v2" {
		t.Fatalf("expected v2, got %q (err=%v)", string(gotNormal), err)
	}
}
