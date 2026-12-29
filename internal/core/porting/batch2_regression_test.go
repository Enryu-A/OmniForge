package porting

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 2.1: Snapshot restore must confine TargetPath to allowedRoots, reject boardID/snapID traversal,
// and roll back already-restored files if a mid-restore failure occurs (no silent half-rollback).
func TestBatch2_1_SnapshotRestoreConfinementTraversalAndTransactionalRollback(t *testing.T) {
	tmp := t.TempDir()
	snaps, err := NewSnapshotStore(filepath.Join(tmp, "snaps"))
	if err != nil {
		t.Fatal(err)
	}
	workRoot := filepath.Join(tmp, "worktree")
	outsideDir := filepath.Join(tmp, "outside")
	_ = os.MkdirAll(workRoot, 0o755)
	_ = os.MkdirAll(outsideDir, 0o755)

	outsideSecret := filepath.Join(outsideDir, "important.txt")
	if err := os.WriteFile(outsideSecret, []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}

	// (a) boardID / snapID traversal must be rejected.
	if _, err := snaps.Restore("../escape", "snap1", []string{workRoot}); err == nil {
		t.Fatal("expected boardID traversal to be rejected")
	}
	if _, err := snaps.Restore("board1", "../escape", []string{workRoot}); err == nil {
		t.Fatal("expected snapID traversal to be rejected")
	}
	if err := snaps.RestoreSingleFile("board1", "../escape", filepath.Join(workRoot, "a.txt"), []string{workRoot}); err == nil {
		t.Fatal("expected RestoreSingleFile snapID traversal to be rejected")
	}

	// (b) Crafted snapshot.json targeting an outside file (ExistedBefore=false deletion attack) must be rejected & file intact.
	craftDir := filepath.Join(tmp, "snaps", "board1", "snap-evil-del")
	_ = os.MkdirAll(craftDir, 0o755)
	evilDel := SnapshotManifest{
		ID:      "snap-evil-del",
		BoardID: "board1",
		Entries: []SnapshotEntry{{TargetPath: outsideSecret, ExistedBefore: false}},
	}
	raw, _ := json.Marshal(evilDel)
	_ = os.WriteFile(filepath.Join(craftDir, "snapshot.json"), raw, 0o644)
	if _, err := snaps.Restore("board1", "snap-evil-del", []string{workRoot}); err == nil {
		t.Fatal("expected crafted deletion outside workRoot to be rejected")
	}
	if got, err := os.ReadFile(outsideSecret); err != nil || string(got) != "keep-me" {
		t.Fatalf("outside file was modified/deleted: err=%v content=%q", err, string(got))
	}

	// (c) Crafted snapshot.json overwriting an outside file (ExistedBefore=true) must be rejected & file intact.
	craftDir2 := filepath.Join(tmp, "snaps", "board1", "snap-evil-ovr")
	_ = os.MkdirAll(filepath.Join(craftDir2, "files"), 0o755)
	_ = os.WriteFile(filepath.Join(craftDir2, "files", "0001_evil"), []byte("pwned"), 0o644)
	evilOvr := SnapshotManifest{
		ID:      "snap-evil-ovr",
		BoardID: "board1",
		Entries: []SnapshotEntry{{TargetPath: outsideSecret, ExistedBefore: true, BackupRelPath: "files/0001_evil"}},
	}
	raw2, _ := json.Marshal(evilOvr)
	_ = os.WriteFile(filepath.Join(craftDir2, "snapshot.json"), raw2, 0o644)
	if _, err := snaps.Restore("board1", "snap-evil-ovr", []string{workRoot}); err == nil {
		t.Fatal("expected crafted overwrite outside workRoot to be rejected")
	}
	if got, err := os.ReadFile(outsideSecret); err != nil || string(got) != "keep-me" {
		t.Fatalf("outside file was overwritten: err=%v content=%q", err, string(got))
	}

	// (d) Mid-restore failure must roll back already-restored files (no silent half-rollback).
	// Entry[0] is applied second (reverse iteration), Entry[1] is applied first.
	// Make Entry[0]'s target path a directory on disk so Entry[1] succeeds first, then Entry[0] fails -> Entry[1] MUST be undone!
	f1 := filepath.Join(workRoot, "f1.txt")
	f2 := filepath.Join(workRoot, "f2.txt")
	_ = os.WriteFile(f1, []byte("orig-f1"), 0o644)
	_ = os.WriteFile(f2, []byte("orig-f2"), 0o644)

	snap := snaps.Begin("board1", "c1", "MultiFile")
	if err := snaps.RecordBeforeWrite(snap, f1); err != nil {
		t.Fatal(err)
	}
	if err := snaps.RecordBeforeWrite(snap, f2); err != nil {
		t.Fatal(err)
	}
	if err := snaps.Commit(snap); err != nil {
		t.Fatal(err)
	}

	// Mutate f2 to new content, and turn f1 into a directory so restoring f1 fails mid-transaction!
	_ = os.WriteFile(f2, []byte("modified-f2"), 0o644)
	_ = os.Remove(f1)
	_ = os.MkdirAll(f1, 0o755)

	_, rErr := snaps.Restore("board1", snap.ID, []string{workRoot})
	if rErr == nil {
		t.Fatal("expected mid-restore failure when f1 became a directory")
	}
	// f2 must have been automatically rolled back to "modified-f2" (pre-restore state), NOT left half-restored as "orig-f2"!
	if got, _ := os.ReadFile(f2); string(got) != "modified-f2" {
		t.Fatalf("silent half-rollback detected: f2=%q, want pre-restore \"modified-f2\"", string(got))
	}
}

// 2.2: All 6 exported fastboot scripts must safely quote/escape filenames & partition names against sh and bat injection.
func TestBatch2_2_ExportFastbootScriptEscapingNoInjection(t *testing.T) {
	srcDir := t.TempDir()
	names := []string{
		"x;calc;.img",
		"a%PATH%b.img",
		"part $(id).img",
		"odd'name.img",
	}
	var imgs []string
	for _, n := range names {
		p := filepath.Join(srcDir, n)
		if err := os.WriteFile(p, []byte("img"), 0o644); err != nil {
			t.Fatalf("create fixture %q: %v", n, err)
		}
		imgs = append(imgs, p)
	}

	outDir, err := ExportFastbootFolderWithOptions(imgs, filepath.Join(t.TempDir(), "fb-esc"), "Board & %PATH%", FastbootExportOptions{
		InactiveSlotSafe: true,
	})
	if err != nil {
		t.Fatalf("ExportFastbootFolderWithOptions failed: %v", err)
	}

	inShRaw, err := os.ReadFile(filepath.Join(outDir, "flash_inactive_slot.sh"))
	if err != nil {
		t.Fatal(err)
	}
	inSh := string(inShRaw)
	// Partition name with semicolon MUST be single-quoted so shell never executes `calc`.
	if !strings.Contains(inSh, `fastboot flash 'x;calc;'"_${TARGET_SLOT}" "$SCRIPT_DIR/images/"'x;calc;.img'`) {
		t.Fatalf("flash_inactive_slot.sh failed to single-quote semicolon partition/filename:\n%s", inSh)
	}
	if !strings.Contains(inSh, `'part $(id)'"_${TARGET_SLOT}"`) {
		t.Fatalf("flash_inactive_slot.sh failed to single-quote $(id):\n%s", inSh)
	}
	if !strings.Contains(inSh, `'odd'\''name'`) {
		t.Fatalf("flash_inactive_slot.sh failed to escape single quote:\n%s", inSh)
	}

	// All 3 .bat scripts must double '%' -> '%%' inside quotes and NOT use EnableDelayedExpansion.
	for _, batName := range []string{"flash_all.bat", "flash_inactive_slot.bat", "rollback_original.bat"} {
		raw, err := os.ReadFile(filepath.Join(outDir, batName))
		if err != nil {
			t.Fatal(err)
		}
		txt := string(raw)
		if strings.Contains(txt, "EnableDelayedExpansion") {
			t.Fatalf("%s must not enable delayed expansion", batName)
		}
		if !strings.Contains(txt, `a%%PATH%%b.img`) {
			t.Fatalf("%s did not escape %%PATH%%:\n%s", batName, txt)
		}
		if strings.Contains(txt, `a%PATH%b.img`) {
			t.Fatalf("%s contains unescaped %%PATH%%:\n%s", batName, txt)
		}
		// Special partition names containing ';' or space must be double-quoted in .bat too.
		if !strings.Contains(txt, `"x;calc;`) {
			t.Fatalf("%s did not quote semicolon partition name:\n%s", batName, txt)
		}
	}
}
