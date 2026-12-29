package sysinfo

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestCheckRequiredDiskSpaceReportsExactDeficit(t *testing.T) {
	err := CheckRequiredDiskSpace(t.TempDir(), 1<<60, "提取 payload.bin 分区")
	if err == nil {
		t.Fatal("expected insufficient space error for 1 EiB requirement")
	}
	ae := apperr.AsError(err)
	if ae.Code != apperr.CodeInsufficientSpace {
		t.Fatalf("expected %s, got %s (%s)", apperr.CodeInsufficientSpace, ae.Code, ae.UserMessage)
	}
	if !strings.Contains(ae.UserMessage, "还差") || !strings.Contains(ae.UserMessage, "提取 payload.bin 分区") {
		t.Fatalf("expected deficit and operation label in error message, got: %q", ae.UserMessage)
	}
}

func TestReserveUniqueFileAndDirNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	orig := filepath.Join(dir, "system.img")

	// First time: unused -> reserves original path atomically
	f1, got1, renamed1, err := ReserveUniqueFile(orig, 0o644)
	if err != nil || renamed1 || got1 != orig {
		t.Fatalf("first ReserveUniqueFile got (%q, %v, %v)", got1, renamed1, err)
	}
	_, _ = f1.WriteString("v1")
	_ = f1.Close()

	// Second time: exists -> reserves system-2.img atomically
	f2, got2, renamed2, err := ReserveUniqueFile(orig, 0o644)
	if err != nil || !renamed2 || got2 != filepath.Join(dir, "system-2.img") {
		t.Fatalf("second ReserveUniqueFile got (%q, %v, %v)", got2, renamed2, err)
	}
	_, _ = f2.WriteString("v2")
	_ = f2.Close()

	// Third time: reserves system-3.img atomically
	f3, got3, renamed3, err := ReserveUniqueFile(orig, 0o644)
	if err != nil || !renamed3 || got3 != filepath.Join(dir, "system-3.img") {
		t.Fatalf("third ReserveUniqueFile got (%q, %v, %v)", got3, renamed3, err)
	}
	_ = f3.Close()

	// Compound extension .tar.gz preserved cleanly
	tgz := filepath.Join(dir, "rom.tar.gz")
	if err := os.WriteFile(tgz, []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	fTgz, gotTgz, renamedTgz, err := ReserveUniqueFile(tgz, 0o644)
	if err != nil || !renamedTgz || gotTgz != filepath.Join(dir, "rom-2.tar.gz") {
		t.Fatalf("compound ext ReserveUniqueFile got (%q, %v, %v)", gotTgz, renamedTgz, err)
	}
	_ = fTgz.Close()
}

func TestFormatSourceIOErrorIdentifiesFileAndStage(t *testing.T) {
	errLocked := FormatSourceIOError("解包分区镜像", `E:\USB\super.img`, syscall.Errno(32))
	ae1 := apperr.AsError(errLocked)
	if !strings.Contains(ae1.UserMessage, `E:\USB\super.img`) || !strings.Contains(ae1.UserMessage, "解包分区镜像") || !strings.Contains(ae1.UserMessage, "占用") {
		t.Fatalf("unexpected locked message: %q", ae1.UserMessage)
	}

	errUnplugged := FormatSourceIOError("回打包线刷包", `F:\ROM\miui.tgz`, syscall.Errno(1167))
	ae2 := apperr.AsError(errUnplugged)
	if !strings.Contains(ae2.UserMessage, `F:\ROM\miui.tgz`) || !strings.Contains(ae2.UserMessage, "回打包线刷包") || !strings.Contains(ae2.UserMessage, "断开") {
		t.Fatalf("unexpected unplugged message: %q", ae2.UserMessage)
	}

	errMissing := FormatSourceIOError("读取 payload.bin", `G:\ota.zip`, os.ErrNotExist)
	ae3 := apperr.AsError(errMissing)
	if !strings.Contains(ae3.UserMessage, `G:\ota.zip`) || !strings.Contains(ae3.UserMessage, "读取 payload.bin") {
		t.Fatalf("unexpected missing message: %q", ae3.UserMessage)
	}
}
