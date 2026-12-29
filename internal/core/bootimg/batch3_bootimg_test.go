package bootimg

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func buildTestBootImg(t *testing.T, entries []CPIOEntry) string {
	t.Helper()
	ramdisk, err := EncodeRamdiskEntries(entries, "gzip")
	if err != nil {
		t.Fatalf("EncodeRamdiskEntries failed: %v", err)
	}
	pb := &ParsedBoot{
		Info: BootInfo{
			HeaderVersion: 3,
			PageSize:      4096,
			Cmdline:       "androidboot.test=1",
		},
		Kernel:  []byte("FAKE_KERNEL_BYTES"),
		Ramdisk: ramdisk,
	}
	raw, err := pb.Build(0)
	if err != nil {
		t.Fatalf("pb.Build failed: %v", err)
	}
	p := filepath.Join(t.TempDir(), "boot.img")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func makeDirJunction(t *testing.T, linkPath, targetPath string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", linkPath, targetPath).CombinedOutput(); err != nil {
			t.Fatalf("mklink /J failed: %v (%s)", err, string(out))
		}
		return
	}
	if err := os.Symlink(targetPath, linkPath); err != nil {
		t.Fatal(err)
	}
}

func TestBatch3_4_BootImgRejectsParentJunctionAndDuplicateEntries(t *testing.T) {
	// 1. Pre-planted junction inside ramdisk/ parent directory must be rejected.
	bootPath := buildTestBootImg(t, []CPIOEntry{
		{Name: "sub", Mode: cpioModeDir | 0o755, Ino: 1, Nlink: 2},
		{Name: "sub/init.rc", Mode: cpioModeReg | 0o644, Ino: 2, Nlink: 1, Data: []byte("EVIL_INIT")},
	})
	base := t.TempDir()
	outDir := filepath.Join(base, "unpacked")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(filepath.Join(outDir, RamdiskExtractedDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(outside, "init.rc")
	if err := os.WriteFile(sentinel, []byte("SAFE_OUTSIDE"), 0o644); err != nil {
		t.Fatal(err)
	}
	makeDirJunction(t, filepath.Join(outDir, RamdiskExtractedDir, "sub"), outside)

	if _, err := UnpackToDir(bootPath, outDir); err == nil {
		t.Fatalf("expected UnpackToDir to reject pre-existing parent junction in ramdisk/")
	}
	got, _ := os.ReadFile(sentinel)
	if string(got) != "SAFE_OUTSIDE" {
		t.Fatalf("outside file overwritten through ramdisk junction: %q", string(got))
	}

	// 2. Duplicate case-insensitive ramdisk entries must be rejected rather than silently overwriting.
	dupBoot := buildTestBootImg(t, []CPIOEntry{
		{Name: "Init.rc", Mode: cpioModeReg | 0o644, Ino: 10, Nlink: 1, Data: []byte("FIRST")},
		{Name: "init.rc", Mode: cpioModeReg | 0o644, Ino: 11, Nlink: 1, Data: []byte("SECOND")},
	})
	if _, err := UnpackToDir(dupBoot, filepath.Join(base, "dup_out")); err == nil {
		t.Fatalf("expected UnpackToDir to reject duplicate case-insensitive ramdisk entries")
	}
}

func TestBatch3_6_CPIOHardlinksDeduplicatedOnDisk(t *testing.T) {
	// 200 hardlink siblings sharing Ino=42 with a 32 KiB payload (~6.4 MiB logical, ~32 KiB on disk via os.Link).
	payload := bytes.Repeat([]byte("H"), 32*1024)
	const linkCount = 200
	entries := make([]CPIOEntry, 0, linkCount+1)
	entries = append(entries, CPIOEntry{Name: "bin", Mode: cpioModeDir | 0o755, Ino: 1, Nlink: 2})
	for i := 0; i < linkCount; i++ {
		e := CPIOEntry{
			Name:  fmt.Sprintf("bin/tool_%03d", i),
			Mode:  cpioModeReg | 0o755,
			Ino:   42,
			Nlink: linkCount,
		}
		// SVR4 newc: only last entry carries payload bytes.
		if i == linkCount-1 {
			e.Data = payload
		}
		entries = append(entries, e)
	}
	bootPath := buildTestBootImg(t, entries)
	outDir := filepath.Join(t.TempDir(), "hl_out")

	// Set disk cap to 128 KiB (well below 200 * 32 KiB = 6.4 MiB) so test fails if os.Link wasn't used!
	origCap := maxRamdiskDiskExtractBytes
	maxRamdiskDiskExtractBytes = 128 * 1024
	defer func() { maxRamdiskDiskExtractBytes = origCap }()

	res, err := UnpackToDir(bootPath, outDir)
	if err != nil {
		t.Fatalf("UnpackToDir with 200 hardlinks failed: %v", err)
	}
	firstPath := filepath.Join(res.RamdiskDir, "bin", "tool_000")
	lastPath := filepath.Join(res.RamdiskDir, "bin", fmt.Sprintf("tool_%03d", linkCount-1))
	fi1, err := os.Stat(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	fi2, err := os.Stat(lastPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(fi1, fi2) {
		t.Fatalf("expected hardlinked CPIO entries to share the same underlying OS file (os.SameFile == true)")
	}
	gotData, err := os.ReadFile(lastPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotData, payload) {
		t.Fatalf("hardlink content mismatch: got %d bytes", len(gotData))
	}
}
