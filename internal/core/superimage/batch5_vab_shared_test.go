package superimage

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
)

func buildOverlapSuperFixture(secondAttrs uint32) []byte {
	image := make([]byte, 48<<10)
	for _, offset := range []int{4096, 8192} {
		geo := image[offset : offset+52]
		le.PutUint32(geo[0:], geometryMagic)
		le.PutUint32(geo[4:], 52)
		le.PutUint32(geo[40:], 4096)
		le.PutUint32(geo[44:], 1)
		le.PutUint32(geo[48:], 4096)
		checksum := sha256.Sum256(geo)
		copy(geo[8:40], checksum[:])
	}

	writeMeta := func(dst int) {
		const headerSize = 256
		// 2 partitions (52B each = 104), 2 extents (24B each = 48), 1 group (48B), 1 device (64B)
		const tablesSize = 2*52 + 2*24 + 48 + 64
		header := image[dst : dst+headerSize]
		tables := image[dst+headerSize : dst+headerSize+tablesSize]
		le.PutUint32(header[0:], metadataMagic)
		le.PutUint16(header[4:], 10)
		le.PutUint16(header[6:], 2)
		le.PutUint32(header[8:], headerSize)
		le.PutUint32(header[44:], tablesSize)
		for n, d := range [][3]uint32{
			{0, 2, 52},
			{104, 2, 24},
			{152, 1, 48},
			{200, 1, 64},
		} {
			for j, v := range d {
				le.PutUint32(header[80+n*12+j*4:], v)
			}
		}

		// Partition 0: active system_a using extent 0 (sectors 64..72).
		copy(tables[0:36], "system_a")
		le.PutUint32(tables[36:40], 1) // LP_PARTITION_ATTR_READONLY
		le.PutUint32(tables[40:44], 0) // first_extent_index = 0
		le.PutUint32(tables[44:48], 1) // num_extents = 1
		le.PutUint32(tables[48:52], 0) // group_index = 0

		// Partition 1: system_b_snapshot using extent 1 (same sectors 64..72!), with caller-specified attributes.
		copy(tables[52:88], "system_b_snapshot")
		le.PutUint32(tables[52+36:52+40], secondAttrs)
		le.PutUint32(tables[52+40:52+44], 1) // first_extent_index = 1
		le.PutUint32(tables[52+44:52+48], 1) // num_extents = 1
		le.PutUint32(tables[52+48:52+52], 0) // group_index = 0

		// Extent 0: linear, 8 sectors at offset 64, device 0.
		le.PutUint64(tables[104:112], 8)
		le.PutUint32(tables[104+8:104+12], 0)
		le.PutUint64(tables[104+12:104+20], 64)
		le.PutUint32(tables[104+20:104+24], 0)

		// Extent 1: linear, 8 sectors at offset 64, device 0 (overlapping physical sectors!).
		le.PutUint64(tables[128:136], 8)
		le.PutUint32(tables[128+8:128+12], 0)
		le.PutUint64(tables[128+12:128+20], 64)
		le.PutUint32(tables[128+20:128+24], 0)

		// Group 0
		copy(tables[152:188], "default")
		le.PutUint64(tables[152+40:152+48], 64<<10)

		// Device 0
		le.PutUint64(tables[200:208], 64)
		le.PutUint32(tables[200+8:200+12], 4096)
		le.PutUint64(tables[200+16:200+24], uint64(len(image)))
		copy(tables[200+24:200+60], "super")

		tableHash := sha256.Sum256(tables)
		copy(header[48:80], tableHash[:])
		headerHash := sha256.Sum256(header)
		copy(header[12:44], headerHash[:])
	}
	writeMeta(12288)
	writeMeta(16384)
	return image
}

func TestBatch5_5_40_SuperDisabledSnapshotOverlapAllowedActiveOverlapRejected(t *testing.T) {
	// 1. Disabled VAB snapshot partition sharing physical extents with active system_a MUST NOT be falsely rejected.
	disabledImg := filepath.Join(t.TempDir(), "vab_disabled.img")
	if err := os.WriteFile(disabledImg, buildOverlapSuperFixture(partDisabled), 0o644); err != nil {
		t.Fatal(err)
	}
	img, err := Open(context.Background(), disabledImg, 0)
	if err != nil {
		t.Fatalf("expected disabled snapshot partition overlap to be allowed, got %v", err)
	}
	defer img.Close()
	if _, err := img.Partition("system_a"); err != nil {
		t.Fatalf("expected active system_a to remain extractable, got %v", err)
	}
	if _, err := img.Partition("system_b_snapshot"); err == nil {
		t.Fatalf("expected disabled snapshot partition to remain marked unavailable")
	}

	// 2. Two ACTIVE (non-disabled) partitions overlapping physical extents MUST STILL be rejected.
	activeOverlapImg := filepath.Join(t.TempDir(), "active_overlap.img")
	if err := os.WriteFile(activeOverlapImg, buildOverlapSuperFixture(1), 0o644); err != nil {
		t.Fatal(err)
	}
	if bad, err := Open(context.Background(), activeOverlapImg, 0); err == nil {
		_ = bad.Close()
		t.Fatalf("expected illegal overlap between two active partitions to be rejected")
	}
}
