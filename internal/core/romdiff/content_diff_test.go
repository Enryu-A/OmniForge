package romdiff

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareAndInspectFileDiffDirectory(t *testing.T) {
	left := t.TempDir()
	right := t.TempDir()

	// .prop file with added, removed, and modified keys
	mustWriteDiffFile(t, filepath.Join(left, "system", "build.prop"),
		"ro.build.type=user\nro.secureboot.lockstate=locked\nro.product.device=old\n")
	mustWriteDiffFile(t, filepath.Join(right, "system", "build.prop"),
		"ro.build.type=eng\nro.product.device=new\nro.debuggable=1\n")

	// XML / fstab script change
	mustWriteDiffFile(t, filepath.Join(left, "vendor", "etc", "fstab.qcom"),
		"/dev/block/bootdevice/by-name/system / erofs ro avb=vbmeta\n")
	mustWriteDiffFile(t, filepath.Join(right, "vendor", "etc", "fstab.qcom"),
		"/dev/block/bootdevice/by-name/system / ext4 ro wait\n")

	rep, err := Compare(context.Background(), "directory", left, right, "", nil)
	if err != nil {
		t.Fatalf("Compare directory failed: %v", err)
	}
	if rep.Summary.Modified != 2 {
		t.Fatalf("expected 2 modified entries, got %+v", rep.Summary)
	}
	if rep.CategoryCounts["prop"] != 1 || rep.CategoryCounts["script_fstab"] != 1 {
		t.Fatalf("unexpected category counts: %+v", rep.CategoryCounts)
	}
	if len(rep.PropSummaries) != 1 || len(rep.PropSummaries[0].Changes) != 4 {
		t.Fatalf("expected 1 prop summary with 4 key changes, got %+v", rep.PropSummaries)
	}

	// Inspect .prop diff on demand
	propDiff, err := InspectFileDiff(context.Background(), "directory", left, right, "system/build.prop")
	if err != nil {
		t.Fatalf("InspectFileDiff prop failed: %v", err)
	}
	if propDiff.Kind != "prop" || len(propDiff.PropChanges) != 4 {
		t.Fatalf("unexpected prop diff: %+v", propDiff)
	}

	// Inspect fstab unified line diff on demand
	txtDiff, err := InspectFileDiff(context.Background(), "directory", left, right, "vendor/etc/fstab.qcom")
	if err != nil {
		t.Fatalf("InspectFileDiff fstab failed: %v", err)
	}
	if txtDiff.Kind != "text" || txtDiff.AddedLines != 1 || txtDiff.RemovedLines != 1 {
		t.Fatalf("unexpected text diff: %+v", txtDiff)
	}

	// Markdown report should include Prop section
	var jBuf, mBuf bytes.Buffer
	if err := rep.WriteReports(context.Background(), &jBuf, &mBuf); err != nil {
		t.Fatalf("WriteReports failed: %v", err)
	}
	md := mBuf.String()
	if !strings.Contains(md, "Prop 属性变更明细") || !strings.Contains(md, "ro.build.type") {
		t.Fatalf("expected markdown report to include prop diff details, got:\n%s", md)
	}
}

func TestInspectFileDiffArchiveZip(t *testing.T) {
	dir := t.TempDir()
	leftZip := filepath.Join(dir, "left.zip")
	rightZip := filepath.Join(dir, "right.zip")
	writeMiniZip(t, leftZip, map[string]string{
		"flash_all.bat": "fastboot flash boot boot.img\nfastboot reboot\n",
	})
	writeMiniZip(t, rightZip, map[string]string{
		"flash_all.bat": "fastboot flash boot_a boot.img\nfastboot flash vbmeta vbmeta.img\nfastboot reboot\n",
	})

	diff, err := InspectFileDiff(context.Background(), "archive", leftZip, rightZip, "flash_all.bat")
	if err != nil {
		t.Fatalf("InspectFileDiff zip failed: %v", err)
	}
	if diff.Kind != "text" || diff.AddedLines != 2 || diff.RemovedLines != 1 {
		t.Fatalf("unexpected zip diff: %+v", diff)
	}
}

func mustWriteDiffFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func writeMiniZip(t *testing.T, dst string, files map[string]string) {
	t.Helper()
	f, err := os.Create(dst)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create entry: %v", err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write entry: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("file close: %v", err)
	}
}
