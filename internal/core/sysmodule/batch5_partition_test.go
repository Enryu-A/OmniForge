package sysmodule

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestBatch5_5_21_InvalidPartitionNameReturnsErrorInsteadOfFallback(t *testing.T) {
	for _, badPart := range []string{"../evil", "foo/bar", "bad:part", "..", "."} {
		if got := MapModuleDestPath(badPart, "etc/test.conf"); got != "" {
			t.Fatalf("MapModuleDestPath(%q, ...) silently fell back to %q instead of returning empty", badPart, got)
		}

		root := t.TempDir()
		workDir := filepath.Join(root, "work")
		if err := os.MkdirAll(filepath.Join(workDir, "etc"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workDir, "etc", "test.conf"), []byte("x=1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := BuildUniversalModuleZIP(context.Background(), UniversalModuleRequest{
			WorkTree:         workDir,
			Partition:        badPart,
			OutputDir:        filepath.Join(root, "out"),
			SelectedRelPaths: []string{"etc/test.conf"},
		})
		if err == nil {
			t.Fatalf("BuildUniversalModuleZIP silently accepted invalid partition %q", badPart)
		}
		if apperr.AsError(err).Code != apperr.CodeInvalidPath {
			t.Fatalf("expected CodeInvalidPath for partition %q, got %v", badPart, err)
		}
	}
}
