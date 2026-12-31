package skills

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"fluttairbar/cli/internal/cliutil"
)

func setTestHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	}
}

func writeSkill(t *testing.T, colDir, name, headerName, desc string) {
	t.Helper()
	dir := filepath.Join(colDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: " + headerName + "\ndescription: " + desc + "\n---\nBody\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuiltinAgents(t *testing.T) {
	agents := BuiltinAgents()
	want := []string{"claude", "codex", "opencode", "pi", "cursor", "agy"}
	if len(agents) != len(want) {
		t.Fatalf("got %d builtin agents, want %d", len(agents), len(want))
	}
	for i, id := range want {
		if agents[i].ID != id {
			t.Errorf("agent[%d].ID = %q, want %q", i, agents[i].ID, id)
		}
	}
	// Check key overrides exist.
	if agents[1].HooksFormat != "" || len(agents[1].HookTrust) != 2 {
		t.Errorf("unexpected codex hook config: %+v", agents[1])
	}
	if agents[5].HooksFormat != "antigravity" {
		t.Errorf("agy HooksFormat = %q, want antigravity", agents[5].HooksFormat)
	}
	if len(agents[0].Ask) == 0 || len(agents[1].Ask) == 0 {
		t.Errorf("claude and codex must define ask templates")
	}
}

func TestSettingsParseRoundTripAndValidation(t *testing.T) {
	raw := `
collections = ["~/skills"]
instructions = "~/notes/AGENTS.md"

[off]
claude = ["beta", "alpha"]

[[agent]]
id = "custom"
name = "Custom Agent"
dir = "~/.custom/skills"
reads = ["~/.agents/skills"]
instructions = "~/.custom/AGENTS.md"
hooks = "~/.custom/hooks.json"
hooks_format = "claude"
`
	cfg, err := ParseSettings(raw)
	if err != nil {
		t.Fatalf("ParseSettings: %v", err)
	}
	table, err := cfg.AgentTable()
	if err != nil {
		t.Fatalf("AgentTable: %v", err)
	}
	foundCustom := false
	for _, a := range table {
		if a.ID == "custom" {
			foundCustom = true
		}
	}
	if !foundCustom {
		t.Fatal("custom agent missing from AgentTable")
	}
	out := cfg.ToTOML()
	reparsed, err := ParseSettings(out)
	if err != nil {
		t.Fatalf("reparse ToTOML: %v\n%s", err, out)
	}
	if reparsed.Instructions != "~/notes/AGENTS.md" || len(reparsed.Collections) != 1 || reparsed.Collections[0] != "~/skills" {
		t.Fatalf("unexpected round-trip: %+v", reparsed)
	}

	// Unknown setting rejected.
	if _, err := ParseSettings(`bogus = true`); err == nil {
		t.Fatal("expected error for unknown setting")
	}
	// Bad agent dir rejected.
	bad, err := ParseSettings("[[agent]]\nid = \"bad\"\nname = \"Bad\"\ndir = \"/etc/skills\"\n")
	if err != nil {
		t.Fatalf("ParseSettings bad: %v", err)
	}
	if _, err := bad.AgentTable(); err == nil {
		t.Fatal("expected error for non-home-relative dir")
	}
	// Bad hooks_format rejected.
	badFmt, err := ParseSettings("[[agent]]\nid = \"bad2\"\nname = \"Bad2\"\ndir = \"~/.bad/skills\"\nhooks_format = \"yaml\"\n")
	if err != nil {
		t.Fatalf("ParseSettings badFmt: %v", err)
	}
	if _, err := badFmt.AgentTable(); err == nil {
		t.Fatal("expected error for invalid hooks_format")
	}
}

func TestSkillProblems(t *testing.T) {
	if probs := SkillProblems("demo", "Useful demo skill", "demo", "---"); len(probs) != 0 {
		t.Fatalf("expected no problems, got %v", probs)
	}
	probs := SkillProblems("demo", "", "other", "# Heading")
	if len(probs) != 3 {
		t.Fatalf("expected 3 problems, got %v", probs)
	}
}

func TestSettingsCommandAndStdin(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)

	var out, errOut bytes.Buffer
	if code := Run([]string{"settings", "--json"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("settings missing exit %d: %s", code, errOut.String())
	}
	var res map[string]any
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if res["schema_version"] != SkillsSchema || res["exists"] != false || res["content"] != "" {
		t.Fatalf("unexpected settings response: %+v", res)
	}

	// From stdin
	out.Reset()
	errOut.Reset()
	stdin := strings.NewReader("collections = [\"~/skills\"]\n")
	if code := Run([]string{"settings", "--settings", "-", "--json"}, stdin, &out, &errOut); code != 0 {
		t.Fatalf("settings stdin exit %d: %s", code, errOut.String())
	}
	res = nil
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("invalid stdin json: %v", err)
	}
	if res["path"] != "-" || res["own"] != "-" || res["exists"] != true {
		t.Fatalf("unexpected stdin settings response: %+v", res)
	}
	// Writing stdin store is refused.
	local := cliutil.SystemLocal()
	store := NewSettingsStore(local, "-", "skills.toml", strings.NewReader(""))
	if err := store.Write("collections = []\n"); err == nil {
		t.Fatal("expected error writing stdin store")
	}
}

func TestFullWorkflowInstallPruneReplaceSwitchAndUsage(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)

	// Create collection with two active skills.
	col := filepath.Join(home, "skills")
	writeSkill(t, col, "alpha", "alpha", "Alpha skill")
	writeSkill(t, col, "beta", "beta", "Beta skill")

	// Create agent parent dirs so claude, codex, opencode are present.
	claudeDir := filepath.Join(home, ".claude")
	codexDir := filepath.Join(home, ".codex")
	opencodeDir := filepath.Join(home, ".config", "opencode")
	for _, d := range []string{
		filepath.Join(claudeDir, "skills"),
		filepath.Join(codexDir, "skills"),
		opencodeDir,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Put a real copy of beta in codex (should be left alone without --replace, moved with --replace).
	writeSkill(t, filepath.Join(codexDir, "skills"), "beta", "beta", "Local copy")

	// Put an external symlink and a retired symlink + dangling symlink in claude/skills.
	externalDir := filepath.Join(home, "external", "ext-skill")
	writeSkill(t, filepath.Join(home, "external"), "ext-skill", "ext-skill", "External")
	if err := cliutil.CreateLink(filepath.Join(claudeDir, "skills", "ext-skill"), externalDir, true); err != nil {
		t.Fatal(err)
	}
	retiredDir := filepath.Join(col, "retired-skill")
	if err := os.MkdirAll(retiredDir, 0o755); err != nil {
		t.Fatal(err)
	} // no SKILL.md -> retired
	if err := cliutil.CreateLink(filepath.Join(claudeDir, "skills", "retired-skill"), retiredDir, true); err != nil {
		t.Fatal(err)
	}
	if err := cliutil.CreateLink(filepath.Join(claudeDir, "skills", "gone-skill"), filepath.Join(col, "gone-skill"), true); err != nil {
		t.Fatal(err)
	}
	// Real copy of an unrelated skill in claude/skills (must NOT be pruned).
	writeSkill(t, filepath.Join(claudeDir, "skills"), "local-only", "local-only", "Local only")

	// Add a recent usage session for claude loading alpha (twice in one file -> counts as 1) and an old file (>30d -> 0).
	projDir := filepath.Join(claudeDir, "projects", "p1")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	recentLog := filepath.Join(projDir, "recent.jsonl")
	line := `{"msg":"Base directory for this skill: ` + filepath.ToSlash(filepath.Join(claudeDir, "skills", "alpha")) + `"}` + "\n"
	if err := os.WriteFile(recentLog, []byte(line+line), 0o644); err != nil {
		t.Fatal(err)
	}
	oldLog := filepath.Join(projDir, "old.jsonl")
	oldLine := `{"msg":"Base directory for this skill: ` + filepath.ToSlash(filepath.Join(claudeDir, "skills", "beta")) + `"}` + "\n"
	if err := os.WriteFile(oldLog, []byte(oldLine), 0o644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-40 * 24 * time.Hour)
	_ = os.Chtimes(oldLog, oldTime, oldTime)

	// Configure shared instructions file (missing first, then created).
	settingsPath := filepath.Join(home, ".config", "fluttairbar", "skills.toml")
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	tomlText := "collections = [\"~/skills\"]\ninstructions = \"~/notes/AGENTS.md\"\n"
	if err := os.WriteFile(settingsPath, []byte(tomlText), 0o644); err != nil {
		t.Fatal(err)
	}

	// Check status reports instructions_file_missing.
	var out, errOut bytes.Buffer
	if code := Run([]string{"--json"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("status exit %d: %s", code, errOut.String())
	}
	var report map[string]any
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if report["schema_version"] != SkillsSchema || report["status"] != "ok" {
		t.Fatalf("unexpected schema/status: %+v", report)
	}
	if report["instructions_file"] != "~/notes/AGENTS.md" || report["instructions_file_missing"] != true {
		t.Fatalf("expected missing instructions_file flag, got %v / %v", report["instructions_file"], report["instructions_file_missing"])
	}
	// Check usage count: alpha=1 for claude, beta=0 for claude.
	for _, raw := range report["skills"].([]any) {
		sk := raw.(map[string]any)
		used := sk["used"].(map[string]any)
		if sk["name"] == "alpha" && int(used["claude"].(float64)) != 1 {
			t.Errorf("alpha claude used = %v, want 1", used["claude"])
		}
		if sk["name"] == "beta" && int(used["claude"].(float64)) != 0 {
			t.Errorf("beta claude used = %v, want 0", used["claude"])
		}
	}

	// Now create shared instructions file.
	notesDir := filepath.Join(home, "notes")
	if err := os.MkdirAll(notesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notesDir, "AGENTS.md"), []byte("# Shared\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Put an existing file at ~/.claude/CLAUDE.md to test --replace.
	if err := os.WriteFile(filepath.Join(claudeDir, "CLAUDE.md"), []byte("# Old Claude\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Dry run exits 0 and makes no changes.
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"install", "--all", "-n", "--json"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("dry run exit %d: %s", code, errOut.String())
	}
	if _, err := os.Lstat(filepath.Join(claudeDir, "skills", "alpha")); err == nil {
		t.Fatal("dry run should not create links")
	}

	// Without -y in non-TTY exits 3.
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"install", "--all"}, nil, &out, &errOut); code != 3 {
		t.Fatalf("expected exit 3 without -y, got %d (%s)", code, errOut.String())
	}

	// Install --all -y (without --replace): links missing, prunes retired/dangling, leaves copies & external links alone.
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"install", "--all", "-y", "--json"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("install --all -y exit %d: %s\n%s", code, errOut.String(), out.String())
	}
	var done map[string]any
	if err := json.Unmarshal(out.Bytes(), &done); err != nil {
		t.Fatalf("unmarshal done: %v\n%s", err, out.String())
	}
	if int(done["unlinked"].(float64)) != 2 {
		t.Errorf("unlinked = %v, want 2 (retired-skill + gone-skill)", done["unlinked"])
	}
	if _, err := os.Lstat(filepath.Join(claudeDir, "skills", "retired-skill")); !os.IsNotExist(err) {
		t.Error("retired-skill symlink should have been pruned")
	}
	if _, err := os.Lstat(filepath.Join(claudeDir, "skills", "gone-skill")); !os.IsNotExist(err) {
		t.Error("gone-skill dangling symlink should have been pruned")
	}
	if _, err := os.Lstat(filepath.Join(claudeDir, "skills", "ext-skill")); err != nil {
		t.Error("external symlink must NOT be pruned")
	}
	if _, err := os.Stat(filepath.Join(claudeDir, "skills", "local-only", "SKILL.md")); err != nil {
		t.Error("local copy must NOT be pruned")
	}
	// opencode reads ~/.claude/skills so it should not have duplicate links created.
	if _, err := os.Lstat(filepath.Join(opencodeDir, "skills", "alpha")); err == nil {
		t.Error("opencode should read alpha via claude, not get a duplicate link")
	}
	// codex beta is still a real copy (not replaced yet).
	if _, _, isLink := cliutil.ReadLinkTarget(filepath.Join(codexDir, "skills", "beta")); isLink {
		t.Error("codex beta should remain a copy without --replace")
	}

	// Install --all --replace -y moves codex beta copy and ~/.claude/CLAUDE.md to retired/.
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"install", "--all", "--replace", "-y", "--json"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("install --replace exit %d: %s\n%s", code, errOut.String(), out.String())
	}
	if _, _, isLink := cliutil.ReadLinkTarget(filepath.Join(codexDir, "skills", "beta")); !isLink {
		t.Error("codex beta should now be a symlink")
	}
	if _, _, isLink := cliutil.ReadLinkTarget(filepath.Join(claudeDir, "CLAUDE.md")); !isLink {
		t.Error("claude CLAUDE.md should now be a symlink")
	}
	// Verify retired dir contains backups.
	retiredRoot := filepath.Join(home, ".local", "share", "fluttairbar", "retired")
	if _, err := os.Stat(retiredRoot); err != nil {
		t.Fatalf("retired backup directory missing: %v", err)
	}

	// Switch off alpha for claude -> removes link, records [off], notes opencode visibility.
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"off", "alpha", "--agent", "claude", "-y", "--json"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("off exit %d: %s\n%s", code, errOut.String(), out.String())
	}
	if _, err := os.Lstat(filepath.Join(claudeDir, "skills", "alpha")); !os.IsNotExist(err) {
		t.Error("alpha symlink should be removed by off")
	}

	// Re-link manually so we can verify `install --all` prunes a symlink that is [off].
	if err := cliutil.CreateLink(filepath.Join(claudeDir, "skills", "alpha"), filepath.Join(col, "alpha"), true); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"install", "--all", "-y", "--json"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("prune off exit %d: %s\n%s", code, errOut.String(), out.String())
	}
	if _, err := os.Lstat(filepath.Join(claudeDir, "skills", "alpha")); !os.IsNotExist(err) {
		t.Error("install --all should prune symlink switched off in skills.toml")
	}

	// Switch back on.
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"on", "alpha", "--agent", "claude", "-y"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("on exit %d: %s\n%s", code, errOut.String(), out.String())
	}
	if _, _, isLink := cliutil.ReadLinkTarget(filepath.Join(claudeDir, "skills", "alpha")); !isLink {
		t.Error("alpha should be linked again after on")
	}

	// Remove collection unregisters without touching files.
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"remove", "~/skills", "-y"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("remove exit %d: %s", code, errOut.String())
	}
	if _, err := os.Stat(filepath.Join(col, "alpha", "SKILL.md")); err != nil {
		t.Error("remove must not delete collection files")
	}
}

func TestAddAndErrors(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)

	col := filepath.Join(home, "my-skills")
	writeSkill(t, col, "one", "one", "First")

	var out, errOut bytes.Buffer
	if code := Run([]string{"add", "~/my-skills", "-y", "--json"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("add exit %d: %s", code, errOut.String())
	}
	// Adding an empty local dir fails.
	empty := filepath.Join(home, "empty-skills")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"add", "~/empty-skills", "-y"}, nil, &out, &errOut); code != 1 {
		t.Fatalf("expected exit 1 for empty dir, got %d", code)
	}
	// Unknown subcommand -> 64.
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"bogus"}, nil, &out, &errOut); code != 64 {
		t.Fatalf("expected exit 64, got %d", code)
	}
	// Rejects non-home path.
	local := cliutil.SystemLocal()
	if _, err := ResolveAddTarget(local, "/tmp/not-under-home"); err == nil {
		t.Fatal("expected error for non-home path")
	}
	// Parses git URL cleanly.
	target, err := ResolveAddTarget(local, "https://example.com/org/cool-skills.git")
	if err != nil || target.Path != "~/Documents/github/cool-skills" {
		t.Fatalf("unexpected URL target: %+v err=%v", target, err)
	}
}

func TestDuplicateSkillAcrossCollections(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)

	colA := filepath.Join(home, "col-a")
	colB := filepath.Join(home, "col-b")
	writeSkill(t, colA, "shared", "shared", "From A")
	writeSkill(t, colB, "shared", "shared", "From B")

	claudeSkills := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(claudeSkills, 0o755); err != nil {
		t.Fatal(err)
	}
	// Link specifically to col-b.
	if err := cliutil.CreateLink(filepath.Join(claudeSkills, "shared"), filepath.Join(colB, "shared"), true); err != nil {
		t.Fatal(err)
	}
	local := cliutil.SystemLocal()
	table := BuiltinAgents()
	probe := ProbeDevice(local, []string{"~/col-a", "~/col-b"}, table, "")
	rep := BuildReport(local.Device, []string{"~/col-a", "~/col-b"}, nil, "", table, probe, "")
	rows := rep["skills"].([]map[string]any)
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	for _, r := range rows {
		state := r["agents"].(map[string]string)["claude"]
		if r["collection"] == "~/col-b" && state != "linked" {
			t.Errorf("col-b state = %q, want linked", state)
		}
		if r["collection"] == "~/col-a" && !strings.HasPrefix(state, "link -> ") {
			t.Errorf("col-a state = %q, want link -> ...", state)
		}
	}
}
