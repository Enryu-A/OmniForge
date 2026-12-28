package app

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"omniforge/internal/core/porting"
	"omniforge/internal/core/settings"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

func TestAuditRound3ShutdownDoesNotDeadlockDuringActiveTask(t *testing.T) {
	tmp := sysinfo.ExpandLongPath(t.TempDir())
	svc, err := NewService(filepath.Join(tmp, "OmniForge_Data"))
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	_, err = svc.queue.Submit("porting_run", "模拟退出前落盘锁", func(ctx context.Context, _ taskqueue.Reporter) (any, error) {
		close(started)
		<-ctx.Done()
		// Reproduces persistBoard() / ListAVBKeys() acquiring workspaceMu during cancellation.
		svc.workspaceMu.Lock()
		svc.workspaceMu.Unlock()
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not start")
	}

	done := make(chan struct{})
	go func() {
		svc.Shutdown(context.Background())
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Service.Shutdown deadlocked while worker acquired workspaceMu on cancellation")
	}
}

func TestAuditRound3ReplaceAllFoldHandlesUnicodeCaseLengthChange(t *testing.T) {
	// U+0130 ('İ', 2 UTF-8 bytes -> "i\u0307", 3 UTF-8 bytes) and U+212A ('K', 3 bytes -> "k", 1 byte)
	samples := []string{
		"prefix İİİ C:\\Users\\TestUser\\SecretPath\\rom.img suffix",
		"prefix KKK c:\\users\\testuser\\secretpath\\rom.img suffix",
	}
	for _, in := range samples {
		out := replaceAllFold(in, `C:\Users\TestUser\SecretPath`, "<OMNIFORGE_DATA>")
		if !utf8.ValidString(out) {
			t.Fatalf("replaceAllFold produced invalid UTF-8: %q", out)
		}
		if !strings.Contains(out, "<OMNIFORGE_DATA>\\rom.img") {
			t.Fatalf("expected path redacted in %q, got %q", in, out)
		}
		if strings.Contains(strings.ToLower(out), "secretpath") {
			t.Fatalf("secret path leaked in %q", out)
		}
	}
}

func TestAuditRound3InspectZipClassificationAndTargetRootSanitization(t *testing.T) {
	tmp := sysinfo.ExpandLongPath(t.TempDir())

	makeZip := func(name string, files map[string]string) string {
		t.Helper()
		p := filepath.Join(tmp, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		for k, v := range files {
			w, wErr := zw.Create(k)
			if wErr != nil {
				t.Fatal(wErr)
			}
			if _, wErr := w.Write([]byte(v)); wErr != nil {
				t.Fatal(wErr)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// 1. Fastboot zip (images/*.img, no .transfer.list) must classify as fastboot_zip, NOT sdat_zip.
	fbZip := makeZip("miui_fastboot.zip", map[string]string{
		"images/boot.img":   "bootdata",
		"images/system.img": "sysdata",
	})
	inspFB, err := porting.InspectInputSource(context.Background(), fbZip, "donor")
	if err != nil {
		t.Fatalf("InspectInputSource(fastboot_zip): %v", err)
	}
	if inspFB.Kind != "fastboot_zip" {
		t.Fatalf("expected fastboot_zip, got %q", inspFB.Kind)
	}

	// 2. sdat zip with mixed .transfer.list and boot.img must tag only .transfer.list parts as Filesystem="sdat".
	sdatZip := makeZip("ota_sdat.zip", map[string]string{
		"system.transfer.list": "4\n0\n",
		"system.new.dat.br":    "br",
		"boot.img":             "bootdata",
	})
	inspSdat, err := porting.InspectInputSource(context.Background(), sdatZip, "donor")
	if err != nil {
		t.Fatalf("InspectInputSource(sdat_zip): %v", err)
	}
	if inspSdat.Kind != "sdat_zip" {
		t.Fatalf("expected sdat_zip, got %q", inspSdat.Kind)
	}
	for _, p := range inspSdat.Partitions {
		if p.Name == "system" && p.Filesystem != "sdat" {
			t.Fatalf("expected system partition to have Filesystem=sdat, got %q", p.Filesystem)
		}
		if p.Name == "boot" && p.Filesystem == "sdat" {
			t.Fatalf("expected boot.img NOT to be tagged as sdat")
		}
	}

	// 3. SanitizeCardForRecipe must strip targetRoot local path.
	c := porting.NewCard(porting.CardModifyFilePatch, porting.ColModify)
	c.Config["targetRoot"] = `C:\Users\secret\worktree`
	c.Config["rules"] = []any{map[string]any{"op": "write_text", "targetRel": "etc/a.conf", "content": "ok"}}
	san := porting.SanitizeCardForRecipe(c)
	if _, leaked := san.Config["targetRoot"]; leaked {
		t.Fatalf("targetRoot leaked into sanitized recipe: %+v", san.Config)
	}
}

func TestAuditRound3LegacyMigrationPreservesBehaviorDefaults(t *testing.T) {
	tmp := sysinfo.ExpandLongPath(t.TempDir())
	dataRoot := filepath.Join(tmp, "OmniForge_Data")
	if err := os.MkdirAll(filepath.Join(dataRoot, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(tmp, "legacy-migration.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	manifestJSON := `{"format":"omniforge-migration-pack","schemaVersion":1,"exportedAt":"2026-01-01T00:00:00Z","appVersion":"1.5.0"}`
	legacyYAML := `schema_version: 1
appearance:
  theme_mode: dark
  seed_color_source: system
  custom_seed_hex: "#3B68FF"
repack_defaults:
  compression_level: 6
  output_format: fastboot_tgz
  verify_after_repack: true
logging:
  level: INFO
  max_size_mb: 10
`
	for name, body := range map[string]string{
		"manifest.json":        manifestJSON,
		"config/settings.yaml": legacyYAML,
	} {
		w, wErr := zw.Create(name)
		if wErr != nil {
			t.Fatal(wErr)
		}
		if _, wErr := w.Write([]byte(body)); wErr != nil {
			t.Fatal(wErr)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(dataRoot, "config", "settings.yaml")
	_, err = settings.ImportMigrationPack(
		zipPath,
		dataRoot,
		cfgPath,
		filepath.Join(dataRoot, "schemes", "user"),
		filepath.Join(dataRoot, "recipes"),
		func([]byte) error { return nil },
		func([]byte) error { return nil },
	)
	if err != nil {
		t.Fatalf("ImportMigrationPack: %v", err)
	}
	mgr, err := settings.LoadOrCreate(cfgPath, dataRoot)
	if err != nil {
		t.Fatalf("LoadOrCreate after migration: %v", err)
	}
	b := mgr.Get().Behavior
	if b.CloseAction != settings.CloseActionMinimizeToTray || !b.ConfirmExitWhenBusy || !b.NotifyOnBackgroundTask || !b.ShowMinimizeTip {
		t.Fatalf("legacy migration pack clobbered BehaviorConfig defaults: %+v", b)
	}
}
