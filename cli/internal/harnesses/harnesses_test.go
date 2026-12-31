package harnesses

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type recordedCall struct {
	exe  string
	args []string
	env  map[string]string
}

type fakeRunner struct {
	mu    sync.Mutex
	calls []recordedCall
	fn    func(exe string, args []string, env map[string]string) CommandResult
}

func (f *fakeRunner) Run(exe string, args []string, _ time.Duration, env map[string]string) CommandResult {
	f.mu.Lock()
	f.calls = append(f.calls, recordedCall{exe: exe, args: append([]string(nil), args...), env: env})
	f.mu.Unlock()
	return f.fn(exe, args, env)
}

func TestCatalogIDsOrder(t *testing.T) {
	want := []string{
		"openclaw", "pi", "codex", "claude", "grok",
		"cursor-agent", "opencode", "fx", "ori", "zcode", "agy",
	}
	got := CatalogIDs()
	if !slices.Equal(got, want) {
		t.Fatalf("CatalogIDs() = %v, want %v", got, want)
	}
	// Returned slice must be a copy.
	got[0] = "mutated"
	if CatalogIDs()[0] != "openclaw" {
		t.Fatalf("CatalogIDs did not return a fresh copy")
	}
}

func TestCompareVersionsAndNewestEligible(t *testing.T) {
	if CompareVersions("1.2.3", "1.2.3") != 0 {
		t.Fatal("equal failed")
	}
	if CompareVersions("1.2.3", "1.2.4") >= 0 {
		t.Fatal("patch order failed")
	}
	if CompareVersions("v2.0.0", "1.9.9") <= 0 {
		t.Fatal("v-prefix order failed")
	}
	if CompareVersions("1.0.0-alpha.1", "1.0.0") >= 0 {
		t.Fatal("prerelease vs stable failed")
	}
	if CompareVersions("1.0.0-alpha.2", "1.0.0-alpha.10") >= 0 {
		t.Fatal("numeric prerelease failed")
	}

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	times := map[string]time.Time{
		"created":      now.Add(-365 * 24 * time.Hour),
		"1.0.0":        now.Add(-30 * 24 * time.Hour),
		"1.1.0":        now.Add(-14 * 24 * time.Hour),
		"1.2.0-beta.1": now.Add(-20 * 24 * time.Hour),
		"1.2.0":        now.Add(-13 * 24 * time.Hour),
		"2.0.0":        now.Add(-40 * 24 * time.Hour), // newer than latestVersion
	}
	ver, _, ok := NewestEligible(times, "1.2.0", now, MinimumReleaseAge)
	if !ok || ver != "1.1.0" {
		t.Fatalf("expected 1.1.0, got %q (ok=%v)", ver, ok)
	}
}

func TestInspectConfigsRedactionAndFolders(t *testing.T) {
	home := t.TempDir()
	settingsPath := filepath.Join(home, "settings.json")
	credsPath := filepath.Join(home, "auth.json")
	skillsDir := filepath.Join(home, "skills")

	if err := os.WriteFile(settingsPath, []byte(`{"provider":"openrouter","model":"stealth/ox-alpha","baseUrl":"https://api.example.com?api_key=supersecret123"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credsPath, []byte(`{"apiKey":"sk-do-not-leak"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(skillsDir, "one"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(skillsDir, ".hidden"), []byte("x"), 0o600)

	def := Definition{
		ID: "demo",
		Configs: []ConfigSpec{
			{Label: "Settings", PathTemplate: "{home}/settings.json"},
			{Label: "Duplicate", PathTemplate: "{home}/settings.json"},
			{Label: "Credentials", PathTemplate: "{home}/auth.json", Sensitive: true},
			{Label: "Skills", PathTemplate: "{home}/skills"},
			{Label: "Missing", PathTemplate: "{home}/nope.json"},
		},
	}
	files := InspectConfigs(def, Environment{Home: home})
	if len(files) != 4 {
		t.Fatalf("expected 4 deduplicated config entries, got %d", len(files))
	}
	s0 := *files[0].Summary
	if strings.Contains(s0, "supersecret123") || !strings.Contains(s0, "[redacted]") || !strings.Contains(s0, "OpenRouter referenced") {
		t.Fatalf("unexpected settings summary: %q", s0)
	}
	if *files[1].Summary != "Present · contents hidden" {
		t.Fatalf("unexpected sensitive summary: %q", *files[1].Summary)
	}
	if *files[2].Summary != "Folder · 1 entry" {
		t.Fatalf("unexpected directory summary: %q", *files[2].Summary)
	}
	if files[3].Exists || files[3].Summary != nil {
		t.Fatalf("expected missing entry, got %+v", files[3])
	}
}

func TestHarnessesRunJSONShapeAndUnknownID(t *testing.T) {
	home := t.TempDir()
	runner := &fakeRunner{fn: func(string, []string, map[string]string) CommandResult {
		return CommandResult{ExitCode: 1}
	}}
	factory := func(defs []Definition) *Manager {
		return &Manager{
			Runner:      runner,
			Env:         Environment{Home: home, ConfigHome: home, DataHome: home, CodexHome: home},
			Definitions: defs,
			Now:         func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) },
		}
	}

	var out, errOut bytes.Buffer
	code := runWithFactory([]string{"--json", "--only", "codex"}, &out, &errOut, factory)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr: %s)", code, errOut.String())
	}
	var list []map[string]any
	if err := json.Unmarshal(out.Bytes(), &list); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(list))
	}
	item := list[0]
	for _, key := range []string{
		"id", "name", "installed", "path", "currentVersion", "latestVersion",
		"daemonVersion", "daemonAhead", "publishedAt", "eligibleVersion",
		"eligiblePublishedAt", "updateTarget", "updateAvailable", "ageGateSatisfied",
		"updateSource", "checkError", "otherCopies", "configs",
	} {
		if _, ok := item[key]; !ok {
			t.Fatalf("missing key %q in %v", key, item)
		}
	}
	if item["installed"] != false || item["updateSource"] != "npm" {
		t.Fatalf("unexpected item: %v", item)
	}
	if _, hasHealth := item["health"]; hasHealth {
		t.Fatalf("health should be omitted when nil")
	}

	// Unknown ID exits 64.
	errOut.Reset()
	if code := runWithFactory([]string{"--only=nope"}, &out, &errOut, factory); code != 64 {
		t.Fatalf("expected 64, got %d", code)
	}
	if !strings.Contains(errOut.String(), "Unknown harness id(s): nope") {
		t.Fatalf("unexpected stderr: %q", errOut.String())
	}

	// Unknown flag exits 64.
	if code := runWithFactory([]string{"--bogus"}, &out, &errOut, factory); code != 64 {
		t.Fatalf("expected 64, got %d", code)
	}
}

func TestAgeGatedPinnedNPMUpdateAndDaemonSync(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, "bin")
	_ = os.MkdirAll(binDir, 0o755)
	codexBin := filepath.Join(binDir, "codex")
	npmBin := filepath.Join(binDir, "npm")
	_ = os.WriteFile(codexBin, []byte("#!/bin/sh\n"), 0o755)
	_ = os.WriteFile(npmBin, []byte("#!/bin/sh\n"), 0o755)

	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	codexVersion := "1.0.0"
	daemonVersion := "1.2.0"

	runner := &fakeRunner{fn: func(exe string, args []string, env map[string]string) CommandResult {
		if exe == "which" && len(args) == 1 && args[0] == "codex" {
			return CommandResult{ExitCode: 0, Stdout: codexBin + "\n"}
		}
		if exe == "which" && len(args) == 2 && args[0] == "-a" && args[1] == "codex" {
			return CommandResult{ExitCode: 0, Stdout: codexBin + "\n"}
		}
		if exe == codexBin && slices.Equal(args, []string{"--version"}) {
			return CommandResult{ExitCode: 0, Stdout: "codex-cli " + codexVersion + "\n"}
		}
		if exe == codexBin && slices.Equal(args, []string{"app-server", "daemon", "version"}) {
			return CommandResult{ExitCode: 0, Stdout: fmt.Sprintf(`{"managedCodexVersion":%q}`, daemonVersion)}
		}
		if exe == npmBin && len(args) >= 2 && args[0] == "view" {
			t20 := now.Add(-20 * 24 * time.Hour).Format(time.RFC3339)
			t2 := now.Add(-2 * 24 * time.Hour).Format(time.RFC3339)
			return CommandResult{
				ExitCode: 0,
				Stdout:   fmt.Sprintf(`{"version":"1.2.0","time":{"1.0.0":%q,"1.1.0":%q,"1.2.0":%q}}`, t20, t20, t2),
			}
		}
		if exe == npmBin && len(args) >= 2 && args[0] == "install" {
			last := args[len(args)-1]
			if _, ver, ok := strings.Cut(last, "@openai/codex@"); ok {
				codexVersion = ver
			}
			return CommandResult{ExitCode: 0}
		}
		if exe == "npm" && len(args) == 3 && args[0] == "config" {
			return CommandResult{ExitCode: 1}
		}
		return CommandResult{ExitCode: 1}
	}}

	factory := func(defs []Definition) *Manager {
		return &Manager{
			Runner:      runner,
			Env:         Environment{Home: home, ConfigHome: home, DataHome: home, CodexHome: home},
			Definitions: defs,
			Now:         func() time.Time { return now },
		}
	}

	// Update installs eligible 1.1.0 (not 2-day-old 1.2.0) and passes exemption env.
	var out, errOut bytes.Buffer
	code := runWithFactory([]string{"--update", "--format", "json", "--with-text", "--only", "codex"}, &out, &errOut, factory)
	if code != 0 {
		t.Fatalf("expected 0, got %d (stderr: %s)", code, errOut.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	results := payload["results"].([]any)
	r0 := results[0].(map[string]any)
	if r0["outcome"] != "updated" || !strings.Contains(r0["message"].(string), "1.1.0") {
		t.Fatalf("expected pinned update to 1.1.0, got %v", r0)
	}
	if codexVersion != "1.1.0" {
		t.Fatalf("expected codexVersion 1.1.0, got %s", codexVersion)
	}

	// Now --sync-codex-daemon syncs 1.1.0 up to daemon 1.2.0.
	out.Reset()
	code = runWithFactory([]string{"--sync-codex-daemon", "--json", "--only", "codex"}, &out, &errOut, factory)
	if code != 0 {
		t.Fatalf("expected 0, got %d (stderr: %s)", code, errOut.String())
	}
	var syncRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &syncRes); err != nil {
		t.Fatalf("invalid sync JSON: %v\n%s", err, out.String())
	}
	if syncRes["outcome"] != "updated" || !strings.Contains(syncRes["message"].(string), "1.2.0") {
		t.Fatalf("unexpected sync result: %v", syncRes)
	}
	if codexVersion != "1.2.0" {
		t.Fatalf("expected codexVersion 1.2.0 after sync, got %s", codexVersion)
	}

	// Verify exemption env was passed to npm install.
	sawExcl := false
	for _, c := range runner.calls {
		if c.exe == npmBin && len(c.args) > 0 && c.args[0] == "install" {
			if c.env["npm_config_min_release_age_exclude"] == "@openai/codex,@openai/codex-*" {
				sawExcl = true
			}
		}
	}
	if !sawExcl {
		t.Fatalf("expected npm_config_min_release_age_exclude to be set")
	}
}

func TestGitHubReleaseAndOfficialChannelAllowlist(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	home := t.TempDir()

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"tag_name":"v2.0.0","published_at":%q,"prerelease":false}`, now.Add(-3*24*time.Hour).Format(time.RFC3339))
	}))
	defer ghSrv.Close()

	mgr := &Manager{
		Client:        ghSrv.Client(),
		GitHubBaseURL: ghSrv.URL,
		Env:           Environment{Home: home},
		Now:           func() time.Time { return now },
	}
	lookup := mgr.lookupGitHubRelease(Definition{ReleaseRepository: "example/fx"})
	if lookup.release == nil || lookup.release.LatestVersion != "v2.0.0" || lookup.release.EligibleVersion != "" {
		t.Fatalf("expected 3-day-old GitHub release to be ineligible, got %+v", lookup)
	}

	// Official channel allowlist falls back to first channel when settings has untrusted value.
	settingsPath := filepath.Join(home, "settings.json")
	_ = os.WriteFile(settingsPath, []byte(`{"autoUpdatesChannel":"../../evil"}`), 0o600)
	var requestedPath string
	chSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPath = r.URL.Path
		fmt.Fprintln(w, "2.5.1")
	}))
	defer chSrv.Close()
	mgr.Client = chSrv.Client()
	chLookup := mgr.lookupChannelRelease(ReleaseChannel{
		URLTemplate:          chSrv.URL + "/releases/{channel}",
		Channels:             []string{"latest", "stable"},
		SettingsPathTemplate: "{home}/settings.json",
		SettingsKey:          "autoUpdatesChannel",
	})
	if requestedPath != "/releases/latest" {
		t.Fatalf("expected allowlist fallback to /releases/latest, got %q", requestedPath)
	}
	if chLookup.release == nil || chLookup.release.LatestVersion != "2.5.1" {
		t.Fatalf("unexpected channel lookup: %+v", chLookup)
	}
}

func TestRedactAndStatusOutputHealth(t *testing.T) {
	cleaned := redact("fail token=abc123 api_key: xyz999")
	if strings.Contains(cleaned, "abc123") || strings.Contains(cleaned, "xyz999") {
		t.Fatalf("secret not redacted: %q", cleaned)
	}

	home := t.TempDir()
	runner := &fakeRunner{fn: func(exe string, args []string, _ map[string]string) CommandResult {
		if exe == "which" && len(args) == 1 && args[0] == "openclaw-status" {
			return CommandResult{ExitCode: 0, Stdout: "/usr/bin/openclaw-status\n"}
		}
		if exe == "/usr/bin/openclaw-status" {
			return CommandResult{ExitCode: 0, Stdout: "openclaw ok 1.4.0 token=secretvalue\n"}
		}
		return CommandResult{ExitCode: 1}
	}}
	var out, errOut bytes.Buffer
	code := runWithFactory([]string{"--only", "openclaw"}, &out, &errOut, func(defs []Definition) *Manager {
		return &Manager{Runner: runner, Env: Environment{Home: home}, Definitions: defs, Now: time.Now}
	})
	if code != 0 {
		t.Fatalf("expected 0, got %d", code)
	}
	if !strings.Contains(out.String(), "openclaw ok 1.4.0 token=[redacted]") {
		t.Fatalf("expected redacted health line, got:\n%s", out.String())
	}
}
