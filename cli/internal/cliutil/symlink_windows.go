//go:build windows

package cliutil

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CreateLink creates a directory junction (no admin needed) or symlink/copy on Windows.
func CreateLink(link, target string, isDir bool) error {
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	if err := os.Symlink(target, link); err == nil {
		return nil
	}
	if isDir {
		cmd := exec.Command("cmd", "/c", "mklink", "/J", link, target)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("mklink /J %s -> %s: %v (%s)", link, target, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	// Fallback for files when Developer Mode symlinks are disallowed: hardlink if same volume.
	if err := os.Link(target, link); err == nil {
		return nil
	}
	return os.Symlink(target, link)
}

// ReadLinkTarget returns the target of a symlink or NTFS junction on Windows.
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
	}
	return rawTarget, resolvedTarget, true
}
