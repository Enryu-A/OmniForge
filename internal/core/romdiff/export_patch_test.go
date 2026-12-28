package romdiff

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportDiffToModuleZIPAndPortingRules(t *testing.T) {
	left := t.TempDir()
	right := t.TempDir()
	outDir := t.TempDir()

	// Create build.prop and an XML file on both sides
	_ = os.MkdirAll(filepath.Join(left, "system", "etc"), 0o755)
	_ = os.MkdirAll(filepath.Join(right, "system", "etc"), 0o755)
	_ = os.WriteFile(filepath.Join(left, "system", "build.prop"), []byte("ro.foo=1\nro.bar=old\n"), 0o644)
	_ = os.WriteFile(filepath.Join(right, "system", "build.prop"), []byte("ro.foo=1\nro.bar=new\nro.baz=added\n"), 0o644)
	_ = os.WriteFile(filepath.Join(right, "system", "etc", "custom.xml"), []byte("<cfg/>"), 0o644)
	_ = os.WriteFile(filepath.Join(left, "system", "etc", "removed.xml"), []byte("<old/>"), 0o644)

	// Verify > 2 MiB large file streams at full size (never 0-byte truncated) and update-binary calls install_module
	largePayload := make([]byte, (2<<20)+128*1024)
	for i := range largePayload {
		largePayload[i] = byte(i % 251)
	}
	_ = os.WriteFile(filepath.Join(right, "system", "etc", "large_blob.bin"), largePayload, 0o644)

	res, err := ExportDiffToModuleZIP(
		context.Background(),
		"directory",
		left,
		right,
		[]string{"system/build.prop", "system/etc/custom.xml", "system/etc/large_blob.bin", "system/etc/removed.xml"},
		outDir,
		"DiffTestMod",
	)
	if err != nil {
		t.Fatalf("ExportDiffToModuleZIP failed: %v", err)
	}
	if res.OverlayFiles != 2 || res.PropCount != 2 {
		t.Fatalf("expected 2 overlay files & 2 props, got %+v", res)
	}
	zr, err := zip.OpenReader(res.ZipPath)
	if err != nil {
		t.Fatalf("open zip failed: %v", err)
	}
	defer zr.Close()
	entries := map[string]uint64{}
	var hasInstallModule bool
	for _, f := range zr.File {
		entries[f.Name] = f.UncompressedSize64
		if f.Name == "META-INF/com/google/android/update-binary" {
			rc, _ := f.Open()
			buf := make([]byte, 1024)
			n, _ := rc.Read(buf)
			_ = rc.Close()
			hasInstallModule = strings.Contains(string(buf[:n]), "install_module")
		}
	}
	if !hasInstallModule {
		t.Fatalf("update-binary must invoke install_module for Magisk/KSU/APatch")
	}
	if entries["system/etc/large_blob.bin"] != uint64(len(largePayload)) {
		t.Fatalf("large file truncated! expected %d bytes, got %d", len(largePayload), entries["system/etc/large_blob.bin"])
	}
	for _, want := range []string{"module.prop", "system.prop", "customize.sh", "system/etc/custom.xml"} {
		if _, ok := entries[want]; !ok {
			t.Fatalf("missing expected entry %s in module zip: %v", want, entries)
		}
	}

	bundle, err := BuildPortingRulesFromDiff(
		context.Background(),
		"directory",
		left,
		right,
		[]string{"system/build.prop", "system/etc/custom.xml", "system/etc/removed.xml"},
	)
	if err != nil {
		t.Fatalf("BuildPortingRulesFromDiff failed: %v", err)
	}
	if len(bundle.PropRules) != 2 {
		t.Fatalf("expected 2 prop rules, got %d", len(bundle.PropRules))
	}
	if len(bundle.FileRules) != 2 {
		t.Fatalf("expected 2 file rules, got %d (%+v)", len(bundle.FileRules), bundle.FileRules)
	}
	foundDel := false
	for _, r := range bundle.FileRules {
		if r.Op == "delete_file" && strings.HasSuffix(r.TargetRel, "removed.xml") {
			foundDel = true
		}
	}
	if !foundDel {
		t.Fatalf("expected delete_file rule for removed.xml: %+v", bundle.FileRules)
	}
}
