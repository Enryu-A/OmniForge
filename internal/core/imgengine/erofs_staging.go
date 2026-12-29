package imgengine

import (
	"context"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"

	"omniforge/internal/core/apperr"
)

// erofsRenameDirFn is overridable in tests to deterministically simulate cross-volume Rename failures.
var erofsRenameDirFn = os.Rename

func isSymlinkOrJunction(path string) bool {
	fi, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeSymlink != 0
}

// createSafeErofsStagingDir creates a randomized, non-symlink staging directory for extract.erofs.
// When targetParent is >80 chars (risking Windows MAX_PATH failures under LongPathsEnabled=0),
// it allocates a unique randomized directory directly under the same volume root (never a fixed
// hijackable directory name), falling back to os.TempDir() if the volume root is not writable.
func createSafeErofsStagingDir(targetParent string) (string, error) {
	candidates := []string{}
	if len(targetParent) > 80 {
		if vol := filepath.VolumeName(targetParent); vol != "" {
			volRoot := vol + string(filepath.Separator)
			if !isSymlinkOrJunction(volRoot) {
				candidates = append(candidates, volRoot)
			}
		}
		if tmpDir := os.TempDir(); tmpDir != "" && len(tmpDir) < len(targetParent) && !isSymlinkOrJunction(tmpDir) {
			candidates = append(candidates, tmpDir)
		}
	}
	if !isSymlinkOrJunction(targetParent) {
		candidates = append(candidates, targetParent)
	}

	var lastErr error
	for _, parent := range candidates {
		dir, err := os.MkdirTemp(parent, ".of-e*")
		if err != nil {
			lastErr = err
			continue
		}
		if isSymlinkOrJunction(dir) {
			_ = os.Remove(dir)
			lastErr = apperr.New(apperr.CodeInvalidPath, "检测到暂存目录为符号链接或联接点，已拒绝使用。", dir)
			continue
		}
		return dir, nil
	}
	if lastErr == nil {
		lastErr = apperr.New(apperr.CodeInvalidPath, "无可用的安全暂存目录。", targetParent)
	}
	return "", lastErr
}

// erofsRestoreRenameFn is overridable in tests to inject rollback rename failures.
var erofsRestoreRenameFn = os.Rename

func restoreWorkDirBackup(backupDir, workDir string) error {
	if backupDir == "" {
		return nil
	}
	if rmErr := os.RemoveAll(workDir); rmErr != nil && !os.IsNotExist(rmErr) {
		return fmt.Errorf("remove partial workDir %s: %w", workDir, rmErr)
	}
	if rnErr := erofsRestoreRenameFn(backupDir, workDir); rnErr != nil {
		return fmt.Errorf("rename backup %s -> %s: %w", backupDir, workDir, rnErr)
	}
	return nil
}

// publishExtractedTreeSafely moves extractedTree into workDir without ever deleting workDir before
// the new tree is safely in place. If os.Rename fails (e.g. cross-volume staging fallback), it
// copies the full tree without following host symlinks and restores the original workDir on any error.
func publishExtractedTreeSafely(ctx context.Context, extractedTree, workDir string) error {
	if isSymlinkOrJunction(workDir) {
		return apperr.New(apperr.CodeInvalidPath, "目标工作树路径为符号链接或联接点，已拒绝覆盖。", workDir)
	}
	if isSymlinkOrJunction(extractedTree) {
		return apperr.New(apperr.CodeInvalidPath, "暂存解包目录为符号链接或联接点，已拒绝迁移。", extractedTree)
	}

	// Move any pre-existing workDir aside into a randomized backup directory first so workDir
	// is never irreversibly deleted before extractedTree is confirmed in place.
	var backupDir string
	if _, err := os.Lstat(workDir); err == nil {
		bak, mkErr := os.MkdirTemp(filepath.Dir(workDir), ".of-workbak-*")
		if mkErr != nil {
			return mkErr
		}
		_ = os.Remove(bak)
		if mvErr := os.Rename(workDir, bak); mvErr != nil {
			return mvErr
		}
		backupDir = bak
	}

	// Fast path: atomic same-volume rename.
	if err := erofsRenameDirFn(extractedTree, workDir); err == nil {
		if backupDir != "" {
			_ = os.RemoveAll(backupDir)
		}
		return nil
	}

	// Cross-volume fallback: recursively copy without following host symlinks, verifying byte counts.
	if cpErr := copyTreeNoFollow(ctx, extractedTree, workDir); cpErr != nil {
		if rbErr := restoreWorkDirBackup(backupDir, workDir); rbErr != nil {
			return fmt.Errorf("cross-volume copy failed (%w); rollback FAILED (%v) — backup directory remains at %s", cpErr, rbErr, backupDir)
		}
		if backupDir != "" {
			return fmt.Errorf("cross-volume copy failed (original workDir restored): %w", cpErr)
		}
		return fmt.Errorf("cross-volume copy failed: %w", cpErr)
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	return nil
}

func copyTreeNoFollow(ctx context.Context, srcRoot, dstRoot string) error {
	if err := os.MkdirAll(dstRoot, 0o755); err != nil {
		return err
	}
	buf := make([]byte, 256<<10)
	return filepath.WalkDir(srcRoot, func(p string, d iofs.DirEntry, wErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if wErr != nil {
			return wErr
		}
		rel, err := filepath.Rel(srcRoot, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		dst := filepath.Join(dstRoot, rel)
		if d.Type()&os.ModeSymlink != 0 {
			return apperr.New(apperr.CodeInvalidPath, "暂存目录包含未预期的宿主机符号链接，已拒绝跨卷复制。", rel)
		}
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			_ = in.Close()
			return err
		}
		n, cpErr := io.CopyBuffer(out, in, buf)
		clErr := out.Close()
		_ = in.Close()
		if cpErr != nil {
			return cpErr
		}
		if clErr != nil {
			return clErr
		}
		if n != info.Size() {
			return fmt.Errorf("short copy for %s: got %d want %d", rel, n, info.Size())
		}
		return nil
	})
}
