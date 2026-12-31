package cliutil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const Version = "0.1.0"

var plainNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// Local holds the standard folders and short name of the current device.
type Local struct {
	Home       string
	ConfigHome string
	DataHome   string
	StateHome  string
	Device     string
}

// SystemLocal resolves standard XDG/home directories and short hostname.
func SystemLocal() Local {
	home, _ := os.UserHomeDir()
	if home == "" {
		home = os.Getenv("HOME")
		if home == "" {
			home = os.Getenv("USERPROFILE")
		}
	}
	xdg := func(key, fallback string) string {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
		if home == "" {
			return fallback
		}
		return filepath.Join(home, filepath.FromSlash(fallback))
	}
	return Local{
		Home:       home,
		ConfigHome: xdg("XDG_CONFIG_HOME", ".config"),
		DataHome:   xdg("XDG_DATA_HOME", ".local/share"),
		StateHome:  xdg("XDG_STATE_HOME", ".local/state"),
		Device:     DeviceName(),
	}
}

// Tilde converts paths under Home into ~/... using forward slashes.
func (l Local) Tilde(p string) string {
	norm := filepath.ToSlash(p)
	normHome := filepath.ToSlash(l.Home)
	if normHome != "" {
		normHome = strings.TrimSuffix(normHome, "/")
		if strings.HasPrefix(norm, normHome+"/") {
			return "~/" + strings.TrimPrefix(norm, normHome+"/")
		}
		if norm == normHome {
			return "~"
		}
	}
	if len(norm) > 1 && strings.HasSuffix(norm, "/") {
		return strings.TrimSuffix(norm, "/")
	}
	return norm
}

// Expand expands ~/... against Home.
func (l Local) Expand(p string) string {
	if p == "~" && l.Home != "" {
		return l.Home
	}
	if strings.HasPrefix(p, "~/") && l.Home != "" {
		return filepath.Join(l.Home, filepath.FromSlash(strings.TrimPrefix(p, "~/")))
	}
	return filepath.FromSlash(p)
}

// DeviceName returns this device's short hostname (LocalHostName on macOS).
func DeviceName() string {
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("scutil", "--get", "LocalHostName").Output(); err == nil {
			if s := strings.TrimSpace(string(out)); s != "" {
				return s
			}
		}
	} else if runtime.GOOS != "windows" {
		if out, err := exec.Command("hostname", "-s").Output(); err == nil {
			if s := strings.TrimSpace(string(out)); s != "" {
				return s
			}
		}
	}
	h, _ := os.Hostname()
	if i := strings.IndexByte(h, '.'); i > 0 {
		h = h[:i]
	}
	if h == "" {
		return "local"
	}
	return h
}

// PlainName validates a skill, hook, or agent identifier.
func PlainName(name string) bool {
	return name != "" && len(name) <= 64 && !strings.HasPrefix(name, ".") && plainNameRe.MatchString(name)
}

// HomeFolder validates a home-relative folder without traversal.
func HomeFolder(p string) bool {
	if !strings.HasPrefix(p, "~/") || strings.Contains(p, "\n") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

// CivilDate returns today's UTC date as YYYY-MM-DD.
func CivilDate(t time.Time) string {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	return t.UTC().Format("2006-01-02")
}

// ShellQuote quotes one word for POSIX sh.
func ShellQuote(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// ShellPath quotes ~/x so only $HOME expands in POSIX sh.
func ShellPath(p string) string {
	if strings.HasPrefix(p, "~/") {
		return `"$HOME"/` + ShellQuote(strings.TrimPrefix(p, "~/"))
	}
	return ShellQuote(p)
}

// WriteAtomically writes text to path via a temp file in the same directory.
func WriteAtomically(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp-%d", path, os.Getpid())
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ShellResult is the result of running a shell command.
type ShellResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

// RunShell executes a POSIX sh script (or returns exit 127 on Windows if sh is absent).
func RunShell(ctx context.Context, script, workDir, home string, timeout time.Duration) ShellResult {
	if timeout <= 0 {
		timeout = time.Minute
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, "sh", "-c", script)
	if workDir != "" {
		cmd.Dir = workDir
	}
	if home != "" {
		env := append([]string{}, os.Environ()...)
		env = append(env, "HOME="+home)
		cmd.Env = env
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if cctx.Err() != nil {
		code = 124
	} else if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = 127
		}
	}
	return ShellResult{ExitCode: code, Stdout: outBuf.String(), Stderr: errBuf.String()}
}

// UniqueBackupPath returns dst, or dst-2, dst-3, ... if dst already exists.
func UniqueBackupPath(dst string) string {
	if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
		return dst
	}
	for n := 2; ; n++ {
		cand := fmt.Sprintf("%s-%d", dst, n)
		if _, err := os.Lstat(cand); errors.Is(err, os.ErrNotExist) {
			return cand
		}
	}
}
