//go:build windows

package erofslab

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func resolveExistingRealPath(p string) (string, error) {
	p16, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(
		p16,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)

	const fileNameNormalized uint32 = 0 // FILE_NAME_NORMALIZED
	buf := make([]uint16, 1024)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized)
	if err != nil {
		return "", err
	}
	if int(n) >= len(buf) {
		buf = make([]uint16, n+1)
		n, err = windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), fileNameNormalized)
		if err != nil {
			return "", err
		}
	}
	res := windows.UTF16ToString(buf[:n])
	res = strings.TrimPrefix(res, `\\?\UNC\`)
	res = strings.TrimPrefix(res, `\\?\`)
	return filepath.Clean(res), nil
}
