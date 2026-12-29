package imgengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestV2011_2_2_PublishExtractedTreeReportsRollbackFailureHonestly(t *testing.T) {
	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "work")
	extracted := filepath.Join(tmp, "staging")

	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "orig.txt"), []byte("original-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(extracted, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extracted, "new.txt"), []byte("new-data"), 0o644); err != nil {
		t.Fatal(err)
	}

	origRename := erofsRenameDirFn
	origRestore := erofsRestoreRenameFn
	t.Cleanup(func() {
		erofsRenameDirFn = origRename
		erofsRestoreRenameFn = origRestore
	})

	// Force cross-volume fallback, fail copyTreeNoFollow via cancelled ctx, and fail rollback rename.
	erofsRenameDirFn = func(oldpath, newpath string) error {
		return errors.New("simulated cross-volume EXDEV")
	}
	erofsRestoreRenameFn = func(oldpath, newpath string) error {
		return errors.New("simulated rollback rename EACCES")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := publishExtractedTreeSafely(ctx, extracted, workDir)
	if err == nil {
		t.Fatalf("expected error when both cross-volume copy and rollback rename fail")
	}
	msg := err.Error()
	if strings.Contains(strings.ToLower(msg), "restored") {
		t.Fatalf("error must NOT falsely claim original workDir was restored when rollback failed: %s", msg)
	}
	if !strings.Contains(msg, "rollback FAILED") || !strings.Contains(msg, ".of-workbak-") {
		t.Fatalf("expected error to report rollback failure and backup directory path, got: %s", msg)
	}
}
