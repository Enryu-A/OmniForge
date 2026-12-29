package sdat

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestV2011_2_2_ImgToSdatRollbackFailureReportsBackupHonestly(t *testing.T) {
	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "system.img")
	imgData := make([]byte, 8192)
	copy(imgData, []byte("NEW_IMAGE_BLOCK_DATA"))
	if err := os.WriteFile(imgPath, imgData, 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	origDat := filepath.Join(outDir, "system.new.dat")
	origList := filepath.Join(outDir, "system.transfer.list")
	if err := os.WriteFile(origDat, []byte("OLD_DAT_V1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(origList, []byte("OLD_LIST_V1"), 0o644); err != nil {
		t.Fatal(err)
	}

	origRename := sdatRenameFn
	t.Cleanup(func() { sdatRenameFn = origRename })

	sdatRenameFn = func(oldpath, newpath string) error {
		// Fail publishing transfer.list AND fail rolling back .bak -> system.new.dat.
		if strings.HasSuffix(newpath, ".transfer.list") {
			return errors.New("simulated transfer.list rename failure")
		}
		if strings.Contains(oldpath, ".img2sdat-olddat-") && strings.HasSuffix(newpath, ".new.dat") {
			return errors.New("simulated rollback rename EPERM")
		}
		return os.Rename(oldpath, newpath)
	}

	_, err := ConvertImgToSdat(context.Background(), ImgToSdatRequest{
		InputImagePath: imgPath,
		OutputDir:      outDir,
		Partition:      "system",
	}, nil)
	if err == nil {
		t.Fatalf("expected ConvertImgToSdat to fail when transfer.list rename and rollback both fail")
	}
	pe := apperr.ToPublic(err)
	msg := pe.UserMessage + " " + err.Error()
	if strings.Contains(msg, "完好") || strings.Contains(msg, "已回滚恢复") {
		t.Fatalf("error must NOT falsely claim original files are intact/restored when rollback failed: %s", msg)
	}
	if !strings.Contains(msg, "回滚恢复旧 .new.dat 失败") || !strings.Contains(msg, ".img2sdat-olddat-") {
		t.Fatalf("expected error to report rollback failure and backup file path, got: %s", msg)
	}
}
