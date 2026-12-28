package porting

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportFastbootInactiveSlotSafeAndReleaseNotes101(t *testing.T) {
	srcDir := t.TempDir()
	bootImg := filepath.Join(srcDir, "boot.img")
	superImg := filepath.Join(srcDir, "super.img")
	_ = os.WriteFile(bootImg, []byte("bootdata"), 0o644)
	_ = os.WriteFile(superImg, []byte("superdata"), 0o644)

	outDir, err := ExportFastbootFolderWithOptions(
		[]string{bootImg, superImg},
		filepath.Join(t.TempDir(), "fb-safe"),
		"HyperOS Port",
		FastbootExportOptions{InactiveSlotSafe: true},
	)
	if err != nil {
		t.Fatalf("ExportFastbootFolderWithOptions failed: %v", err)
	}
	for _, rel := range []string{
		"flash_all.bat",
		"flash_all.sh",
		"flash_inactive_slot.bat",
		"flash_inactive_slot.sh",
		"rollback_original.bat",
		"rollback_original.sh",
	} {
		if _, err := os.Stat(filepath.Join(outDir, rel)); err != nil {
			t.Fatalf("expected generated script %s: %v", rel, err)
		}
	}
	inBat, _ := os.ReadFile(filepath.Join(outDir, "flash_inactive_slot.bat"))
	if !strings.Contains(string(inBat), "fastboot getvar current-slot") || !strings.Contains(string(inBat), "fastboot set_active") {
		t.Fatalf("unexpected flash_inactive_slot.bat content:\n%s", string(inBat))
	}

	board := NewBoardFromTemplate(PortCrossBrand, "测试跨品牌移植")
	board.DonorModel = "ColorOS 16"
	board.TargetModel = "Redmi K70"
	card := NewCard(CardOutputReleaseNotes, ColOutput)
	card.Config = map[string]any{
		"requiredBaseVersion": "OS2.0.104.0.VNKCNXM",
		"selinuxMode":         "Enforcing",
		"knownIssues":         "红外暂不可用",
		"wontFix":             "官方 OTA 不可用",
		"flashSteps":          "1. 解锁 BL\n2. 运行 flash_inactive_slot.bat",
		"rollbackNote":        "执行 fastboot set_active a 回退",
	}
	md := RenderReleaseNotesMarkdown(board, card)
	for _, want := range []string{"OS2.0.104.0.VNKCNXM", "Enforcing", "暂不修复", "官方 OTA 不可用", "flash_inactive_slot.bat", "fastboot set_active a"} {
		if !strings.Contains(md, want) {
			t.Fatalf("expected release notes to contain %q, got:\n%s", want, md)
		}
	}
}
