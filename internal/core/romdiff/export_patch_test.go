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

	res, err := ExportDiffToModuleZIP(
		context.Background(),
		"directory",
		left,
		right,
		[]string{"system/build.prop", "system/etc/custom.xml", "system/etc/removed.xml"},
		outDir,
		"DiffTestMod",
	)
	if err != nil {
		t.Fatalf("ExportDiffToModuleZIP failed: %v", err)
	}
	if res.OverlayFiles != 1 || res.PropCount != 2 {
		t.Fatalf("expected 1 overlay file & 2 props, got %+v", res)
	}
	zr, err := zip.OpenReader(res.ZipPath)
	if err != nil {
		t.Fatalf("open zip failed: %v", err)
	}
	defer zr.Close()
	entries := map[string]bool{}
	for _, f := range zr.File {
		entries[f.Name] = true
	}
	for _, want := range []string{"module.prop", "system.prop", "system/etc/custom.xml"} {
		if !entries[want] {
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
