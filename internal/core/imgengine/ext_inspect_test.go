package imgengine

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/fsctx"
)

func TestDiffWorkTreeExternalAndDTBOAndBootModules(t *testing.T) {
	// 1. Test DiffWorkTreeExternal (B3)
	workTree := t.TempDir()
	ctxDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(workTree, "etc"), 0o755)
	_ = os.WriteFile(filepath.Join(workTree, "etc", "keep.conf"), []byte("ok"), 0o644)
	_ = os.WriteFile(filepath.Join(workTree, "etc", "manual_add.conf"), []byte("new"), 0o644)

	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			SchemaVersion: fsctx.CurrentSchemaVersion,
			PartitionName: "system",
			BaselineNodes: []string{"etc", "etc/keep.conf", "etc/deleted.conf"},
		},
		FsConfig: map[string]fsctx.FsConfigEntry{
			"etc/keep.conf": {RelPath: "etc/keep.conf", UID: 0, GID: 0, Mode: 0o644},
		},
		FileContexts: map[string]string{
			"etc/keep.conf": "u:object_r:system_file:s0",
		},
	}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatalf("save ctx bundle: %v", err)
	}

	diffRep, err := DiffWorkTreeExternal(workTree, ctxDir)
	if err != nil {
		t.Fatalf("DiffWorkTreeExternal failed: %v", err)
	}
	if diffRep.AddedCount != 1 || diffRep.RemovedCount != 1 || diffRep.UnlabeledCount < 1 {
		t.Fatalf("unexpected external diff report: %+v", diffRep)
	}

	// 2. Test InspectDTBO (B5) with synthetic valid DTBO header + 2 entries
	dtboPath := filepath.Join(t.TempDir(), "dtbo.img")
	buf := make([]byte, 32+2*32+64)
	binary.BigEndian.PutUint32(buf[0:4], 0xd7b7ab1e) // magic
	binary.BigEndian.PutUint32(buf[4:8], uint32(len(buf)))
	binary.BigEndian.PutUint32(buf[8:12], 32)  // header_size
	binary.BigEndian.PutUint32(buf[12:16], 32) // dt_entry_size
	binary.BigEndian.PutUint32(buf[16:20], 2)  // dt_entry_count
	binary.BigEndian.PutUint32(buf[20:24], 32) // dt_entries_offset
	binary.BigEndian.PutUint32(buf[24:28], 4096)
	binary.BigEndian.PutUint32(buf[28:32], 0)
	// Entry 0
	binary.BigEndian.PutUint32(buf[32:36], 32)
	binary.BigEndian.PutUint32(buf[36:40], 96)
	binary.BigEndian.PutUint32(buf[40:44], 0x101) // id
	binary.BigEndian.PutUint32(buf[44:48], 0x2)   // rev
	// Entry 1
	binary.BigEndian.PutUint32(buf[64:68], 32)
	binary.BigEndian.PutUint32(buf[68:72], 128)
	binary.BigEndian.PutUint32(buf[72:76], 0x102)
	binary.BigEndian.PutUint32(buf[76:80], 0x3)
	if err := os.WriteFile(dtboPath, buf, 0o644); err != nil {
		t.Fatalf("write synthetic dtbo: %v", err)
	}

	dtboRep, err := InspectDTBO(dtboPath)
	if err != nil {
		t.Fatalf("InspectDTBO failed: %v", err)
	}
	if !dtboRep.MagicValid || dtboRep.EntryCount != 2 || len(dtboRep.Entries) != 2 || dtboRep.Entries[0].ID != 0x101 {
		t.Fatalf("unexpected dtbo inspection: %+v", dtboRep)
	}

	// 3. Test InspectBootKernelModules (B4) on empty dir succeeds cleanly
	modRep, err := InspectBootKernelModules(t.TempDir(), "6.1.75-android14-11-g123456")
	if err != nil {
		t.Fatalf("InspectBootKernelModules failed: %v", err)
	}
	if modRep.ModuleCount != 0 {
		t.Fatalf("expected 0 modules, got %d", modRep.ModuleCount)
	}
}
