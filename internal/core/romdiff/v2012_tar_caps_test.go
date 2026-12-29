package romdiff

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func writeTestTarGz(t *testing.T, outPath string, files map[string][]byte) {
	t.Helper()
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for name, data := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestV2012_3_4_ExportDiffModuleEnforcesMemberAndCumulativeTarCaps(t *testing.T) {
	origMember := maxDiffPatchMemberBytes
	origTotal := maxDiffPatchTotalBytes
	maxDiffPatchMemberBytes = 16 * 1024
	maxDiffPatchTotalBytes = 24 * 1024
	t.Cleanup(func() {
		maxDiffPatchMemberBytes = origMember
		maxDiffPatchTotalBytes = origTotal
	})

	tmp := t.TempDir()
	leftTar := filepath.Join(tmp, "left.tgz")
	writeTestTarGz(t, leftTar, map[string][]byte{
		"system/etc/base.conf": []byte("base"),
	})

	// Case 1: Single tar member exceeds per-member cap (32 KiB > 16 KiB).
	rightMemberTar := filepath.Join(tmp, "right_big_member.tgz")
	writeTestTarGz(t, rightMemberTar, map[string][]byte{
		"system/etc/huge.bin": bytes.Repeat([]byte("X"), 32*1024),
	})
	outMemberDir := filepath.Join(tmp, "out_member")
	_, err := ExportDiffToModuleZIP(
		context.Background(),
		"archive",
		leftTar,
		rightMemberTar,
		[]string{"system/etc/huge.bin"},
		outMemberDir,
		"test-member-cap",
	)
	if err == nil {
		t.Fatalf("expected single tar member > cap to fail")
	}
	if apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected CodeCorruptedInput, got %v", err)
	}
	if entries, _ := os.ReadDir(outMemberDir); len(entries) != 0 {
		t.Fatalf("expected partial output ZIP to be cleaned up on member cap abort, found %d files", len(entries))
	}

	// Case 2: Two members each within per-member cap (14 KiB <= 16 KiB), cumulative 28 KiB > 24 KiB total cap.
	rightCumTar := filepath.Join(tmp, "right_cum.tgz")
	writeTestTarGz(t, rightCumTar, map[string][]byte{
		"system/etc/a.bin": bytes.Repeat([]byte("A"), 14*1024),
		"system/etc/b.bin": bytes.Repeat([]byte("B"), 14*1024),
	})
	outCumDir := filepath.Join(tmp, "out_cum")
	_, err = ExportDiffToModuleZIP(
		context.Background(),
		"archive",
		leftTar,
		rightCumTar,
		[]string{"system/etc/a.bin", "system/etc/b.bin"},
		outCumDir,
		"test-cum-cap",
	)
	if err == nil {
		t.Fatalf("expected cumulative tar size > cap to fail")
	}
	if apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected CodeCorruptedInput on cumulative cap, got %v", err)
	}
	if entries, _ := os.ReadDir(outCumDir); len(entries) != 0 {
		t.Fatalf("expected partial output ZIP to be cleaned up on cumulative cap abort, found %d files", len(entries))
	}
}
