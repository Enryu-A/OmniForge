package fsctx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatch5_2_ScannerErrAndBoundedContextRead(t *testing.T) {
	// 1. Line exceeding 2 MiB scanner buffer MUST return error instead of silently dropping trailing lines.
	hugeLine := "/" + strings.Repeat("a", 2*1024*1024+1024) + " 0 0 0644\n/bin/ok 0 0 0755\n"
	if _, err := ParseFsConfigStrict(hugeLine, ""); err == nil {
		t.Fatalf("expected ParseFsConfigStrict to return error on >2 MiB line")
	}

	hugeCtxLine := "/" + strings.Repeat("b", 2*1024*1024+1024) + " u:object_r:system_file:s0\n/bin/ok u:object_r:system_file:s0\n"
	if _, _, err := ParseFileContextsStrict(hugeCtxLine, ""); err == nil {
		t.Fatalf("expected ParseFileContextsStrict to return error on >2 MiB line")
	}

	// 2. Load() rejects oversized context file exceeding maxContextFileBytes.
	ctxDir := t.TempDir()
	b := &ContextBundle{
		Meta:         Metadata{PartitionName: "system", FilesystemType: "erofs", BlockSize: 4096},
		FsConfig:     map[string]FsConfigEntry{"": {UID: 0, GID: 0, Mode: 0o755}},
		FileContexts: map[string]string{"": "u:object_r:system_file:s0"},
	}
	if err := b.Save(ctxDir); err != nil {
		t.Fatal(err)
	}
	// Write a >4 KiB fs_config and temporarily set maxContextFileBytes = 4096.
	if err := os.WriteFile(filepath.Join(ctxDir, "fs_config"), []byte(strings.Repeat("/a 0 0 0644\n", 500)), 0o644); err != nil {
		t.Fatal(err)
	}
	origCap := maxContextFileBytes
	maxContextFileBytes = 4096
	defer func() { maxContextFileBytes = origCap }()

	if _, err := Load(ctxDir); err == nil {
		t.Fatalf("expected Load to reject context file exceeding maxContextFileBytes")
	}
}
