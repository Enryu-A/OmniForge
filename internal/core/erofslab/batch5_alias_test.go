package erofslab

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fsctx"
)

func TestBatch5_4_RepackRejectsJunctionAliasInsideWorkTree(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "worktree")
	ctxDir := filepath.Join(base, "worktree.ctx")
	if err := os.MkdirAll(filepath.Join(workDir, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "etc", "a.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{PartitionName: "system", FilesystemType: "erofs", BlockSize: 4096},
		FsConfig: map[string]fsctx.FsConfigEntry{
			"":          {UID: 0, GID: 0, Mode: 0o755},
			"etc":       {UID: 0, GID: 0, Mode: 0o755},
			"etc/a.txt": {UID: 0, GID: 0, Mode: 0o644},
		},
		FileContexts: map[string]string{"": "u:object_r:system_file:s0"},
	}
	if err := b.Save(ctxDir); err != nil {
		t.Fatal(err)
	}

	// Create a junction/symlink OUTSIDE workDir that points INTO workDir.
	aliasDir := filepath.Join(base, "alias_out")
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", aliasDir, workDir).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
		}
	} else {
		if err := os.Symlink(workDir, aliasDir); err != nil {
			t.Fatal(err)
		}
	}

	lab := New(nil, nil, nil)
	_, err := lab.Repack(context.Background(), RepackRequest{
		WorkTreeDir:     workDir,
		ContextDir:      ctxDir,
		OutputImagePath: filepath.Join(aliasDir, "recursive.img"),
		Route:           RouteGoErofsPlain,
	})
	if err == nil {
		t.Fatalf("expected Repack to reject output path resolving inside workDir via junction alias")
	}
	if apperr.AsError(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath, got %v", err)
	}
}
