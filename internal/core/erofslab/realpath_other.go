//go:build !windows

package erofslab

import "path/filepath"

func resolveExistingRealPath(p string) (string, error) {
	return filepath.EvalSymlinks(p)
}
