package forceadb

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanAndCleanDebugFlags(t *testing.T) {
	wt := t.TempDir()
	propPath := filepath.Join(wt, "build.prop")
	orig := "ro.adb.secure=0\nro.debuggable=1\nro.build.type=eng\npersist.service.adb.enable=1\nro.keep=ok\n"
	if err := os.WriteFile(propPath, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	permDir := filepath.Join(wt, "etc", "selinux")
	_ = os.MkdirAll(permDir, 0o755)
	permFile := filepath.Join(permDir, "omniforge_selinux_mode.conf")
	_ = os.WriteFile(permFile, []byte("SELINUX=permissive\n"), 0o644)

	scan, err := ScanOrCleanDebugFlags(wt, false)
	if err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if len(scan.Findings) != 5 {
		t.Fatalf("expected 5 findings, got %d (%+v)", len(scan.Findings), scan.Findings)
	}

	clean, err := ScanOrCleanDebugFlags(wt, true)
	if err != nil {
		t.Fatalf("clean failed: %v", err)
	}
	if !clean.Applied || len(clean.ModifiedFiles) < 2 {
		t.Fatalf("expected modified files on apply, got %+v", clean)
	}
	afterRaw, _ := os.ReadFile(propPath)
	after := string(afterRaw)
	if !strings.Contains(after, "ro.adb.secure=1") || !strings.Contains(after, "ro.debuggable=0") || !strings.Contains(after, "ro.build.type=user") || strings.Contains(after, "persist.service.adb.enable=1") {
		t.Fatalf("unexpected cleaned prop content:\n%s", after)
	}
	if _, err := os.Stat(permFile); !os.IsNotExist(err) {
		t.Fatalf("expected permissive marker file to be removed")
	}
}
