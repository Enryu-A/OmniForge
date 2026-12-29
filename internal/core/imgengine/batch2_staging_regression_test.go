package imgengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 2.11: EROFS staging must never use fixed hijackable "of-etmp", must survive cross-volume Rename failure,
// and must restore original workDir if copy fallback also fails.
func TestBatch2_11_ErofsStagingCrossVolumeAndBackupRestore(t *testing.T) {
	// (a) createSafeErofsStagingDir must allocate a randomized dir (never fixed "of-etmp").
	longParent := filepath.Join(t.TempDir(), strings.Repeat("deep_dir_", 12))
	_ = os.MkdirAll(longParent, 0o755)
	stDir, err := createSafeErofsStagingDir(longParent)
	if err != nil {
		t.Fatalf("createSafeErofsStagingDir: %v", err)
	}
	defer os.RemoveAll(stDir)
	if strings.Contains(strings.ToLower(stDir), "of-etmp") {
		t.Fatalf("staging dir must not use fixed hijackable of-etmp path: %s", stDir)
	}

	// (b) Cross-volume Rename failure fallback must copy extracted tree completely into workDir.
	srcTree := filepath.Join(t.TempDir(), "extracted")
	_ = os.MkdirAll(filepath.Join(srcTree, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(srcTree, "sub", "hello.txt"), []byte("unpacked-ok"), 0o644)

	workDir := filepath.Join(t.TempDir(), "work")
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.WriteFile(filepath.Join(workDir, "stale.txt"), []byte("old"), 0o644)

	origRename := erofsRenameDirFn
	t.Cleanup(func() { erofsRenameDirFn = origRename })
	erofsRenameDirFn = func(oldpath, newpath string) error {
		return errors.New("simulated EXDEV cross-volume rename error")
	}

	if err := publishExtractedTreeSafely(context.Background(), srcTree, workDir); err != nil {
		t.Fatalf("publishExtractedTreeSafely cross-volume fallback failed: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(workDir, "sub", "hello.txt")); err != nil || string(got) != "unpacked-ok" {
		t.Fatalf("cross-volume fallback lost extracted file: err=%v got=%q", err, string(got))
	}

	// (c) If cross-volume copy ALSO fails (cancelled ctx), original workDir must be restored intact!
	workDir2 := filepath.Join(t.TempDir(), "work2")
	_ = os.MkdirAll(workDir2, 0o755)
	_ = os.WriteFile(filepath.Join(workDir2, "keep.txt"), []byte("original-work"), 0o644)

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := publishExtractedTreeSafely(cancelledCtx, srcTree, workDir2); err == nil {
		t.Fatal("expected publishExtractedTreeSafely to fail with cancelled ctx")
	}
	if got, err := os.ReadFile(filepath.Join(workDir2, "keep.txt")); err != nil || string(got) != "original-work" {
		t.Fatalf("original workDir was lost after failed publish: err=%v got=%q", err, string(got))
	}

	// (d) Symlink workDir must be rejected without following.
	realOut := filepath.Join(t.TempDir(), "outside")
	_ = os.MkdirAll(realOut, 0o755)
	symWork := filepath.Join(t.TempDir(), "sym-work")
	if sErr := os.Symlink(realOut, symWork); sErr == nil {
		if err := publishExtractedTreeSafely(context.Background(), srcTree, symWork); err == nil {
			t.Fatal("expected symlink workDir to be rejected")
		}
		if entries, _ := os.ReadDir(realOut); len(entries) != 0 {
			t.Fatalf("symlink target directory was modified: %v", entries)
		}
	}
}
