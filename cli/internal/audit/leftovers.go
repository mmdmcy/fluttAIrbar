package audit

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// LeftoverItem describes a residual artifact or preserved history entry.
// It never contains file contents, credential values, cookies, or absolute home paths.
type LeftoverItem struct {
	Tool     string `json:"tool"`
	Kind     string `json:"kind"`     // "path" | "keychain"
	Category string `json:"category"` // "leftover" | "history"
	Location string `json:"location"` // home/env-relative path or allowlisted keychain label
	Type     string `json:"type"`     // "dir" | "file" | "symlink" | "keychain-label"
	Size     int64  `json:"size"`     // bytes for regular files; 0 otherwise
}

// LeftoverReport summarizes read-only leftover residue and preserved history.
type LeftoverReport struct {
	Status        string         `json:"status"`   // "ok" | "unavailable"
	Keychain      string         `json:"keychain"` // "ok" | "unavailable" | "skipped" | "not-applicable"
	LeftoverCount int            `json:"leftoverCount"`
	HistoryCount  int            `json:"historyCount"`
	Items         []LeftoverItem `json:"items"`
}

type leftoverEnv struct {
	goos           string
	env            map[string]string
	keychainLabels func() ([]string, bool)
	// sysRoot prefixes absolute system probes (/Applications, /usr/bin, /opt, etc.)
	// so tests stay isolated from the host machine. Empty means real root.
	sysRoot string
}

type leftoverRule struct {
	tool                string
	category            string // "leftover" | "history"
	base                string // "home" | "appdata" | "localappdata"
	rel                 string // slash-separated path relative to base
	isGlob              bool
	onlyWhenUninstalled []string
}

type keychainRule struct {
	tool                string
	label               string
	onlyWhenUninstalled []string
}

var darwinKeychainRules = []keychainRule{
	{tool: "claude", label: "Claude Code-credentials", onlyWhenUninstalled: []string{"claude"}},
	{tool: "claude-desktop", label: "Claude Safe Storage", onlyWhenUninstalled: []string{"claude-desktop"}},
	{tool: "claude-desktop", label: "Claude Key", onlyWhenUninstalled: []string{"claude-desktop"}},
	{tool: "codex-desktop", label: "Codex Safe Storage", onlyWhenUninstalled: []string{"codex-desktop"}},
}

var sharedClaudeHistoryRules = []leftoverRule{
	{tool: "claude", category: "history", base: "home", rel: ".claude/projects"},
	{tool: "claude", category: "history", base: "home", rel: ".claude/history.jsonl"},
}

var sharedClaudeCodeRules = []leftoverRule{
	{tool: "claude", category: "leftover", base: "home", rel: ".local/share/claude", onlyWhenUninstalled: []string{"claude"}},
	{tool: "claude", category: "leftover", base: "home", rel: ".cache/claude", onlyWhenUninstalled: []string{"claude"}},
	{tool: "claude", category: "leftover", base: "home", rel: ".cache/claude-cli-nodejs", onlyWhenUninstalled: []string{"claude"}},
	{tool: "claude", category: "leftover", base: "home", rel: ".local/state/claude", onlyWhenUninstalled: []string{"claude"}},
	{tool: "claude", category: "leftover", base: "home", rel: ".claude/.credentials.json", onlyWhenUninstalled: []string{"claude"}},
	{tool: "claude", category: "leftover", base: "home", rel: ".claude.json", onlyWhenUninstalled: []string{"claude"}},
	{tool: "claude", category: "leftover", base: "home", rel: ".claude.json.bak-*", isGlob: true, onlyWhenUninstalled: []string{"claude"}},
	{tool: "claude", category: "leftover", base: "home", rel: ".claude/telemetry", onlyWhenUninstalled: []string{"claude"}},
	{tool: "claude", category: "leftover", base: "home", rel: ".claude/cache", onlyWhenUninstalled: []string{"claude"}},
}

var linuxLeftoverRules = append(append([]leftoverRule{
	{tool: "claude-desktop", category: "leftover", base: "home", rel: ".config/Claude", onlyWhenUninstalled: []string{"claude-desktop"}},
	{tool: "chatgpt-desktop", category: "leftover", base: "home", rel: ".config/ChatGPT", onlyWhenUninstalled: []string{"chatgpt-desktop"}},
	{tool: "chatgpt-desktop", category: "leftover", base: "home", rel: ".local/share/ChatGPT", onlyWhenUninstalled: []string{"chatgpt-desktop"}},
	{tool: "chatgpt-desktop", category: "leftover", base: "home", rel: ".cache/ChatGPT", onlyWhenUninstalled: []string{"chatgpt-desktop"}},
	// Uppercase desktop dirs only; ~/.config/cursor is used by cursor-agent CLI.
	{tool: "cursor-desktop", category: "leftover", base: "home", rel: ".config/Cursor", onlyWhenUninstalled: []string{"cursor-desktop"}},
	{tool: "cursor-desktop", category: "leftover", base: "home", rel: ".local/share/Cursor", onlyWhenUninstalled: []string{"cursor-desktop"}},
	{tool: "cursor-desktop", category: "leftover", base: "home", rel: ".cache/Cursor", onlyWhenUninstalled: []string{"cursor-desktop"}},
	{tool: "windsurf", category: "leftover", base: "home", rel: ".config/Windsurf", onlyWhenUninstalled: []string{"windsurf"}},
	{tool: "windsurf", category: "leftover", base: "home", rel: ".local/share/Windsurf", onlyWhenUninstalled: []string{"windsurf"}},
	{tool: "windsurf", category: "leftover", base: "home", rel: ".cache/Windsurf", onlyWhenUninstalled: []string{"windsurf"}},
}, sharedClaudeCodeRules...), sharedClaudeHistoryRules...)

var darwinLeftoverRules = append(append([]leftoverRule{
	// Claude Desktop / URL handler.
	{tool: "claude", category: "leftover", base: "home", rel: "Applications/Claude Code URL Handler.app", onlyWhenUninstalled: []string{"claude", "claude-desktop"}},
	{tool: "claude-desktop", category: "leftover", base: "home", rel: "Library/Application Support/Claude", onlyWhenUninstalled: []string{"claude-desktop"}},
	{tool: "claude-desktop", category: "leftover", base: "home", rel: "Library/HTTPStorages/com.anthropic.claudefordesktop", onlyWhenUninstalled: []string{"claude-desktop"}},
	{tool: "claude-desktop", category: "leftover", base: "home", rel: "Library/Caches/com.anthropic*", isGlob: true, onlyWhenUninstalled: []string{"claude-desktop"}},
	{tool: "claude-desktop", category: "leftover", base: "home", rel: "Library/Preferences/com.anthropic*", isGlob: true, onlyWhenUninstalled: []string{"claude-desktop"}},
	{tool: "claude-desktop", category: "leftover", base: "home", rel: "Library/Logs/Claude", onlyWhenUninstalled: []string{"claude-desktop"}},
	// ChatGPT Desktop (never flags active Codex CLI ~/.codex or ~/.local/bin/codex).
	{tool: "chatgpt-desktop", category: "leftover", base: "home", rel: "Library/Application Support/com.openai.chat", onlyWhenUninstalled: []string{"chatgpt-desktop"}},
	{tool: "chatgpt-desktop", category: "leftover", base: "home", rel: "Library/Caches/ChatGPTHelper", onlyWhenUninstalled: []string{"chatgpt-desktop"}},
	{tool: "chatgpt-desktop", category: "leftover", base: "home", rel: "Library/HTTPStorages/ChatGPTHelper.binarycookies", onlyWhenUninstalled: []string{"chatgpt-desktop"}},
	{tool: "chatgpt-desktop", category: "leftover", base: "home", rel: "Library/HTTPStorages/com.openai.chat*", isGlob: true, onlyWhenUninstalled: []string{"chatgpt-desktop"}},
	{tool: "chatgpt-desktop", category: "leftover", base: "home", rel: "Library/WebKit/com.openai.chat", onlyWhenUninstalled: []string{"chatgpt-desktop"}},
	{tool: "chatgpt-desktop", category: "leftover", base: "home", rel: "Library/HTTPStorages/com.openai.sky.CUAService*", isGlob: true, onlyWhenUninstalled: []string{"chatgpt-desktop"}},
	{tool: "chatgpt-desktop", category: "leftover", base: "home", rel: "Library/Group Containers/2DC432GLL2.com.openai.sky.CUAService", onlyWhenUninstalled: []string{"chatgpt-desktop"}},
	{tool: "chatgpt-desktop", category: "leftover", base: "home", rel: "Library/Application Scripts/2DC432GLL2.com.openai.sky.CUAService", onlyWhenUninstalled: []string{"chatgpt-desktop"}},
	// Codex Desktop app residue (never flags active Codex CLI ~/.codex or ~/.local/bin/codex).
	{tool: "codex-desktop", category: "leftover", base: "home", rel: "Library/Logs/com.openai.codex", onlyWhenUninstalled: []string{"codex-desktop"}},
	{tool: "codex-desktop", category: "leftover", base: "home", rel: "Library/HTTPStorages/com.openai.codex*", isGlob: true, onlyWhenUninstalled: []string{"codex-desktop"}},
	{tool: "codex-desktop", category: "leftover", base: "home", rel: "Library/Group Containers/2DC432GLL2.com.openai.codex.notifications", onlyWhenUninstalled: []string{"codex-desktop"}},
}, sharedClaudeCodeRules...), sharedClaudeHistoryRules...)

var windowsLeftoverRules = []leftoverRule{
	{tool: "claude-desktop", category: "leftover", base: "appdata", rel: "Claude", onlyWhenUninstalled: []string{"claude-desktop"}},
	{tool: "claude-desktop", category: "leftover", base: "localappdata", rel: "AnthropicClaude", onlyWhenUninstalled: []string{"claude-desktop"}},
}

// Match only metadata attribute lines; secret values are never read or emitted.
var keychainLabelAttrRe = regexp.MustCompile(`^\s*(?:0x00000007|"svce"|"labl")\s*<blob>="([^"]*)"`)

func sysPath(sysRoot, absPath string) string {
	if sysRoot == "" {
		return absPath
	}
	return filepath.Join(sysRoot, filepath.FromSlash(strings.TrimPrefix(absPath, "/")))
}

func pathExistsAny(paths ...string) bool {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func findCommandInEnv(env map[string]string, goos string, names ...string) bool {
	sep := ":"
	if goos == "windows" {
		sep = ";"
	}
	for _, dir := range strings.Split(env["PATH"], sep) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		for _, name := range names {
			info, err := os.Stat(filepath.Join(dir, name))
			if err == nil && !info.IsDir() {
				return true
			}
		}
	}
	return false
}

func homeDir(env map[string]string, goos string) string {
	if goos == "windows" {
		if h := env["USERPROFILE"]; h != "" && filepath.IsAbs(h) {
			return h
		}
	}
	if h := env["HOME"]; h != "" && filepath.IsAbs(h) {
		return h
	}
	return ""
}

func detectInstalledTools(le leftoverEnv, home string) map[string]bool {
	installed := make(map[string]bool)
	env := le.env
	root := le.sysRoot

	switch le.goos {
	case "darwin":
		installed["claude"] = findCommandInEnv(env, le.goos, "claude") ||
			(home != "" && pathExistsAny(filepath.Join(home, ".local", "bin", "claude"))) ||
			pathExistsAny(sysPath(root, "/opt/homebrew/bin/claude"), sysPath(root, "/usr/local/bin/claude"))
		installed["claude-desktop"] = pathExistsAny(
			sysPath(root, "/Applications/Claude.app"),
		) || (home != "" && pathExistsAny(filepath.Join(home, "Applications", "Claude.app")))
		installed["chatgpt-desktop"] = pathExistsAny(
			sysPath(root, "/Applications/ChatGPT.app"),
		) || (home != "" && pathExistsAny(filepath.Join(home, "Applications", "ChatGPT.app")))
		installed["codex-desktop"] = pathExistsAny(
			sysPath(root, "/Applications/Codex.app"),
		) || (home != "" && pathExistsAny(filepath.Join(home, "Applications", "Codex.app")))

	case "windows":
		localApp := env["LOCALAPPDATA"]
		progFiles := env["ProgramFiles"]
		var candidates []string
		if localApp != "" && filepath.IsAbs(localApp) {
			candidates = append(candidates,
				filepath.Join(localApp, "AnthropicClaude", "claude.exe"),
				filepath.Join(localApp, "Programs", "Claude", "Claude.exe"),
			)
		}
		if progFiles != "" && filepath.IsAbs(progFiles) {
			candidates = append(candidates, filepath.Join(progFiles, "Claude", "Claude.exe"))
		}
		installed["claude-desktop"] = findCommandInEnv(env, le.goos, "claude-desktop.exe", "Claude.exe", "claude-desktop") ||
			pathExistsAny(candidates...)

	default: // linux and other unix
		dataHome := env["XDG_DATA_HOME"]
		if dataHome == "" && home != "" {
			dataHome = filepath.Join(home, ".local", "share")
		}
		localApp := func(rel string) string {
			if dataHome == "" || !filepath.IsAbs(dataHome) {
				return ""
			}
			return filepath.Join(dataHome, filepath.FromSlash(rel))
		}
		installed["claude"] = findCommandInEnv(env, le.goos, "claude") ||
			(home != "" && pathExistsAny(filepath.Join(home, ".local", "bin", "claude")))
		installed["claude-desktop"] = findCommandInEnv(env, le.goos, "claude-desktop") ||
			pathExistsAny(
				sysPath(root, "/usr/bin/claude-desktop"),
				sysPath(root, "/usr/lib/claude-desktop"),
				sysPath(root, "/opt/Claude"),
				localApp("applications/claude-desktop.desktop"),
			)
		installed["chatgpt-desktop"] = findCommandInEnv(env, le.goos, "chatgpt", "ChatGPT") ||
			pathExistsAny(
				sysPath(root, "/usr/bin/chatgpt"),
				sysPath(root, "/usr/share/chatgpt"),
				sysPath(root, "/opt/ChatGPT"),
				localApp("applications/chatgpt.desktop"),
			)
		installed["cursor-desktop"] = findCommandInEnv(env, le.goos, "cursor") ||
			pathExistsAny(
				sysPath(root, "/usr/bin/cursor"),
				sysPath(root, "/usr/share/cursor"),
				sysPath(root, "/opt/Cursor"),
				sysPath(root, "/usr/share/applications/cursor.desktop"),
				localApp("applications/cursor.desktop"),
			)
		installed["windsurf"] = findCommandInEnv(env, le.goos, "windsurf") ||
			pathExistsAny(
				sysPath(root, "/usr/bin/windsurf"),
				sysPath(root, "/usr/share/windsurf"),
				sysPath(root, "/opt/Windsurf"),
				sysPath(root, "/usr/share/applications/windsurf.desktop"),
				localApp("applications/windsurf.desktop"),
			)
	}
	return installed
}

func ruleBase(env map[string]string, home, base string) (dir, prefix string, ok bool) {
	switch base {
	case "home":
		if home == "" || !filepath.IsAbs(home) {
			return "", "", false
		}
		return home, "~/", true
	case "appdata":
		v := env["APPDATA"]
		if v == "" || !filepath.IsAbs(v) {
			return "", "", false
		}
		return v, `%APPDATA%\`, true
	case "localappdata":
		v := env["LOCALAPPDATA"]
		if v == "" || !filepath.IsAbs(v) {
			return "", "", false
		}
		return v, `%LOCALAPPDATA%\`, true
	default:
		return "", "", false
	}
}

func displayLocation(baseDir, prefix, fullPath string) string {
	rel, err := filepath.Rel(baseDir, fullPath)
	if err != nil {
		return prefix
	}
	if strings.HasPrefix(prefix, "%") {
		return prefix + strings.ReplaceAll(filepath.ToSlash(rel), "/", `\`)
	}
	return prefix + filepath.ToSlash(rel)
}

func lstatItemTypeSize(path string) (itemType string, size int64, ok bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", 0, false
	}
	mode := info.Mode()
	switch {
	case mode&os.ModeSymlink != 0:
		return "symlink", 0, true
	case mode.IsDir():
		return "dir", 0, true
	case mode.IsRegular():
		return "file", info.Size(), true
	default:
		return "file", 0, true
	}
}

func anyInstalled(installed map[string]bool, ids []string) bool {
	for _, id := range ids {
		if installed[id] {
			return true
		}
	}
	return false
}

// parseKeychainLabels extracts only exact allowlisted label/service strings from
// `security dump-keychain` metadata output (never called with `-d`).
func parseKeychainLabels(raw string, allow []string) []string {
	allowSet := make(map[string]bool, len(allow))
	for _, l := range allow {
		allowSet[l] = true
	}
	found := make(map[string]bool)
	for _, line := range splitLines(raw) {
		m := keychainLabelAttrRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if allowSet[m[1]] {
			found[m[1]] = true
		}
	}
	out := make([]string, 0, len(found))
	for l := range found {
		out = append(out, l)
	}
	sort.Strings(out)
	return out
}

func allDarwinKeychainLabels() []string {
	seen := make(map[string]bool, len(darwinKeychainRules))
	var out []string
	for _, r := range darwinKeychainRules {
		if !seen[r.label] {
			seen[r.label] = true
			out = append(out, r.label)
		}
	}
	return out
}

func macOSKeychainLabels() ([]string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Deliberately omit -d so secrets are never decrypted or printed.
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "dump-keychain")
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	if err := cmd.Run(); err != nil {
		return nil, false
	}
	return parseKeychainLabels(outBuf.String(), allDarwinKeychainLabels()), true
}

func scanLeftovers(le leftoverEnv) LeftoverReport {
	report := LeftoverReport{
		Status:   "ok",
		Keychain: "not-applicable",
		Items:    []LeftoverItem{},
	}
	home := homeDir(le.env, le.goos)
	if home == "" && le.goos != "windows" {
		report.Status = "unavailable"
		return report
	}
	var rules []leftoverRule
	switch le.goos {
	case "darwin":
		rules = darwinLeftoverRules
		report.Keychain = "skipped"
	case "windows":
		rules = windowsLeftoverRules
	default:
		rules = linuxLeftoverRules
	}

	installed := detectInstalledTools(le, home)
	seen := make(map[string]bool)
	addItem := func(item LeftoverItem) {
		key := item.Category + "\x00" + item.Tool + "\x00" + item.Kind + "\x00" + item.Location
		if seen[key] {
			return
		}
		seen[key] = true
		report.Items = append(report.Items, item)
		if item.Category == "history" {
			report.HistoryCount++
		} else {
			report.LeftoverCount++
		}
	}

	for _, rule := range rules {
		if len(rule.onlyWhenUninstalled) > 0 && anyInstalled(installed, rule.onlyWhenUninstalled) {
			continue
		}
		baseDir, prefix, ok := ruleBase(le.env, home, rule.base)
		if !ok {
			continue
		}
		target := filepath.Join(baseDir, filepath.FromSlash(rule.rel))
		var matches []string
		if rule.isGlob {
			m, err := filepath.Glob(target)
			if err != nil {
				continue
			}
			sort.Strings(m)
			matches = m
		} else {
			matches = []string{target}
		}
		for _, match := range matches {
			itemType, size, exists := lstatItemTypeSize(match)
			if !exists {
				continue
			}
			addItem(LeftoverItem{
				Tool:     rule.tool,
				Kind:     "path",
				Category: rule.category,
				Location: displayLocation(baseDir, prefix, match),
				Type:     itemType,
				Size:     size,
			})
		}
	}

	if le.goos == "darwin" && le.keychainLabels != nil {
		labels, ok := le.keychainLabels()
		if !ok {
			report.Keychain = "unavailable"
		} else {
			report.Keychain = "ok"
			present := make(map[string]bool, len(labels))
			for _, l := range labels {
				present[l] = true
			}
			for _, kr := range darwinKeychainRules {
				if anyInstalled(installed, kr.onlyWhenUninstalled) {
					continue
				}
				if present[kr.label] {
					addItem(LeftoverItem{
						Tool:     kr.tool,
						Kind:     "keychain",
						Category: "leftover",
						Location: kr.label,
						Type:     "keychain-label",
					})
				}
			}
		}
	}

	sort.Slice(report.Items, func(i, j int) bool {
		a, b := report.Items[i], report.Items[j]
		if a.Category != b.Category {
			// "leftover" before "history"
			return a.Category == "leftover"
		}
		if a.Tool != b.Tool {
			return a.Tool < b.Tool
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Location < b.Location
	})
	return report
}

func formatBytes(n int64) string {
	switch {
	case n >= 1024*1024:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	case n >= 1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%d B", n)
	}
}
