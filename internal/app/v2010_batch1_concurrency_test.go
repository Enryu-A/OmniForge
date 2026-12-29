package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/sysinfo"
)

func TestV2010_1_1_RollbackBlockedWhileBoardRunningAndSerializedByProjectLock(t *testing.T) {
	dataRoot := t.TempDir()
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())

	workRoot := filepath.Join(t.TempDir(), "worktree")
	if err := os.MkdirAll(filepath.Join(workRoot, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(workRoot, "etc", "test.conf")
	if err := os.WriteFile(targetFile, []byte("ORIG_CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}

	board := porting.Board{
		ID:   "board-rb-lock",
		Name: "RollbackLockTest",
		Cards: []porting.Card{
			{
				ID:      "c-base",
				Type:    porting.CardInputBase,
				Column:  porting.ColInput,
				Title:   "底包",
				Enabled: true,
				Status:  porting.StatusConfigured,
				Config:  map[string]any{"unpackedRoot": workRoot},
			},
			{
				ID:      "c-patch",
				Type:    porting.CardModifyFilePatch,
				Column:  porting.ColModify,
				Title:   "补丁",
				Enabled: true,
				Status:  porting.StatusConfigured,
				Config:  map[string]any{"targetRoot": workRoot},
			},
		},
	}
	if _, err := svc.portingStore.Save(board); err != nil {
		t.Fatal(err)
	}

	snap := svc.portingSnaps.Begin(board.ID, "c-patch", "补丁")
	if err := svc.portingSnaps.RecordBeforeWrite(snap, targetFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetFile, []byte("MODIFIED_BY_CARD"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.portingSnaps.Commit(snap); err != nil {
		t.Fatal(err)
	}

	// (a) While board is marked actively running, BOTH full & single-file rollback MUST be rejected with CodeBlocked.
	svc.portingRunMu.Lock()
	svc.portingActiveBoards[board.ID] = "task-running-1"
	svc.portingRunMu.Unlock()

	rb1 := svc.RollbackPortingSnapshot(board.ID, snap.ID)
	if rb1.OK || rb1.Error == nil || rb1.Error.Code != apperr.CodeBlocked {
		t.Fatalf("expected RollbackPortingSnapshot to be blocked while board runs, got ok=%v err=%+v", rb1.OK, rb1.Error)
	}
	rbSingle := svc.RollbackPortingSingleFile(board.ID, snap.ID, targetFile)
	if rbSingle.OK || rbSingle.Error == nil || rbSingle.Error.Code != apperr.CodeBlocked {
		t.Fatalf("expected RollbackPortingSingleFile to be blocked while board runs, got ok=%v err=%+v", rbSingle.OK, rbSingle.Error)
	}
	gotDuringRun, _ := os.ReadFile(targetFile)
	if string(gotDuringRun) != "MODIFIED_BY_CARD" {
		t.Fatalf("blocked rollback must not touch target file, got %q", string(gotDuringRun))
	}

	svc.portingRunMu.Lock()
	delete(svc.portingActiveBoards, board.ID)
	svc.portingRunMu.Unlock()

	// (b) Hold project lock on workRoot (simulating another board's card writing to the same worktree):
	// RollbackPortingSnapshot MUST wait until the project lock is released!
	unlockCard, err := svc.lockProjectContext(context.Background(), workRoot)
	if err != nil {
		t.Fatal(err)
	}
	var rbDone atomic.Bool
	var rbResp Response[porting.Board]
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		rbResp = svc.RollbackPortingSnapshot(board.ID, snap.ID)
		rbDone.Store(true)
	}()

	time.Sleep(80 * time.Millisecond)
	if rbDone.Load() {
		unlockCard()
		t.Fatalf("RollbackPortingSnapshot bypassed project lock while another writer held workRoot")
	}
	unlockCard()
	wg.Wait()

	if !rbResp.OK {
		t.Fatalf("RollbackPortingSnapshot failed after lock release: %+v", rbResp.Error)
	}
	gotAfter, _ := os.ReadFile(targetFile)
	if string(gotAfter) != "ORIG_CONTENT" {
		t.Fatalf("expected file restored to ORIG_CONTENT, got %q", string(gotAfter))
	}
}

func TestV2010_1_2_OutputCardLocksAndConcurrentAtomicUniqueExport(t *testing.T) {
	board := &porting.Board{ID: "b1", Name: "SameNameBoard"}
	projectsDir := filepath.Join(t.TempDir(), "projects")

	// Verify all output & root cards produce non-empty project lock targets.
	for _, ct := range []porting.CardType{
		porting.CardModifyRoot,
		porting.CardOutputSuper,
		porting.CardOutputAVB,
		porting.CardOutputExportFastboot,
		porting.CardOutputExportRecovery,
		porting.CardOutputExportDSU,
		porting.CardOutputExportImages,
	} {
		card := &porting.Card{ID: "c-" + string(ct), Type: ct, Config: map[string]any{}}
		if target := derivePortingCardWriteLockTarget(board, card, projectsDir); target == "" {
			t.Fatalf("expected non-empty lock target for card type %s", ct)
		}
	}

	// Concurrent same-name fastboot exports & atomic ReserveUniqueDir/File: all 12 must get distinct dirs/files with intact content.
	outRoot := t.TempDir()
	const workers = 12
	srcImgs := make([]string, workers)
	for i := 0; i < workers; i++ {
		p := filepath.Join(t.TempDir(), "boot.img")
		if err := os.WriteFile(p, []byte(fmt.Sprintf("PAYLOAD_%02d", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		srcImgs[i] = p
	}

	desiredDir := filepath.Join(outRoot, "same-board-fastboot")
	results := make([]string, workers)
	errs := make([]error, workers)
	startCh := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startCh
			results[idx], errs[idx] = porting.ExportFastbootFolderWithOptions([]string{srcImgs[idx]}, desiredDir, "SameNameBoard", porting.FastbootExportOptions{})
		}(i)
	}
	close(startCh)
	wg.Wait()

	seenDirs := make(map[string]bool, workers)
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d export failed: %v", i, errs[i])
		}
		if seenDirs[results[i]] {
			t.Fatalf("duplicate output dir assigned concurrently: %s", results[i])
		}
		seenDirs[results[i]] = true
		got, err := os.ReadFile(filepath.Join(results[i], "images", "boot.img"))
		if err != nil {
			t.Fatalf("worker %d missing exported image: %v", i, err)
		}
		want := fmt.Sprintf("PAYLOAD_%02d", i)
		if string(got) != want {
			t.Fatalf("worker %d content cross-talk: got %q, want %q", i, string(got), want)
		}
	}

	// Also stress-test ReserveUniqueFile concurrency directly.
	desiredFile := filepath.Join(outRoot, "concurrent.zip")
	filePaths := make([]string, workers)
	startCh2 := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startCh2
			f, p, _, err := sysinfo.ReserveUniqueFile(desiredFile, 0o644)
			if err != nil {
				errs[idx] = err
				return
			}
			_, _ = f.WriteString(fmt.Sprintf("FILE_%02d", idx))
			_ = f.Close()
			filePaths[idx] = p
		}(i)
	}
	close(startCh2)
	wg.Wait()
	seenFiles := make(map[string]bool, workers)
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("ReserveUniqueFile worker %d failed: %v", i, errs[i])
		}
		if seenFiles[filePaths[i]] {
			t.Fatalf("duplicate reserved file path: %s", filePaths[i])
		}
		seenFiles[filePaths[i]] = true
	}
}
