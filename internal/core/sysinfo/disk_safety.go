package sysinfo

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"omniforge/internal/core/apperr"
)

// FormatBytesHuman renders byte counts in human-readable GiB / MiB / KiB units.
func FormatBytesHuman(b uint64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case b >= gib:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

// CheckRequiredDiskSpace checks available space on the volume containing targetDir.
// When free space is below requiredBytes, it aborts early with OF-1007 (CodeInsufficientSpace)
// and reports the required size, available size, and approximate shortfall.
func CheckRequiredDiskSpace(targetDir string, requiredBytes uint64, operationLabel string) error {
	if requiredBytes == 0 || strings.TrimSpace(targetDir) == "" {
		return nil
	}
	ds, err := QueryDiskSpace(targetDir)
	if err != nil {
		return nil // Do not block if volume query fails on exotic mounts
	}
	if ds.FreeBytes < requiredBytes {
		deficit := requiredBytes - ds.FreeBytes
		op := strings.TrimSpace(operationLabel)
		if op == "" {
			op = "当前操作"
		}
		return apperr.New(
			apperr.CodeInsufficientSpace,
			fmt.Sprintf(
				"目标磁盘剩余空间不足，无法执行「%s」：预计需要 %s，当前可用 %s，大约还差 %s，请清理空间或更换输出目录后重试。",
				op,
				FormatBytesHuman(requiredBytes),
				FormatBytesHuman(ds.FreeBytes),
				FormatBytesHuman(deficit),
			),
			fmt.Sprintf("op=%q target=%s required=%d free=%d deficit=%d", op, targetDir, requiredBytes, ds.FreeBytes, deficit),
		)
	}
	return nil
}

// ReserveUniqueDir atomically reserves and creates an exclusive directory at desiredPath
// (or desiredPath-2, -3, ... on collision) using kernel-atomic os.Mkdir, eliminating TOCTOU races.
func ReserveUniqueDir(desiredPath string) (string, bool, error) {
	cleaned := filepath.Clean(strings.TrimSpace(desiredPath))
	if cleaned == "" || cleaned == "." {
		return "", false, apperr.New(apperr.CodeInvalidPath, "输出目录路径不能为空。", desiredPath)
	}
	parent := filepath.Dir(cleaned)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", false, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建父级输出目录。", parent, err)
	}
	if err := os.Mkdir(cleaned, 0o755); err == nil {
		return cleaned, false, nil
	} else if !os.IsExist(err) {
		return "", false, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建目标输出目录。", cleaned, err)
	}

	base := filepath.Base(cleaned)
	for i := 2; i <= 10000; i++ {
		candidate := filepath.Join(parent, fmt.Sprintf("%s-%d", base, i))
		if err := os.Mkdir(candidate, 0o755); err == nil {
			return candidate, true, nil
		} else if !os.IsExist(err) {
			return "", false, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建唯一输出目录。", candidate, err)
		}
	}
	return "", false, apperr.New(apperr.CodeStateSaveFailed, "目标目录同名文件夹过多，无法自动分配新目录名，请手动清理或更换目录。", cleaned)
}

// ReserveUniqueFile atomically reserves and opens a new exclusive file at desiredPath
// (or desiredPath-2, -3, ... before the extension on collision) using O_CREATE|O_EXCL,
// eliminating Lstat-then-create TOCTOU races. Caller owns and must close the returned *os.File.
func ReserveUniqueFile(desiredPath string, perm os.FileMode) (*os.File, string, bool, error) {
	cleaned := filepath.Clean(strings.TrimSpace(desiredPath))
	if cleaned == "" || cleaned == "." {
		return nil, "", false, apperr.New(apperr.CodeInvalidPath, "输出文件路径不能为空。", desiredPath)
	}
	dir := filepath.Dir(cleaned)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", false, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建父级输出目录。", dir, err)
	}
	if f, err := os.OpenFile(cleaned, os.O_CREATE|os.O_EXCL|os.O_RDWR, perm); err == nil {
		return f, cleaned, false, nil
	} else if !os.IsExist(err) {
		return nil, "", false, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建目标输出文件。", cleaned, err)
	}

	stem, ext := splitCompoundExt(filepath.Base(cleaned))
	for i := 2; i <= 10000; i++ {
		candidate := filepath.Join(dir, fmt.Sprintf("%s-%d%s", stem, i, ext))
		if f, err := os.OpenFile(candidate, os.O_CREATE|os.O_EXCL|os.O_RDWR, perm); err == nil {
			return f, candidate, true, nil
		} else if !os.IsExist(err) {
			return nil, "", false, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建唯一输出文件。", candidate, err)
		}
	}
	return nil, "", false, apperr.New(apperr.CodeStateSaveFailed, "目标目录同名成品过多，无法自动分配新文件名，请手动清理或更换目录。", cleaned)
}

func splitCompoundExt(base string) (stem, ext string) {
	lower := strings.ToLower(base)
	for _, compound := range []string{".tar.gz", ".tar.md5", ".tar.xz", ".tar.bz2", ".new.dat.br", ".new.dat"} {
		if strings.HasSuffix(lower, compound) && len(base) > len(compound) {
			cut := len(base) - len(compound)
			return base[:cut], base[cut:]
		}
	}
	e := filepath.Ext(base)
	if e != "" && len(e) < len(base) {
		return base[:len(base)-len(e)], e
	}
	return base, ""
}

// FormatSourceIOError converts a low-level source file read/open failure into a clear user-facing
// apperr that explicitly states WHICH file failed and at WHICH stage (including locked-file and
// disconnected removable-drive diagnostics).
func FormatSourceIOError(stage, filePath string, err error) error {
	if err == nil {
		return nil
	}
	var existing *apperr.Error
	if errors.As(err, &existing) {
		return existing
	}

	st := strings.TrimSpace(stage)
	if st == "" {
		st = "读取源文件"
	}
	target := strings.TrimSpace(filePath)
	if target == "" {
		target = "未知文件"
	}

	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch uintptr(errno) {
		case 32, 33: // ERROR_SHARING_VIOLATION, ERROR_LOCK_VIOLATION
			return apperr.Wrap(
				apperr.CodeFileNotFound,
				fmt.Sprintf("在「%s」阶段无法读取源文件 %s：文件正被其他程序占用，请关闭占用程序后重试。", st, target),
				fmt.Sprintf("stage=%s file=%s errno=%d", st, target, errno),
				err,
			)
		case 20, 21, 31, 55, 433, 1167: // BAD_UNIT, NOT_READY, GEN_FAILURE, DEV_NOT_EXIST, NO_SUCH_DEVICE, DEVICE_NOT_CONNECTED
			return apperr.Wrap(
				apperr.CodeFileNotFound,
				fmt.Sprintf("在「%s」阶段读取源文件 %s 失败：所在磁盘或移动存储设备可能已断开/被拔出，请重新连接后重试。", st, target),
				fmt.Sprintf("stage=%s file=%s errno=%d", st, target, errno),
				err,
			)
		}
	}

	if os.IsNotExist(err) {
		return apperr.Wrap(
			apperr.CodeFileNotFound,
			fmt.Sprintf("在「%s」阶段找不到源文件 %s：文件可能已被移动、删除或所在移动硬盘已拔出。", st, target),
			fmt.Sprintf("stage=%s file=%s", st, target),
			err,
		)
	}
	if os.IsPermission(err) {
		return apperr.Wrap(
			apperr.CodeFileNotFound,
			fmt.Sprintf("在「%s」阶段无权限访问源文件 %s：文件可能被系统/杀软锁定或权限不足。", st, target),
			fmt.Sprintf("stage=%s file=%s", st, target),
			err,
		)
	}
	return apperr.Wrap(
		apperr.CodeCorruptedInput,
		fmt.Sprintf("在「%s」阶段读取源文件 %s 时发生 I/O 错误（可能文件被占用、损坏或移动存储中断）。", st, target),
		fmt.Sprintf("stage=%s file=%s", st, target),
		err,
	)
}
