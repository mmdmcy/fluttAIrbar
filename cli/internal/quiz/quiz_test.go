package quiz

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"fluttairbar/cli/internal/cliutil"
	"fluttairbar/cli/internal/skills"
)

func setQuizHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	}
}

func TestParseQuiz(t *testing.T) {
	text := "# comment\n\n? What is the commit style?\n= Capitalised imperative\n= imperative\n? Favorite color?\n= blue\n"
	qs, err := ParseQuiz(text)
	if err != nil {
		t.Fatalf("ParseQuiz: %v", err)
	}
	if len(qs) != 2 || len(qs[0].Accept) != 2 || qs[1].Accept[0] != "blue" {
		t.Fatalf("unexpected quiz: %+v", qs)
	}

	cases := []struct {
		name string
		text string
	}{
		{"answer before question", "= orphan\n"},
		{"echo in question", "? Say hello\n= hello\n"},
		{"bad prefix", "bad line\n"},
		{"missing answer", "? No answer\n"},
		{"empty", "# only comments\n\n"},
	}
	for _, tc := range cases {
		if _, err := ParseQuiz(tc.text); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestPassesAndAskArgs(t *testing.T) {
	if !Passes("It should be BLUE!", []string{"blue"}) {
		t.Error("expected case-insensitive match")
	}
	if Passes("red", []string{"blue", "green"}) {
		t.Error("expected mismatch")
	}
	args := AskArgs([]string{"tool", "--out", "{out}", "{question}"}, "Color?", "/tmp/a.txt")
	if args[2] != "/tmp/a.txt" || args[3] != QuizPrefix+"Color?" {
		t.Fatalf("unexpected args: %v", args)
	}
}

func TestRunQuizInjected(t *testing.T) {
	home := t.TempDir()
	notes := filepath.Join(home, "notes")
	if err := os.MkdirAll(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes, "quiz.txt"), []byte("? Capital of France?\n= Paris\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{".claude", ".codex"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	local := cliutil.Local{Home: home, Device: "testbox"}
	cfg := &skills.SkillSettings{Instructions: "~/notes/AGENTS.md"}

	report, err := RunQuiz(local, cfg, "", func(agent skills.AgentDef, q Question) map[string]any {
		ans := "Paris"
		if agent.ID == "codex" {
			ans = "Lyon"
		}
		return map[string]any{
			"agent":    agent.ID,
			"question": q.Question,
			"passed":   Passes(ans, q.Accept),
			"answer":   ans,
		}
	})
	if err != nil {
		t.Fatalf("RunQuiz: %v", err)
	}
	if report["schema_version"] != QuizSchema || report["failed"] != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
	text := TextQuiz(report)
	if !strings.Contains(text, "pass claude") || !strings.Contains(text, "FAIL codex") || !strings.Contains(text, "1 of 2 answered") {
		t.Fatalf("unexpected text output:\n%s", text)
	}

	// Filtering to claude only passes.
	only, err := RunQuiz(local, cfg, "claude", func(agent skills.AgentDef, q Question) map[string]any {
		return map[string]any{"agent": agent.ID, "question": q.Question, "passed": true, "answer": "Paris"}
	})
	if err != nil {
		t.Fatalf("RunQuiz --agent claude: %v", err)
	}
	if only["failed"] != 0 || len(only["results"].([]map[string]any)) != 1 {
		t.Fatalf("unexpected filtered report: %+v", only)
	}
}

func TestRunCLIWithFakeAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sh helper script")
	}
	home := t.TempDir()
	setQuizHome(t, home)

	notes := filepath.Join(home, "notes")
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes, "AGENTS.md"), []byte("rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes, "quiz.txt"), []byte("? Secret code?\n= amber\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Fake agent that writes to stdout.
	fake := filepath.Join(bin, "fake-agent")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho AMBER\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Fake agent that writes to {out}.
	fakeOut := filepath.Join(bin, "fake-out")
	if err := os.WriteFile(fakeOut, []byte("#!/bin/sh\nprintf 'wrong' > \"$1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	settingsPath := filepath.Join(home, ".config", "fluttairbar", "skills.toml")
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	toml := `
instructions = "~/notes/AGENTS.md"

[[agent]]
id = "claude"
name = "Claude Fake"
dir = "~/.claude/skills"
ask = ["fake-agent", "{question}"]
`
	if err := os.WriteFile(settingsPath, []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	if code := Run([]string{"--json"}, nil, &out, &errOut); code != 0 {
		t.Fatalf("quiz pass exit %d: %s\n%s", code, errOut.String(), out.String())
	}
	var report map[string]any
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if report["schema_version"] != QuizSchema || int(report["failed"].(float64)) != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}

	// Extra positional arg -> 64.
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"extra"}, nil, &out, &errOut); code != 64 {
		t.Fatalf("expected exit 64, got %d", code)
	}

	// Test {out} template failing with exit 1.
	tomlFail := `
instructions = "~/notes/AGENTS.md"

[[agent]]
id = "claude"
name = "Claude Out"
dir = "~/.claude/skills"
ask = ["fake-out", "{out}", "{question}"]
`
	if err := os.WriteFile(settingsPath, []byte(tomlFail), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errOut.Reset()
	if code := Run([]string{"--agent", "claude"}, nil, &out, &errOut); code != 1 {
		t.Fatalf("expected exit 1 on failed answer, got %d (%s)", code, out.String())
	}
	if !strings.Contains(out.String(), "FAIL claude") {
		t.Errorf("expected FAIL line in output:\n%s", out.String())
	}
}
