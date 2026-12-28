package forceadb

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestApplyColorOSAndHyperOSAndModuleAndRamdisk(t *testing.T) {
	// 1. ColorOS worktree patch: sets eng props and removes ro.secureboot.lockstate
	wt := t.TempDir()
	propPath := filepath.Join(wt, "build.prop")
	if err := os.WriteFile(propPath, []byte("ro.build.type=user\nro.secureboot.lockstate=locked\nro.adb.secure=1\n"), 0o644); err != nil {
		t.Fatalf("write build.prop: %v", err)
	}
	res, err := Apply(ApplyRequest{
		PresetID:    PresetColorOS1516,
		WorkTreeDir: wt,
	})
	if err != nil {
		t.Fatalf("Apply ColorOS failed: %v", err)
	}
	if res.Mode != "worktree" || len(res.ModifiedFiles) != 1 {
		t.Fatalf("unexpected ColorOS result: %+v", res)
	}
	raw, _ := os.ReadFile(propPath)
	text := string(raw)
	if strings.Contains(text, "ro.secureboot.lockstate") {
		t.Fatalf("expected ro.secureboot.lockstate removed, got:\n%s", text)
	}
	if !strings.Contains(text, "ro.adb.secure=0") || !strings.Contains(text, "ro.build.type=eng") {
		t.Fatalf("expected eng & adb props written, got:\n%s", text)
	}

	// 2. HyperOS lossless module ZIP export with unified codename
	outDir := t.TempDir()
	modRes, err := Apply(ApplyRequest{
		PresetID:       PresetHyperOS2,
		OutputDir:      outDir,
		DeviceCodename: "houji",
		ExportAsModule: true,
	})
	if err != nil {
		t.Fatalf("Apply HyperOS module failed: %v", err)
	}
	if modRes.Mode != "module" || modRes.OutputZipPath == "" {
		t.Fatalf("unexpected module result: %+v", modRes)
	}
	zr, err := zip.OpenReader(modRes.OutputZipPath)
	if err != nil {
		t.Fatalf("open module zip: %v", err)
	}
	defer zr.Close()
	foundSysProp := false
	for _, f := range zr.File {
		if f.Name == "system.prop" {
			foundSysProp = true
		}
	}
	if !foundSysProp {
		t.Fatalf("expected system.prop in module zip")
	}

	// 3. Ramdisk rescue mode (prop.default + init.rc)
	rd := t.TempDir()
	if err := os.WriteFile(filepath.Join(rd, "prop.default"), []byte("ro.adb.secure=1\n"), 0o644); err != nil {
		t.Fatalf("write prop.default: %v", err)
	}
	if err := os.WriteFile(filepath.Join(rd, "init.rc"), []byte("on boot\n    start healthd\n"), 0o644); err != nil {
		t.Fatalf("write init.rc: %v", err)
	}
	rdRes, err := Apply(ApplyRequest{
		PresetID:    PresetRamdiskRescue,
		WorkTreeDir: rd,
		PatchInitRC: true,
	})
	if err != nil {
		t.Fatalf("Apply ramdisk rescue failed: %v", err)
	}
	if rdRes.Mode != "ramdisk" || len(rdRes.ModifiedFiles) != 2 {
		t.Fatalf("unexpected ramdisk result: %+v", rdRes)
	}
	initRaw, _ := os.ReadFile(filepath.Join(rd, "init.rc"))
	if !strings.Contains(string(initRaw), "OmniForge Force-ADB") {
		t.Fatalf("expected init.rc trigger appended, got:\n%s", string(initRaw))
	}
}

func TestDiagnoseADBPropsLayers(t *testing.T) {
	// Prop layer blocked
	d1 := DiagnoseADBProps(map[string]string{
		"ro.debuggable":          "0",
		"ro.adb.secure":          "1",
		"persist.sys.usb.config": "mtp",
	})
	if d1.Status != "prop_blocked" {
		t.Fatalf("expected prop_blocked, got %+v", d1)
	}

	// USB gadget layer blocked
	d2 := DiagnoseADBProps(map[string]string{
		"ro.debuggable":          "1",
		"ro.adb.secure":          "0",
		"persist.sys.usb.config": "mtp,adb",
		"init.svc.adbd":          "running",
		"sys.usb.state":          "mtp",
	})
	if d2.Status != "gadget_blocked" {
		t.Fatalf("expected gadget_blocked, got %+v", d2)
	}

	// Healthy
	d3 := DiagnoseADBProps(map[string]string{
		"ro.debuggable":          "1",
		"ro.adb.secure":          "0",
		"persist.sys.usb.config": "mtp,adb",
		"init.svc.adbd":          "running",
		"sys.usb.state":          "mtp,adb",
	})
	if d3.Status != "ok" {
		t.Fatalf("expected ok, got %+v", d3)
	}
}
