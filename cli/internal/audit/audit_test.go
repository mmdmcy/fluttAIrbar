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

func windowsFixture() map[string]any {
	data := make(map[string]any)
	for _, name := range windowsAppNames {
		data[name] = []any{"unknown", 0, -1, -1, ""}
	}
	for _, key := range windowsFlagKeys {
		data[key] = "unknown"
	}
	return data
}

func TestCodexSignalsAndPrivacyRedaction(t *testing.T) {
	signals, err := codexSignals(`[analytics]
enabled=false
[feedback]
enabled=true
[otel]
metrics_exporter="none"
exporter="not-for-output"`)
	if err != nil {
		t.Fatalf("codexSignals failed: %v", err)
	}
	if signals["analytics.enabled"] != "false" ||
		signals["feedback.enabled"] != "true" ||
		signals["otel.metrics_exporter"] != "none" ||
		signals["otel.exporter"] != "other" ||
		signals["history.persistence"] != "unset" {
		t.Fatalf("unexpected signals: %#v", signals)
	}
	raw, _ := json.Marshal(signals)
	if strings.Contains(string(raw), "not-for-output") {
		t.Fatalf("leaked private value in signals: %s", raw)
	}

	rootSignals, err := codexSignals(`model_provider="openai"
sandbox_mode="workspace-write"
approval_policy="never"
[profiles.demo]
sandbox_mode="read-only"`)
	if err != nil {
		t.Fatalf("codexSignals root failed: %v", err)
	}
	if rootSignals["model_provider"] != "openai" ||
		rootSignals["sandbox_mode"] != "workspace-write" ||
		rootSignals["approval_policy"] != "never" {
		t.Fatalf("unexpected root signals: %#v", rootSignals)
	}

	hidden, err := codexSignals(`model_provider="private.example"`)
	if err != nil {
		t.Fatalf("codexSignals hidden failed: %v", err)
	}
	if hidden["model_provider"] != "other" || hidden["approval_policy"] != "unset" {
		t.Fatalf("unexpected hidden signals: %#v", hidden)
	}
	if strings.Contains(string(mustJSON(t, hidden)), "private.example") {
		t.Fatal("leaked private.example")
	}
}

func TestLocalPrivacyNoExecAndNoSymlinkFollow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "codex")
	if err := os.WriteFile(fake, []byte("[feedback]\nenabled=true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fake, filepath.Join(dir, "config.toml")); err != nil {
		t.Fatal(err)
	}
	snap := localPrivacy(map[string]string{
		"HOME":         dir,
		"PATH":         dir,
		"CODEX_HOME":   dir,
		"DO_NOT_TRACK": "private-value",
	})
	cmds := snap["commands"].(map[string]bool)
	if !cmds["codex"] {
		t.Fatal("expected codex to be detected on PATH")
	}
	codex := snap["codex"].(map[string]string)
	if codex["status"] != "unavailable" {
		t.Fatalf("expected symlinked config.toml to be unavailable, got %#v", codex)
	}
	encoded := string(mustJSON(t, snap))
	if strings.Contains(encoded, dir) || strings.Contains(encoded, "private-value") {
		t.Fatalf("leaked private data in snapshot: %s", encoded)
	}
}

func TestTcpCounts(t *testing.T) {
	rows := `0 0 192.0.2.1:20 192.0.2.2:443 users:(("codex",pid=3,fd=5),("codex",pid=4,fd=7))
0 0 127.0.0.1:20 127.0.0.2:40 users:(("codex",pid=3,fd=5))
0 0 [::1]:20 [::1]:40 users:(("codex",pid=3,fd=5))
0 0 [::ffff:127.0.0.1]:20 [::ffff:127.0.0.2]:40 users:(("codex",pid=3,fd=5))
0 0 192.0.2.1:20 192.0.2.2:443 users:(("node",pid=9,fd=1))
`
	res := tcpCounts(rows, []string{"codex", "hermes"})
	if res["codex"] != 1 || res["hermes"] != 0 {
		t.Fatalf("unexpected counts: %#v", res)
	}
}

func TestZCodeDesktopEvidenceAndRetention(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux-only ZCode desktop probes")
	}
	dir := t.TempDir()
	setting := filepath.Join(dir, ".zcode", "v2", "setting.json")
	if err := os.MkdirAll(filepath.Dir(setting), 0o755); err != nil {
		t.Fatal(err)
	}
	k := `"modelIoFullRetentionEnabled"`
	for _, bad := range []string{
		`{}`,
		`{` + k + `:"false"}`,
		`{` + k + `:true,` + k + `:false}`,
		`{"nested":{` + k + `:true}}`,
		`{`,
	} {
		if err := os.WriteFile(setting, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := zcodeFullRetention(dir); got != "unknown" {
			t.Fatalf("expected unknown for %q, got %q", bad, got)
		}
	}
	if err := os.WriteFile(setting, []byte(`{`+k+`:false,"private":"never-emit"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := zcodeFullRetention(dir); got != "false" {
		t.Fatalf("expected false, got %q", got)
	}
	if strings.Contains(string(mustJSON(t, localPrivacy(map[string]string{"HOME": dir}))), "never-emit") {
		t.Fatal("leaked never-emit")
	}
	if err := os.WriteFile(setting, []byte(`{`+k+`:true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := zcodeFullRetention(dir); got != "true" {
		t.Fatalf("expected true, got %q", got)
	}
	elsewhere := filepath.Join(dir, "elsewhere")
	if err := os.Rename(setting, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, setting); err != nil {
		t.Fatal(err)
	}
	if got := zcodeFullRetention(dir); got != "unknown" {
		t.Fatalf("expected unknown for symlink, got %q", got)
	}

	// Desktop launcher AppImage check
	dataDir := t.TempDir()
	env := map[string]string{"HOME": dataDir, "XDG_DATA_HOME": dataDir}
	launcher := filepath.Join(dataDir, "applications", "zcode.desktop")
	if err := os.MkdirAll(filepath.Dir(launcher), 0o755); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(dataDir, "ZCode-4.2.0-linux-x64.AppImage")
	if err := os.WriteFile(app, []byte("not run"), 0o600); err != nil {
		t.Fatal(err)
	}
	execLine := `Exec="` + app + `" %U`
	if err := os.WriteFile(launcher, []byte(execLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := zcodeDesktopVersion(env); got != "unknown" {
		t.Fatalf("expected unknown for non-executable AppImage, got %q", got)
	}
	if err := os.Chmod(app, 0o700); err != nil {
		t.Fatal(err)
	}
	snap := localPrivacy(env)
	if snap["desktopVersions"].(map[string]string)["zcode"] != "4.2.0" {
		t.Fatalf("expected 4.2.0, got %#v", snap["desktopVersions"])
	}
	if strings.Contains(string(mustJSON(t, snap)), dataDir) {
		t.Fatal("leaked local path from launcher")
	}
	if err := os.WriteFile(launcher, []byte(execLine+"\nExec=/other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := zcodeDesktopVersion(env); got != "unknown" {
		t.Fatalf("expected unknown for multiple Exec lines, got %q", got)
	}
	if err := os.WriteFile(launcher, []byte(execLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(app)
	if got := zcodeDesktopVersion(env); got != "unknown" {
		t.Fatalf("expected unknown for missing AppImage, got %q", got)
	}
	if err := os.Symlink("/bin/sh", app); err != nil {
		t.Fatal(err)
	}
	if got := zcodeDesktopVersion(env); got != "unknown" {
		t.Fatalf("expected unknown for symlinked AppImage, got %q", got)
	}
}

func TestParseWindowsPrivacyValidation(t *testing.T) {
	raw := windowsFixture()
	raw["extra"] = "hidden"
	raw["ZCode"] = []any{"4.2.1", 4, 0, -1, "z.ai"}
	parsed, err := parseWindowsPrivacy(string(mustJSON(t, raw)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	encoded := string(mustJSON(t, parsed))
	if strings.Contains(encoded, "hidden") {
		t.Fatal("leaked extra field")
	}
	if !strings.Contains(encoded, `"nonLoopbackListeners":null`) {
		t.Fatalf("expected null listener count: %s", encoded)
	}
	settings := parsed["settings"].(map[string]string)
	if settings["hermesProvider"] != "unknown" || settings["zedMetrics"] != "unknown" ||
		settings["zedDiagnostics"] != "unknown" || settings["dshProfileSessionLog"] != "unknown" ||
		settings["geminiDiagnostics"] != "unknown" {
		t.Fatalf("expected unknown defaults: %#v", settings)
	}

	raw["hermesProvider"] = "openai"
	raw["zedMetrics"] = "false"
	raw["dshProfileSessionLog"] = "true"
	raw["geminiDiagnostics"] = "false"
	if _, err := parseWindowsPrivacy(string(mustJSON(t, raw))); err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}

	for _, mutate := range []func(map[string]any){
		func(m map[string]any) { m["ZCode"] = []any{"4.2.1", 1, 0, 0, "private.example"} },
		func(m map[string]any) { m["ZCode"] = []any{"unknown", -1, 0, 0, ""} },
		func(m map[string]any) { m["ZCode"] = []any{"unknown", 1.5, 0, 0, ""} },
		func(m map[string]any) { m["hermesProvider"] = "private-value" },
		func(m map[string]any) { m["zedMetrics"] = "private-value" },
		func(m map[string]any) { m["dshProfileSessionLog"] = "sensitive" },
		func(m map[string]any) { m["geminiDiagnostics"] = "sensitive" },
	} {
		bad := windowsFixture()
		mutate(bad)
		if _, err := parseWindowsPrivacy(string(mustJSON(t, bad))); err == nil {
			t.Fatalf("expected validation error for %#v", bad)
		}
	}
}

func TestPrivacyChanges(t *testing.T) {
	sample := func(v string, count int) map[string]any {
		return map[string]any{
			"schema":     privacySchema,
			"observedAt": "2026-01-01",
			"apps": map[string]any{
				"Claude": map[string]any{
					"fileVersion":          v,
					"processes":            count,
					"nonLoopbackListeners": 0,
				},
			},
		}
	}
	before := sample("1", 3)
	if ch, err := privacyChanges(before, sample("1", 2)); err != nil || len(ch) != 0 {
		t.Fatalf("expected no changes, got %#v (%v)", ch, err)
	}
	if ch, err := privacyChanges(before, sample("2", 2)); err != nil || ch["apps.Claude.fileVersion"] != "version changed" {
		t.Fatalf("expected version changed, got %#v (%v)", ch, err)
	}
	if ch, err := privacyChanges(before, sample("unknown", 0)); err != nil || ch["apps.Claude"] != "no longer observed" {
		t.Fatalf("expected no longer observed, got %#v (%v)", ch, err)
	}
	if ch, err := privacyChanges(before, sample("unknown", 2)); err != nil || ch["apps.Claude.fileVersion"] != "version visibility changed" {
		t.Fatalf("expected version visibility changed, got %#v (%v)", ch, err)
	}

	// Never echo untrusted history.
	before["settings"] = map[string]any{"private-field": "private", "send": "private"}
	cur := sample("1", 1)
	cur["settings"] = map[string]any{"send": "false"}
	ch, err := privacyChanges(before, cur)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mustJSON(t, ch)), "private") || ch["settings.send"] != "changed" {
		t.Fatalf("unexpected changes: %#v", ch)
	}
	if _, err := privacyChanges(map[string]any{}, before); err == nil {
		t.Fatal("expected error for invalid baseline")
	}

	// Older snapshot without desktopVersions.
	old := map[string]any{"schema": privacySchema, "observedAt": "2026-01-01"}
	after := map[string]any{
		"schema":          privacySchema,
		"observedAt":      "2026-01-01",
		"desktopVersions": map[string]any{"zcode": "4.2.0"},
	}
	if ch, err := privacyChanges(old, after); err != nil || ch["desktopVersions.zcode"] != "new observation" {
		t.Fatalf("expected new observation, got %#v (%v)", ch, err)
	}
}

func TestRunPrivacyFlagsAndCompare(t *testing.T) {
	for _, args := range [][]string{
		{"--windows-device", "--help-me"},
		{"--windows-device", "bad;name"},
		{"--update"},
		{"--format", "yaml"},
		{"--compare"},
	} {
		var out, errOut bytes.Buffer
		if code := RunPrivacy(args, nil, &out, &errOut); code != 64 {
			t.Fatalf("args %v: expected 64, got %d (out=%q err=%q)", args, code, out.String(), errOut.String())
		}
	}

	// Compare valid and invalid baselines.
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CODEX_HOME", dir)
	t.Setenv("PATH", dir)
	t.Setenv("XDG_DATA_HOME", dir)

	var firstOut, errBuf bytes.Buffer
	if code := RunPrivacy([]string{"--format", "json", "--with-text"}, nil, &firstOut, &errBuf); code != 0 {
		t.Fatalf("expected 0, got %d: %s", code, errBuf.String())
	}
	var report map[string]any
	if err := json.Unmarshal(firstOut.Bytes(), &report); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if report["schema"] != privacySchema {
		t.Fatalf("unexpected schema: %v", report["schema"])
	}
	if _, ok := report["text"].(string); !ok {
		t.Fatal("expected text field with --with-text")
	}

	baseFile := filepath.Join(dir, "baseline.json")
	if err := os.WriteFile(baseFile, firstOut.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	var cmpOut bytes.Buffer
	if code := RunPrivacy([]string{"-o", "json", "--compare", baseFile}, nil, &cmpOut, &errBuf); code != 0 {
		t.Fatalf("expected 0 on compare, got %d: %s", code, errBuf.String())
	}
	var cmpReport map[string]any
	if err := json.Unmarshal(cmpOut.Bytes(), &cmpReport); err != nil {
		t.Fatal(err)
	}
	changes := cmpReport["changes"].(map[string]any)
	if len(changes) != 0 {
		t.Fatalf("expected empty changes against itself, got %#v", changes)
	}

	badBase := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(badBase, []byte(`{}`), 0o600)
	var badOut, badErr bytes.Buffer
	if code := RunPrivacy([]string{"--compare", badBase}, nil, &badOut, &badErr); code != 65 {
		t.Fatalf("expected 65 for bad baseline, got %d", code)
	}

	// Remote failure never leaks probe errors.
	var remOut, remErr bytes.Buffer
	code := runPrivacy([]string{"--windows-device", "test-host", "--json"}, &remOut, &remErr, func(string) (map[string]any, error) {
		return nil, os.ErrPermission
	})
	if code != 1 || strings.Contains(remOut.String()+remErr.String(), "permission") {
		t.Fatalf("unexpected remote failure handling: code=%d out=%q err=%q", code, remOut.String(), remErr.String())
	}
}

func TestRunIsolation(t *testing.T) {
	cases := []struct {
		args []string
		want int
	}{
		{nil, 0},
		{[]string{"-n"}, 0},
		{[]string{"--windows-device", "pc"}, 0},
		{[]string{"-y", "-n"}, 64},
		{[]string{"--windows-device", "-bad", "-y"}, 64},
		{[]string{"--windows-device", "host; echo", "-y"}, 64},
		{[]string{"-y", "--", "sh"}, 64},
		{[]string{"--format", "xml"}, 64},
	}
	for _, tc := range cases {
		var out, errOut bytes.Buffer
		code := runIsolation(tc.args, &out, &errOut, func(string, []string, bool) (int, string, error) {
			t.Fatalf("unexpected runner call for args %v", tc.args)
			return 0, "", nil
		})
		if code != tc.want {
			t.Fatalf("args %v: expected %d, got %d (out=%q err=%q)", tc.args, tc.want, code, out.String(), errOut.String())
		}
	}

	results := []struct {
		exit   int
		stdout string
		err    error
		pass   bool
	}{
		{0, "isolation-ok\r\n", nil, true},
		{0, "secret isolation-ok", nil, false},
		{1, "isolation-ok", nil, false},
		{0, "", nil, false},
		{-1, "", os.ErrNotExist, false},
	}
	for _, res := range results {
		var out, errOut bytes.Buffer
		code := runIsolation([]string{"--windows-device", "test-pc", "-y", "--format", "json", "--with-text"}, &out, &errOut, func(program string, words []string, windows bool) (int, string, error) {
			if program != "lmice" || !windows {
				t.Fatalf("unexpected dispatch: %s %v", program, windows)
			}
			if len(words) != 6 || words[0] != "windows" || words[1] != "run" || words[2] != "-d" || words[3] != "test-pc" || words[4] != "--" {
				t.Fatalf("unexpected words: %#v", words[:5])
			}
			if strings.Contains(words[5], "test-pc") || strings.Contains(words[5], "--network") || !strings.Contains(words[5], "-RunLevel Limited") {
				t.Fatal("unsafe or unexpected windowsIsolation script")
			}
			return res.exit, res.stdout, res.err
		})
		wantCode := 1
		wantStatus := "unverified"
		if res.pass {
			wantCode = 0
			wantStatus = "passed"
		}
		if code != wantCode {
			t.Fatalf("result %+v: expected %d, got %d", res, wantCode, code)
		}
		if strings.Contains(out.String()+errOut.String(), "secret") {
			t.Fatalf("leaked secret: %s %s", out.String(), errOut.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
			t.Fatalf("invalid json: %v (%s)", err, out.String())
		}
		if payload["schema"] != isolationSchema || payload["status"] != wantStatus {
			t.Fatalf("unexpected payload: %#v", payload)
		}
		if _, ok := payload["text"].(string); !ok {
			t.Fatal("expected text field with --with-text")
		}
	}
}

func TestRunCodexProject(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("codex-project supports Linux only")
	}
	setup := func(t *testing.T) (home, bin, native string, env map[string]string) {
		t.Helper()
		root := t.TempDir()
		home = filepath.Join(root, "home")
		bin = filepath.Join(home, ".local", "bin")
		pkg := filepath.Join(home, ".local", "lib", "node_modules", "@openai", "codex")
		js := filepath.Join(pkg, "bin", "codex.js")
		if err := os.MkdirAll(filepath.Dir(js), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(js, []byte("// wrapper"), 0o644); err != nil {
			t.Fatal(err)
		}
		npmArch, rustArch := "x64", "x86_64"
		if runtime.GOARCH == "arm64" {
			npmArch, rustArch = "arm64", "aarch64"
		}
		native = filepath.Join(pkg, "node_modules", "@openai", "codex-linux-"+npmArch, "vendor", rustArch+"-unknown-linux-musl", "bin", "codex")
		if err := os.MkdirAll(filepath.Dir(native), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(native, []byte{0x7f, 0x45, 0x4c, 0x46}, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(js, filepath.Join(bin, "codex")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
			t.Fatal(err)
		}
		env = map[string]string{"HOME": home, "PATH": bin}
		return
	}

	t.Run("preview approval install and idempotence", func(t *testing.T) {
		home, _, native, env := setup(t)
		profile := filepath.Join(home, ".codex", "project.config.toml")
		var out, errOut bytes.Buffer

		if code := runCodexProject([]string{"-n"}, &out, &errOut, env, home); code != 0 {
			t.Fatalf("dry-run expected 0, got %d: %s", code, errOut.String())
		}
		if _, err := os.Lstat(profile); !os.IsNotExist(err) {
			t.Fatal("dry-run should not write profile")
		}
		if code := runCodexProject(nil, &out, &errOut, env, home); code != 3 {
			t.Fatalf("missing -y expected 3, got %d", code)
		}
		if _, err := os.Lstat(profile); !os.IsNotExist(err) {
			t.Fatal("unapproved run should not write profile")
		}
		out.Reset()
		errOut.Reset()
		if code := runCodexProject([]string{"-y", "-o", "json"}, &out, &errOut, env, home); code != 0 {
			t.Fatalf("install expected 0, got %d: %s", code, errOut.String())
		}
		raw, err := os.ReadFile(profile)
		if err != nil {
			t.Fatal(err)
		}
		content := string(raw)
		for _, want := range []string{
			`default_permissions = "project"`,
			`"` + native + `" = "read"`,
			`"**/.env.*" = "deny"`,
			`enabled = false`,
		} {
			if !strings.Contains(content, want) {
				t.Fatalf("profile missing %q:\n%s", want, content)
			}
		}
		if code := runCodexProject([]string{"-y"}, &out, &errOut, env, home); code != 0 {
			t.Fatalf("repeat install expected 0, got %d: %s", code, errOut.String())
		}
		entries, err := os.ReadDir(filepath.Join(home, ".codex"))
		if err != nil || len(entries) != 1 {
			t.Fatalf("expected single file in .codex, got %v (%v)", entries, err)
		}
	})

	t.Run("flag validation", func(t *testing.T) {
		home, _, _, env := setup(t)
		var out, errOut bytes.Buffer
		for _, args := range [][]string{{"-n", "-y"}, {"--bad"}, {"extra"}} {
			if code := runCodexProject(args, &out, &errOut, env, home); code != 64 {
				t.Fatalf("args %v: expected 64, got %d", args, code)
			}
		}
	})

	t.Run("refuses symlink destination", func(t *testing.T) {
		home, _, _, env := setup(t)
		other := filepath.Join(home, "other")
		profile := filepath.Join(home, ".codex", "project.config.toml")
		if err := os.Symlink(other, profile); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		if code := runCodexProject([]string{"-y"}, &out, &errOut, env, home); code != 1 {
			t.Fatalf("expected 1, got %d", code)
		}
		if _, err := os.Lstat(other); !os.IsNotExist(err) {
			t.Fatal("symlink target must not be created")
		}
	})

	t.Run("refuses glob path", func(t *testing.T) {
		home, _, native, env := setup(t)
		globDir := filepath.Join(home, "tools*")
		if err := os.MkdirAll(globDir, 0o755); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(native)
		if err := os.WriteFile(filepath.Join(globDir, "codex"), b, 0o755); err != nil {
			t.Fatal(err)
		}
		env["PATH"] = globDir
		var out, errOut bytes.Buffer
		if code := runCodexProject([]string{"-y"}, &out, &errOut, env, home); code != 1 {
			t.Fatalf("expected 1, got %d", code)
		}
	})

	t.Run("never replaces differing profile", func(t *testing.T) {
		home, _, _, env := setup(t)
		profile := filepath.Join(home, ".codex", "project.config.toml")
		if err := os.WriteFile(profile, []byte("existing"), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errOut bytes.Buffer
		if code := runCodexProject([]string{"-y"}, &out, &errOut, env, home); code != 1 {
			t.Fatalf("expected 1, got %d", code)
		}
		got, _ := os.ReadFile(profile)
		if string(got) != "existing" {
			t.Fatalf("profile was overwritten: %q", string(got))
		}
	})

	t.Run("refuses cwd-contained and world-writable binaries", func(t *testing.T) {
		home, _, native, env := setup(t)
		var out, errOut bytes.Buffer
		if code := runCodexProject([]string{"-y"}, &out, &errOut, env, filepath.Join(home, ".local")); code != 1 {
			t.Fatalf("expected 1 for cwd-contained binary, got %d", code)
		}
		if err := os.Chmod(native, 0o777); err != nil {
			t.Fatal(err)
		}
		if code := runCodexProject([]string{"-y"}, &out, &errOut, env, home); code != 1 {
			t.Fatalf("expected 1 for world-writable binary, got %d", code)
		}
	})

	t.Run("refuses relative PATH and non-ELF binary", func(t *testing.T) {
		home, _, native, env := setup(t)
		var out, errOut bytes.Buffer
		env["PATH"] = "relative"
		if code := runCodexProject([]string{"-y"}, &out, &errOut, env, home); code != 1 {
			t.Fatalf("expected 1 for relative PATH, got %d", code)
		}
		env["PATH"] = filepath.Join(home, ".local", "bin")
		if err := os.WriteFile(native, []byte("not ELF"), 0o755); err != nil {
			t.Fatal(err)
		}
		if code := runCodexProject([]string{"-y"}, &out, &errOut, env, home); code != 1 {
			t.Fatalf("expected 1 for non-ELF, got %d", code)
		}
	})
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
