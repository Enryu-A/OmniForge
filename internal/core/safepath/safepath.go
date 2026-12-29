// Package safepath provides symlink- and junction-resistant file and directory creation helpers
// confined to an explicit extraction root directory. Zero GUI/Wails imports.
package safepath

import (
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
)

func resolveRealPathWithAncestors(absPath string) (string, error) {
	if ev, err := filepath.EvalSymlinks(absPath); err == nil && ev != "" {
		return filepath.Clean(ev), nil
	}
	cur := absPath
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(absPath), nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if ev, err := filepath.EvalSymlinks(cur); err == nil && ev != "" {
			res := ev
			for i := len(tail) - 1; i >= 0; i-- {
				res = filepath.Join(res, tail[i])
			}
			return filepath.Clean(res), nil
		}
	}
}

// EnsureSafeTarget verifies that targetPath lies strictly inside rootDir and that neither
// targetPath itself nor any existing parent component between rootDir and targetPath is a
// symlink or Windows NTFS junction escaping rootDir.
func EnsureSafeTarget(rootDir, targetPath string) error {
	absRoot, err := filepath.Abs(filepath.Clean(rootDir))
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析提取根目录路径。", rootDir, err)
	}
	absTarget, err := filepath.Abs(filepath.Clean(targetPath))
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析提取目标路径。", targetPath, err)
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return apperr.New(apperr.CodeInvalidPath, "提取目标路径越出允许的根目录范围。", targetPath)
	}

	// Walk every existing component strictly below absRoot and reject any symlink/junction.
	parts := strings.Split(filepath.ToSlash(rel), "/")
	cur := absRoot
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, lErr := os.Lstat(cur)
		if os.IsNotExist(lErr) {
			break
		}
		if lErr != nil {
			return apperr.Wrap(apperr.CodeInvalidPath, "无法检查目标路径组件安全性。", cur, lErr)
		}
		if isReparseOrSymlink(fi) {
			return apperr.New(apperr.CodeInvalidPath, "目标路径或其父目录存在预存符号链接/联接点，已拒绝写入。", cur)
		}
	}

	// Double-check resolved real path against resolved real root (catches any OS reparse alias).
	realRoot, err := resolveRealPathWithAncestors(absRoot)
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析根目录真实路径。", rootDir, err)
	}
	realTarget, err := resolveRealPathWithAncestors(absTarget)
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析目标真实路径。", targetPath, err)
	}
	realRel, err := filepath.Rel(realRoot, realTarget)
	if err != nil || realRel == "." || !filepath.IsLocal(realRel) {
		return apperr.New(apperr.CodeInvalidPath, "解析符号链接后目标路径逃逸出提取根目录，已拒绝写入。", targetPath)
	}
	return nil
}

// MkdirAllInRoot safely creates dirPath inside rootDir without crossing any pre-existing symlink or junction.
func MkdirAllInRoot(rootDir, dirPath string, perm os.FileMode) error {
	absRoot, err := filepath.Abs(filepath.Clean(rootDir))
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析根目录路径。", rootDir, err)
	}
	absDir, err := filepath.Abs(filepath.Clean(dirPath))
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析目标目录路径。", dirPath, err)
	}
	if strings.EqualFold(absRoot, absDir) {
		return os.MkdirAll(absRoot, perm)
	}
	if err := EnsureSafeTarget(absRoot, absDir); err != nil {
		return err
	}
	rel, err := filepath.Rel(absRoot, absDir)
	if err != nil || !filepath.IsLocal(rel) {
		return apperr.New(apperr.CodeInvalidPath, "目标目录越出提取根目录。", dirPath)
	}
	cur := absRoot
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if fi, lErr := os.Lstat(cur); lErr == nil {
			if isReparseOrSymlink(fi) {
				return apperr.New(apperr.CodeInvalidPath, "父目录存在符号链接/联接点，已拒绝创建目录。", cur)
			}
			if !fi.IsDir() {
				return apperr.New(apperr.CodeInvalidPath, "父路径已被普通文件占用，无法创建目录。", cur)
			}
			continue
		}
		if mkErr := os.Mkdir(cur, perm); mkErr != nil && !os.IsExist(mkErr) {
			return mkErr
		}
	}
	return EnsureSafeTarget(absRoot, absDir)
}

// OpenWriteFileInRoot validates targetPath and all its ancestors within rootDir, safely creates
// missing parent directories, re-validates, and opens targetPath for writing.
func OpenWriteFileInRoot(rootDir, targetPath string, perm os.FileMode) (*os.File, error) {
	if err := EnsureSafeTarget(rootDir, targetPath); err != nil {
		return nil, err
	}
	if err := MkdirAllInRoot(rootDir, filepath.Dir(targetPath), 0o755); err != nil {
		return nil, err
	}
	if err := EnsureSafeTarget(rootDir, targetPath); err != nil {
		return nil, err
	}
	return os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
}

// WriteFileInRoot safely writes data into targetPath within rootDir.
func WriteFileInRoot(rootDir, targetPath string, data []byte, perm os.FileMode) error {
	f, err := OpenWriteFileInRoot(rootDir, targetPath, perm)
	if err != nil {
		return err
	}
	_, wErr := f.Write(data)
	clErr := f.Close()
	if wErr != nil {
		_ = os.Remove(targetPath)
		return wErr
	}
	if clErr != nil {
		_ = os.Remove(targetPath)
		return clErr
	}
	return nil
}
