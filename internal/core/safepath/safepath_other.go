//go:build !windows

package safepath

import "os"

func isReparseOrSymlink(fi os.FileInfo) bool {
	if fi == nil {
		return false
	}
	return fi.Mode()&os.ModeSymlink != 0
}
