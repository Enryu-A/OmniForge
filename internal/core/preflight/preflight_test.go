package preflight

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunAuditTrafficLightScoring(t *testing.T) {
	wt := t.TempDir()
	_ = os.WriteFile(filepath.Join(wt, "build.prop"), []byte("ro.adb.secure=0\n"), 0o644)

	// Overflow super budget + insecure debug flag => overall red
	rep := RunAudit(AuditRequest{
		WorkTreeDir:      wt,
		SuperBudgetBytes: 1000,
		SuperUsedBytes:   1500,
		ErofsCompressor:  "lzma",
	})
	if rep.OverallStatus != "red" || rep.RedCount == 0 || rep.YellowCount == 0 {
		t.Fatalf("expected red overall status with yellow warnings, got %+v", rep)
	}

	// Cross-FS fstab mismatch must trigger RED!
	fstabDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(fstabDir, "fstab.qcom"), []byte("system / erofs ro wait,avb=vbmeta\n"), 0o644)
	fsRep := RunAudit(AuditRequest{
		FstabDir:        fstabDir,
		TargetFS:        "ext4",
		ErofsCompressor: "lzma,6",
	})
	if fsRep.OverallStatus != "red" || fsRep.RedCount == 0 || fsRep.YellowCount == 0 {
		t.Fatalf("expected red for cross-fs fstab mismatch + yellow for lzma,6, got %+v", fsRep)
	}

	// Clean worktree + fitting super budget + lz4hc,4 => overall green
	cleanWT := t.TempDir()
	_ = os.WriteFile(filepath.Join(cleanWT, "build.prop"), []byte("ro.adb.secure=1\n"), 0o644)
	okRep := RunAudit(AuditRequest{
		WorkTreeDir:      cleanWT,
		SuperBudgetBytes: 4 << 30,
		SuperUsedBytes:   2 << 30,
		ErofsCompressor:  "lz4hc,4",
	})
	if okRep.OverallStatus != "green" || okRep.RedCount != 0 {
		t.Fatalf("expected green overall status, got %+v", okRep)
	}
}
