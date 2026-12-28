package imgengine

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectImageDetectsExt4SharedBlocks(t *testing.T) {
	imgPath := filepath.Join(t.TempDir(), "system_shared.img")
	buf := make([]byte, 8192)
	sb := buf[1024 : 1024+1024]
	// ext4 magic 0xEF53 at sb+0x38
	binary.LittleEndian.PutUint16(sb[0x38:0x3A], 0xEF53)
	// s_blocks_count_lo = 2 at sb+0x04
	binary.LittleEndian.PutUint32(sb[0x04:0x08], 2)
	// s_log_block_size = 2 -> 4096 bytes at sb+0x18
	binary.LittleEndian.PutUint32(sb[0x18:0x1C], 2)
	// s_feature_ro_compat |= 0x4000 (EXT4_FEATURE_RO_COMPAT_SHARED_BLOCKS) at sb+0x64
	binary.LittleEndian.PutUint32(sb[0x64:0x68], 0x4000)

	if err := os.WriteFile(imgPath, buf, 0o644); err != nil {
		t.Fatalf("write synthetic ext4 image: %v", err)
	}

	summary, err := InspectImage(imgPath)
	if err != nil {
		t.Fatalf("InspectImage failed: %v", err)
	}
	if summary.Filesystem != "ext4" {
		t.Fatalf("expected ext4, got %s", summary.Filesystem)
	}
	if !summary.HasSharedBlocks {
		t.Fatalf("expected HasSharedBlocks=true")
	}
	if len(summary.Warnings) == 0 || !strings.Contains(summary.Warnings[0], "shared_blocks") {
		t.Fatalf("expected shared_blocks warning, got %+v", summary.Warnings)
	}
}
