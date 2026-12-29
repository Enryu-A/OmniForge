//go:build windows

package safepath

import (
	"os"
	"syscall"
)

func isReparseOrSymlink(fi os.FileInfo) bool {
	if fi == nil {
		return false
	}
	if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return true
	}
	if wad, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && wad != nil {
		if wad.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return true
		}
	}
	return false
}
