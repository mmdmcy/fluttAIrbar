//go:build !windows

package cliutil

import (
	"os"
	"path/filepath"
)

// CreateLink creates a symlink at link pointing to target (dir or file).
func CreateLink(link, target string, isDir bool) error {
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	return os.Symlink(target, link)
}

// ReadLinkTarget returns the resolved target of a symlink (or its written target if dangling).
func ReadLinkTarget(linkPath string) (rawTarget, resolvedTarget string, isLink bool) {
	info, err := os.Lstat(linkPath)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return "", "", false
	}
	target, err := os.Readlink(linkPath)
	if err != nil {
		return "", "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(linkPath), target)
	}
	rawTarget = filepath.Clean(target)
	resolvedTarget = rawTarget
	if eval, err := filepath.EvalSymlinks(linkPath); err == nil {
		resolvedTarget = filepath.Clean(eval)
	} else {
		parent := filepath.Dir(rawTarget)
		if evalParent, perr := filepath.EvalSymlinks(parent); perr == nil {
			resolvedTarget = filepath.Join(evalParent, filepath.Base(rawTarget))
		}
	}
	return rawTarget, resolvedTarget, true
}
