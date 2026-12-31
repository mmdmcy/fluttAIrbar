package cliutil

import (
	"testing"
)

func TestParseTOMLAndFormat(t *testing.T) {
	src := `
# comment
collections = ["~/a", "~/b"]
instructions = "~/AGENTS.md"

[off]
codex = ["notetaker", "safe-yeet"]

[[agent]]
id = "custom"
dir = "~/.custom/skills"
loaded = 'Base directory: [^"\\]*'
`
	m, err := ParseTOML(src)
	if err != nil {
		t.Fatalf("ParseTOML: %v", err)
	}
	cols, err := TomlStrings(m["collections"], "collections")
	if err != nil || len(cols) != 2 || cols[0] != "~/a" {
		t.Fatalf("collections = %v (err=%v)", cols, err)
	}
	instr, err := TomlText(m["instructions"], "instructions")
	if err != nil || instr != "~/AGENTS.md" {
		t.Fatalf("instructions = %q (err=%v)", instr, err)
	}
	off := m["off"].(map[string]any)
	codexOff, err := TomlStrings(off["codex"], "off.codex")
	if err != nil || len(codexOff) != 2 || codexOff[0] != "notetaker" {
		t.Fatalf("codex off = %v (err=%v)", codexOff, err)
	}
	agents := m["agent"].([]map[string]any)
	if len(agents) != 1 || agents[0]["loaded"] != `Base directory: [^"\\]*` {
		t.Fatalf("agents = %+v", agents)
	}
}

func TestParseAgentOptions(t *testing.T) {
	opts, err := ParseAgentOptions([]string{"install", "--all", "--replace", "-y", "--format", "json", "--with-text", "--agent", "codex", "--settings", "-"})
	if err != nil {
		t.Fatalf("ParseAgentOptions: %v", err)
	}
	if !opts.All || !opts.Replace || !opts.Yes || !opts.JSON || !opts.WithText || opts.Agent != "codex" || opts.Settings != "-" {
		t.Fatalf("unexpected opts: %+v", opts)
	}
	if len(opts.Words) != 1 || opts.Words[0] != "install" {
		t.Fatalf("words = %v", opts.Words)
	}
}
