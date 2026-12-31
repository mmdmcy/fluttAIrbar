package hooks

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"fluttairbar/cli/internal/cliutil"
)

func testLocal(t *testing.T) cliutil.Local {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	return cliutil.Local{
		Home:       home,
		ConfigHome: filepath.Join(home, ".config"),
		DataHome:   filepath.Join(home, ".local", "share"),
		StateHome:  filepath.Join(home, ".local", "state"),
		Device:     "testbox",
	}
}

func TestHooksAddInstallReplaceRemoveAndBackup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are managed on Linux and macOS")
	}
	local := testLocal(t)

	// Make claude and agy present on this device.
	if err := os.MkdirAll(filepath.Join(local.Home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(local.Home, ".gemini", "config"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Pre-populate claude settings.json with unrelated setting and another hook.
	claudeSettings := filepath.Join(local.Home, ".claude", "settings.json")
	initialClaude := `{
  "model": "example-model",
  "hooks": {
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "echo existing"
          }
        ]
      }
    ]
  }
}
`
	if err := os.WriteFile(claudeSettings, []byte(initialClaude), 0o600); err != nil {
		t.Fatal(err)
	}

	// Create a hook collection.
	colDir := filepath.Join(local.Home, "myhooks")
	if err := os.MkdirAll(colDir, 0o755); err != nil {
		t.Fatal(err)
	}
	colTOML := `[[hook]]
name = "notify"
agent = "claude"
event = "Stop"
command = "sh {dir}/notify.sh"
timeout = 10
description = "Notify on stop"

[[hook]]
name = "guard"
agent = "agy"
event = "PreToolUse"
matcher = "run_command"
command = "sh {dir}/guard.sh"
description = "Guard shell commands"
`
	if err := os.WriteFile(filepath.Join(colDir, "hooks.toml"), []byte(colTOML), 0o644); err != nil {
		t.Fatal(err)
	}

	// hooks add -y --json
	var out, errOut bytes.Buffer
	opts, err := cliutil.ParseAgentOptions([]string{"add", "~/myhooks", "-y", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	if err := runWith(local, opts, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("add failed: %v", err)
	}
	var addRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &addRes); err != nil {
		t.Fatalf("invalid add JSON: %v\n%s", err, out.String())
	}
	if addRes["schema_version"] != HooksSchema || addRes["registered"] != true {
		t.Fatalf("unexpected add response: %+v", addRes)
	}

	// hooks status --json --with-text
	out.Reset()
	errOut.Reset()
	opts, _ = cliutil.ParseAgentOptions([]string{"--format", "json", "--with-text"})
	if err := runWith(local, opts, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("status failed: %v", err)
	}
	var statusRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &statusRes); err != nil {
		t.Fatalf("invalid status JSON: %v", err)
	}
	if statusRes["schema_version"] != HooksSchema {
		t.Fatalf("wrong schema_version: %v", statusRes["schema_version"])
	}
	if _, ok := statusRes["text"].(string); !ok {
		t.Fatalf("missing text field with --with-text")
	}

	// hooks install --all -n (dry run)
	out.Reset()
	errOut.Reset()
	opts, _ = cliutil.ParseAgentOptions([]string{"install", "--all", "-n", "--json"})
	err = runWith(local, opts, strings.NewReader(""), &out, &errOut)
	ce, ok := err.(*cliutil.CliError)
	if !ok || ce.Exit != 0 {
		t.Fatalf("expected dry-run exit 0, got %v", err)
	}
	if !strings.Contains(errOut.String(), "dry run, would:") {
		t.Fatalf("expected dry run message, got: %s", errOut.String())
	}

	// hooks install --all -y --json
	out.Reset()
	errOut.Reset()
	opts, _ = cliutil.ParseAgentOptions([]string{"install", "--all", "-y", "--json"})
	if err := runWith(local, opts, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("install failed: %v", err)
	}
	var doneRes map[string]any
	if err := json.Unmarshal(out.Bytes(), &doneRes); err != nil {
		t.Fatalf("invalid install JSON: %v", err)
	}
	if doneRes["added"] != float64(2) {
		t.Fatalf("expected 2 added, got %v", doneRes["added"])
	}

	// Check backup exists and preserves original mode.
	entries, err := os.ReadDir(filepath.Join(local.Home, ".claude"))
	if err != nil {
		t.Fatal(err)
	}
	foundBak := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "settings.json.bak-") {
			foundBak = true
			info, err := os.Stat(filepath.Join(local.Home, ".claude", e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("expected backup mode 0600, got %o", info.Mode().Perm())
			}
		}
	}
	if !foundBak {
		t.Fatalf("expected .bak-DATE copy of settings.json")
	}

	// Verify claude settings preserved unrelated fields and existing hook.
	data, err := os.ReadFile(claudeSettings)
	if err != nil {
		t.Fatal(err)
	}
	var claudeObj map[string]any
	if err := json.Unmarshal(data, &claudeObj); err != nil {
		t.Fatal(err)
	}
	if claudeObj["model"] != "example-model" {
		t.Fatalf("lost unrelated setting: %+v", claudeObj)
	}

	// Verify agy native format.
	agyPath := filepath.Join(local.Home, ".gemini", "config", "hooks.json")
	agyData, err := os.ReadFile(agyPath)
	if err != nil {
		t.Fatal(err)
	}
	var agyObj map[string]any
	if err := json.Unmarshal(agyData, &agyObj); err != nil {
		t.Fatal(err)
	}
	guardBlock, ok := agyObj["guard"].(map[string]any)
	if !ok {
		t.Fatalf("expected antigravity guard block, got %+v", agyObj)
	}
	preTool, ok := guardBlock["PreToolUse"].([]any)
	if !ok || len(preTool) != 1 {
		t.Fatalf("expected 1 PreToolUse group, got %+v", guardBlock)
	}

	// Change timeout in hooks.toml; install without --replace refuses, with --replace updates.
	colTOML2 := strings.Replace(colTOML, "timeout = 10", "timeout = 25", 1)
	if err := os.WriteFile(filepath.Join(colDir, "hooks.toml"), []byte(colTOML2), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	opts, _ = cliutil.ParseAgentOptions([]string{"install", "notify", "-y", "--json"})
	if err := runWith(local, opts, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("install without replace returned error: %v", err)
	}
	var refusePlan map[string]any
	if err := json.Unmarshal(out.Bytes(), &refusePlan); err != nil {
		t.Fatal(err)
	}
	if refused, _ := refusePlan["refused"].([]any); len(refused) != 1 {
		t.Fatalf("expected 1 refused, got %+v", refusePlan)
	}

	out.Reset()
	errOut.Reset()
	opts, _ = cliutil.ParseAgentOptions([]string{"install", "notify", "--replace", "-y", "--json"})
	if err := runWith(local, opts, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("install with replace failed: %v", err)
	}
	var repDone map[string]any
	if err := json.Unmarshal(out.Bytes(), &repDone); err != nil {
		t.Fatal(err)
	}
	if repDone["replaced"] != float64(1) {
		t.Fatalf("expected 1 replaced, got %+v", repDone)
	}

	// Remove both hooks.
	out.Reset()
	errOut.Reset()
	opts, _ = cliutil.ParseAgentOptions([]string{"remove", "notify", "guard", "-y", "--json"})
	if err := runWith(local, opts, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("remove failed: %v", err)
	}
	var remDone map[string]any
	if err := json.Unmarshal(out.Bytes(), &remDone); err != nil {
		t.Fatal(err)
	}
	if remDone["removed"] != float64(2) {
		t.Fatalf("expected 2 removed, got %+v", remDone)
	}

	// Existing unrelated hook must remain.
	data, _ = os.ReadFile(claudeSettings)
	if !strings.Contains(string(data), "echo existing") {
		t.Fatalf("unrelated hook was removed: %s", string(data))
	}
	// Agy block should be deleted once empty.
	agyData, _ = os.ReadFile(agyPath)
	if strings.Contains(string(agyData), "guard") {
		t.Fatalf("empty agy block was not removed: %s", string(agyData))
	}
}

func TestHooksRefusesDanglingSymlinkAndAgentFlag(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks are managed on Linux and macOS")
	}
	local := testLocal(t)
	if err := os.MkdirAll(filepath.Join(local.Home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(local.Home, ".claude", "settings.json")
	if err := os.Symlink(filepath.Join(local.Home, "does-not-exist.json"), link); err != nil {
		t.Fatal(err)
	}
	agents := readAgents(local, builtinAgents)
	found := false
	for _, a := range agents {
		if a.Agent.ID == "claude" {
			found = true
			if !strings.Contains(a.Error, "dangling symlink") {
				t.Fatalf("expected dangling symlink error, got %q", a.Error)
			}
		}
	}
	if !found {
		t.Fatal("claude agent missing from readAgents")
	}

	var out, errOut bytes.Buffer
	opts, _ := cliutil.ParseAgentOptions([]string{"--agent", "claude"})
	err := runWith(local, opts, strings.NewReader(""), &out, &errOut)
	ce, ok := err.(*cliutil.CliError)
	if !ok || ce.Exit != 64 {
		t.Fatalf("expected exit 64 for --agent, got %v", err)
	}
}

func TestHooksTrustFlowWithFakeAppServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hooks trust script test uses POSIX sh")
	}
	local := testLocal(t)
	codexDir := filepath.Join(local.Home, ".codex")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(codexDir, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("model = \"example\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hooksPath := filepath.Join(codexDir, "hooks.json")
	stateFile := filepath.Join(local.Home, "trusted.flag")

	// Minimal fake JSON-RPC server in POSIX sh.
	serverScript := filepath.Join(local.Home, "fake-server.sh")
	script := `#!/bin/sh
set -eu
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"id":1,"result":{"codexHome":"%s"}}\n' "$CODEX_HOME"
      ;;
    *'"method":"initialized"'*)
      ;;
    *'"method":"hooks/list"'*)
      if [ -f "` + stateFile + `" ]; then
        st="trusted"
      else
        st="untrusted"
      fi
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      printf '{"id":%s,"result":{"data":[{"hooks":[{"key":"k1","command":"echo hi","sourcePath":"%s/hooks.json","currentHash":"abc123","trustStatus":"%s"}]}]}}\n' "$id" "$CODEX_HOME" "$st"
      ;;
    *'"method":"config/batchWrite"'*)
      : > "` + stateFile + `"
      id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
      printf '{"id":%s,"result":{}}\n' "$id"
      ;;
  esac
done
`
	if err := os.WriteFile(serverScript, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hooksPath, []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo hi"}]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	trusted, bak, err := trustHooks(
		[]string{serverScript},
		local,
		hooksPath,
		map[string]bool{"echo hi": true},
		func(p string) string { return cliutil.UniqueBackupPath(p + ".bak-2026-12-31") },
	)
	if err != nil {
		t.Fatalf("trustHooks failed: %v", err)
	}
	if len(trusted) != 1 || trusted[0].Key != "k1" {
		t.Fatalf("unexpected trusted list: %+v", trusted)
	}
	if bak == "" {
		t.Fatal("expected config.toml backup path")
	}
	if _, err := os.Stat(bak); err != nil {
		t.Fatalf("backup not written: %v", err)
	}
}

func TestHooksDuplicateAndValidation(t *testing.T) {
	local := testLocal(t)
	c1 := filepath.Join(local.Home, "c1")
	c2 := filepath.Join(local.Home, "c2")
	_ = os.MkdirAll(c1, 0o755)
	_ = os.MkdirAll(c2, 0o755)
	_ = os.WriteFile(filepath.Join(c1, HooksFile), []byte(`[[hook]]
name = "dup"
agent = "claude"
event = "Stop"
command = "echo one"
`), 0o644)
	_ = os.WriteFile(filepath.Join(c2, HooksFile), []byte(`[[hook]]
name = "dup"
agent = "claude"
event = "Stop"
command = "echo two"
`), 0o644)

	cols := readCollections(local, []string{"~/c1", "~/c2"})
	if cols[0].State != "ok" {
		t.Fatalf("expected c1 ok, got %+v", cols[0])
	}
	if cols[1].State != "error" || !strings.Contains(cols[1].Error, "also in ~/c1") {
		t.Fatalf("expected duplicate error in c2, got %+v", cols[1])
	}
}
