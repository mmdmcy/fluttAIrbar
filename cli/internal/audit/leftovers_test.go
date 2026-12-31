package audit

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mustMkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, p, content string) {
	t.Helper()
	mustMkdir(t, filepath.Dir(p))
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestScanLeftoversLinuxUninstalledAndHistory(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	sys := filepath.Join(root, "sys")
	bin := filepath.Join(root, "bin")
	mustMkdir(t, home)
	mustMkdir(t, sys)
	mustMkdir(t, bin)

	// Claude Desktop + Claude Code leftovers.
	mustMkdir(t, filepath.Join(home, ".config", "Claude"))
	mustMkdir(t, filepath.Join(home, ".local", "share", "claude"))
	mustMkdir(t, filepath.Join(home, ".cache", "claude"))
	mustMkdir(t, filepath.Join(home, ".cache", "claude-cli-nodejs"))
	mustMkdir(t, filepath.Join(home, ".local", "state", "claude"))
	mustWrite(t, filepath.Join(home, ".claude", ".credentials.json"), `{"secret":"do-not-read"}`)
	mustWrite(t, filepath.Join(home, ".claude.json"), `{"token":"do-not-read"}`)
	mustWrite(t, filepath.Join(home, ".claude.json.bak-12345"), `{}`)
	mustMkdir(t, filepath.Join(home, ".claude", "telemetry"))
	mustMkdir(t, filepath.Join(home, ".claude", "cache"))
	// Preserved history.
	mustMkdir(t, filepath.Join(home, ".claude", "projects"))
	mustWrite(t, filepath.Join(home, ".claude", "history.jsonl"), `{"prompt":"hello"}`+"\n")
	// ChatGPT Desktop, Cursor Desktop (uppercase), Windsurf leftovers.
	mustMkdir(t, filepath.Join(home, ".config", "ChatGPT"))
	mustMkdir(t, filepath.Join(home, ".config", "Cursor"))
	mustMkdir(t, filepath.Join(home, ".config", "Windsurf"))
	// Lowercase cursor config (used by cursor-agent) and active Codex must NOT be flagged.
	mustWrite(t, filepath.Join(home, ".config", "cursor", "auth.json"), `{}`)
	mustMkdir(t, filepath.Join(home, ".codex"))

	// Symlink entry should be reported as symlink without following or leaking target.
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(root, "nonexistent"), filepath.Join(home, ".cache", "ChatGPT")); err != nil {
			t.Fatal(err)
		}
	}

	report := scanLeftovers(leftoverEnv{
		goos:    "linux",
		env:     map[string]string{"HOME": home, "PATH": bin, "XDG_DATA_HOME": filepath.Join(home, ".local", "share")},
		sysRoot: sys,
	})
	if report.Status != "ok" || report.Keychain != "not-applicable" {
		t.Fatalf("unexpected report header: %+v", report)
	}
	if report.HistoryCount != 2 {
		t.Fatalf("expected 2 history items, got %d (%+v)", report.HistoryCount, report.Items)
	}

	wantLeftovers := []string{
		"~/.cache/claude",
		"~/.cache/claude-cli-nodejs",
		"~/.claude.json",
		"~/.claude.json.bak-12345",
		"~/.claude/.credentials.json",
		"~/.claude/cache",
		"~/.claude/telemetry",
		"~/.config/ChatGPT",
		"~/.config/Claude",
		"~/.config/Cursor",
		"~/.config/Windsurf",
		"~/.local/share/claude",
		"~/.local/state/claude",
	}
	if runtime.GOOS != "windows" {
		wantLeftovers = append(wantLeftovers, "~/.cache/ChatGPT")
	}

	gotLeftovers := make(map[string]LeftoverItem)
	gotHistory := make(map[string]LeftoverItem)
	for _, item := range report.Items {
		if item.Category == "leftover" {
			gotLeftovers[item.Location] = item
		} else {
			gotHistory[item.Location] = item
		}
	}
	if report.LeftoverCount != len(wantLeftovers) {
		t.Fatalf("expected %d leftovers, got %d: %+v", len(wantLeftovers), report.LeftoverCount, report.Items)
	}
	for _, loc := range wantLeftovers {
		if _, ok := gotLeftovers[loc]; !ok {
			t.Fatalf("missing leftover %s in %+v", loc, gotLeftovers)
		}
	}
	for _, forbidden := range []string{"~/.config/cursor", "~/.codex", "~/.config/cursor/auth.json"} {
		if _, ok := gotLeftovers[forbidden]; ok {
			t.Fatalf("active path falsely flagged as leftover: %s", forbidden)
		}
	}
	if _, ok := gotHistory["~/.claude/projects"]; !ok {
		t.Fatalf("missing ~/.claude/projects in history: %+v", gotHistory)
	}
	histFile, ok := gotHistory["~/.claude/history.jsonl"]
	if !ok || histFile.Type != "file" || histFile.Size != int64(len(`{"prompt":"hello"}`+"\n")) {
		t.Fatalf("unexpected history.jsonl item: %+v", histFile)
	}

	// Ensure neither home path nor secret contents appear in serialized JSON.
	raw := string(mustJSON(t, report))
	if strings.Contains(raw, home) || strings.Contains(raw, "do-not-read") || strings.Contains(raw, "hello") {
		t.Fatalf("leaked private data in JSON: %s", raw)
	}
}

func TestScanLeftoversLinuxInstalledNoFalsePositives(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	sys := filepath.Join(root, "sys")
	bin := filepath.Join(root, "bin")

	// Pretend all tools are actively installed.
	for _, name := range []string{"claude", "claude-desktop", "chatgpt", "cursor", "windsurf"} {
		mustWrite(t, filepath.Join(bin, name), "#!/bin/sh\n")
	}
	for _, rel := range []string{
		".config/Claude",
		".local/share/claude",
		".cache/claude",
		".claude/.credentials.json",
		".claude.json",
		".config/ChatGPT",
		".config/Cursor",
		".config/Windsurf",
		".claude/projects",
		".claude/history.jsonl",
	} {
		mustWrite(t, filepath.Join(home, filepath.FromSlash(rel)), "x")
	}

	report := scanLeftovers(leftoverEnv{
		goos:    "linux",
		env:     map[string]string{"HOME": home, "PATH": bin, "XDG_DATA_HOME": filepath.Join(home, ".local", "share")},
		sysRoot: sys,
	})
	if report.LeftoverCount != 0 {
		t.Fatalf("expected 0 leftovers when tools are installed, got %d: %+v", report.LeftoverCount, report.Items)
	}
	if report.HistoryCount != 2 {
		t.Fatalf("expected 2 history items even when claude is installed, got %d", report.HistoryCount)
	}
}

func TestScanLeftoversDarwinUninstalledAndKeychain(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	sys := filepath.Join(root, "sys")
	bin := filepath.Join(root, "bin")
	mustMkdir(t, bin)
	mustMkdir(t, filepath.Join(sys, "Applications"))

	// Active Codex CLI must NOT be flagged.
	mustMkdir(t, filepath.Join(home, ".codex"))
	mustWrite(t, filepath.Join(home, ".local", "bin", "codex"), "bin")

	// Claude Desktop + Code residue.
	mustMkdir(t, filepath.Join(home, "Applications", "Claude Code URL Handler.app"))
	mustMkdir(t, filepath.Join(home, "Library", "Application Support", "Claude"))
	mustMkdir(t, filepath.Join(home, "Library", "HTTPStorages", "com.anthropic.claudefordesktop"))
	mustMkdir(t, filepath.Join(home, "Library", "Caches", "com.anthropic.claudefordesktop.ShipIt"))
	mustWrite(t, filepath.Join(home, "Library", "Preferences", "com.anthropic.claudefordesktop.plist"), "sentinel-plist-body")
	mustMkdir(t, filepath.Join(home, "Library", "Logs", "Claude"))
	// ChatGPT Desktop residue.
	mustMkdir(t, filepath.Join(home, "Library", "Application Support", "com.openai.chat"))
	mustMkdir(t, filepath.Join(home, "Library", "Caches", "ChatGPTHelper"))
	mustWrite(t, filepath.Join(home, "Library", "HTTPStorages", "ChatGPTHelper.binarycookies"), "sentinel-cookie-body")
	mustMkdir(t, filepath.Join(home, "Library", "HTTPStorages", "com.openai.chat.binarycookies"))
	mustMkdir(t, filepath.Join(home, "Library", "WebKit", "com.openai.chat"))
	mustMkdir(t, filepath.Join(home, "Library", "HTTPStorages", "com.openai.sky.CUAService.helper"))
	mustMkdir(t, filepath.Join(home, "Library", "Group Containers", "2DC432GLL2.com.openai.sky.CUAService"))
	mustMkdir(t, filepath.Join(home, "Library", "Application Scripts", "2DC432GLL2.com.openai.sky.CUAService"))
	// Codex Desktop residue.
	mustMkdir(t, filepath.Join(home, "Library", "Logs", "com.openai.codex"))
	mustMkdir(t, filepath.Join(home, "Library", "HTTPStorages", "com.openai.codex.helper"))
	mustMkdir(t, filepath.Join(home, "Library", "Group Containers", "2DC432GLL2.com.openai.codex.notifications"))

	dump := `
keychain: "/Users/example/Library/Keychains/login.keychain-db"
class: "genp"
attributes:
    0x00000007 <blob>="Claude Code-credentials"
    "acct"<blob>="secret-account-name"
    "svce"<blob>="Claude Code-credentials"
attributes:
    "svce"<blob>="Claude Safe Storage"
attributes:
    "labl"<blob>="Claude Key"
attributes:
    "svce"<blob>="Codex Safe Storage"
attributes:
    "svce"<blob>="Codex MCP Credentials"
attributes:
    "svce"<blob>="Unrelated Secret Service"
`
	labels := parseKeychainLabels(dump, allDarwinKeychainLabels())
	if len(labels) != 4 {
		t.Fatalf("expected 4 allowlisted labels, got %#v", labels)
	}
	if strings.Contains(strings.Join(labels, ","), "MCP") || strings.Contains(strings.Join(labels, ","), "Unrelated") {
		t.Fatalf("non-allowlisted label leaked: %#v", labels)
	}

	report := scanLeftovers(leftoverEnv{
		goos:    "darwin",
		env:     map[string]string{"HOME": home, "PATH": bin},
		sysRoot: sys,
		keychainLabels: func() ([]string, bool) {
			return labels, true
		},
	})
	if report.Status != "ok" || report.Keychain != "ok" {
		t.Fatalf("unexpected darwin header: %+v", report)
	}
	// 17 paths + 4 keychain labels = 21 leftovers.
	if report.LeftoverCount != 21 {
		t.Fatalf("expected 21 leftovers, got %d: %+v", report.LeftoverCount, report.Items)
	}
	raw := string(mustJSON(t, report))
	for _, forbidden := range []string{home, "sentinel-cookie-body", "sentinel-plist-body", "secret-account-name", "Codex MCP Credentials", "Unrelated"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("leaked %q in darwin report: %s", forbidden, raw)
		}
	}

	// Installing Claude.app, ChatGPT.app, Codex.app, and claude CLI clears every leftover.
	mustMkdir(t, filepath.Join(sys, "Applications", "Claude.app"))
	mustMkdir(t, filepath.Join(sys, "Applications", "ChatGPT.app"))
	mustMkdir(t, filepath.Join(sys, "Applications", "Codex.app"))
	mustWrite(t, filepath.Join(home, ".local", "bin", "claude"), "bin")
	clean := scanLeftovers(leftoverEnv{
		goos:    "darwin",
		env:     map[string]string{"HOME": home, "PATH": bin},
		sysRoot: sys,
		keychainLabels: func() ([]string, bool) {
			return labels, true
		},
	})
	if clean.LeftoverCount != 0 {
		t.Fatalf("expected 0 leftovers when apps and CLI are installed, got %+v", clean.Items)
	}

	// Keychain failure degrades gracefully.
	degraded := scanLeftovers(leftoverEnv{
		goos:    "darwin",
		env:     map[string]string{"HOME": home, "PATH": bin},
		sysRoot: sys,
		keychainLabels: func() ([]string, bool) {
			return nil, false
		},
	})
	if degraded.Keychain != "unavailable" || degraded.Status != "ok" {
		t.Fatalf("unexpected degraded keychain report: %+v", degraded)
	}
}

func TestScanLeftoversWindows(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "user")
	appData := filepath.Join(root, "appdata")
	localAppData := filepath.Join(root, "localappdata")
	progFiles := filepath.Join(root, "progfiles")
	mustMkdir(t, filepath.Join(appData, "Claude"))
	mustMkdir(t, filepath.Join(localAppData, "AnthropicClaude"))

	env := map[string]string{
		"USERPROFILE":  home,
		"APPDATA":      appData,
		"LOCALAPPDATA": localAppData,
		"ProgramFiles": progFiles,
		"PATH":         "",
	}
	report := scanLeftovers(leftoverEnv{goos: "windows", env: env})
	if report.Status != "ok" || report.LeftoverCount != 2 {
		t.Fatalf("expected 2 Windows leftovers, got %+v", report)
	}
	locs := map[string]bool{}
	for _, it := range report.Items {
		locs[it.Location] = true
	}
	if !locs[`%APPDATA%\Claude`] || !locs[`%LOCALAPPDATA%\AnthropicClaude`] {
		t.Fatalf("unexpected Windows locations: %+v", report.Items)
	}
	if strings.Contains(string(mustJSON(t, report)), root) {
		t.Fatalf("leaked temp root in Windows JSON")
	}

	// Once Claude.exe is installed, nothing is flagged.
	mustWrite(t, filepath.Join(localAppData, "AnthropicClaude", "claude.exe"), "exe")
	clean := scanLeftovers(leftoverEnv{goos: "windows", env: env})
	if clean.LeftoverCount != 0 {
		t.Fatalf("expected 0 Windows leftovers when installed, got %+v", clean.Items)
	}
}

func TestPrivacyReportIncludesLeftoversJSONAndText(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CODEX_HOME", dir)
	t.Setenv("PATH", dir)
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, ".local", "share"))
	if runtime.GOOS != "windows" {
		mustMkdir(t, filepath.Join(dir, ".claude", "projects"))
		mustWrite(t, filepath.Join(dir, ".claude", "history.jsonl"), "{}\n")
		mustMkdir(t, filepath.Join(dir, ".config", "Claude"))
	}

	var out, errOut bytes.Buffer
	if code := RunPrivacy([]string{"--json", "--with-text"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("expected 0, got %d: %s", code, errOut.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	leftovers, ok := payload["leftovers"].(map[string]any)
	if !ok {
		t.Fatalf("missing leftovers section: %#v", payload)
	}
	if _, ok := leftovers["items"].([]any); !ok {
		t.Fatalf("leftovers.items should be array, got %#v", leftovers["items"])
	}
	if runtime.GOOS != "windows" {
		if leftovers["leftoverCount"] != float64(1) || leftovers["historyCount"] != float64(2) {
			t.Fatalf("unexpected counts: %#v", leftovers)
		}
		text := payload["text"].(string)
		for _, want := range []string{"leftovers", "1 leftover(s), 2 history item(s)", "~/.config/Claude", "~/.claude/projects", "history"} {
			if !strings.Contains(text, want) {
				t.Fatalf("text output missing %q:\n%s", want, text)
			}
		}
	}
}
