package skills

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"fluttairbar/cli/internal/cliutil"
)

// AgentDef describes one coding agent that reads SKILL.md folders.
type AgentDef struct {
	ID           string
	Name         string
	Dir          string
	Reads        []string
	Instructions string
	History      string
	Loaded       string
	Ask          []string
	Hooks        string
	HooksFormat  string
	HookTrust    []string
}

// AgentDefFromTOML parses one [[agent]] table from skills.toml.
func AgentDefFromTOML(table map[string]any) (AgentDef, error) {
	id, err := cliutil.TomlText(table["id"], "agent id")
	if err != nil {
		return AgentDef{}, err
	}
	name, err := cliutil.TomlText(table["name"], "agent "+id+" name")
	if err != nil {
		return AgentDef{}, err
	}
	dir, err := cliutil.TomlText(table["dir"], "agent "+id+" dir")
	if err != nil {
		return AgentDef{}, err
	}
	reads, err := cliutil.TomlStrings(table["reads"], "agent "+id+" reads")
	if err != nil {
		return AgentDef{}, err
	}
	instructions, err := cliutil.TomlText(table["instructions"], "agent "+id+" instructions")
	if err != nil {
		return AgentDef{}, err
	}
	history, err := cliutil.TomlText(table["history"], "agent "+id+" history")
	if err != nil {
		return AgentDef{}, err
	}
	loaded, err := cliutil.TomlText(table["loaded"], "agent "+id+" loaded")
	if err != nil {
		return AgentDef{}, err
	}
	ask, err := cliutil.TomlStrings(table["ask"], "agent "+id+" ask")
	if err != nil {
		return AgentDef{}, err
	}
	hooks, err := cliutil.TomlText(table["hooks"], "agent "+id+" hooks")
	if err != nil {
		return AgentDef{}, err
	}
	hooksFormat, err := cliutil.TomlText(table["hooks_format"], "agent "+id+" hooks_format")
	if err != nil {
		return AgentDef{}, err
	}
	hookTrust, err := cliutil.TomlStrings(table["hook_trust"], "agent "+id+" hook_trust")
	if err != nil {
		return AgentDef{}, err
	}
	return AgentDef{
		ID:           id,
		Name:         name,
		Dir:          dir,
		Reads:        reads,
		Instructions: instructions,
		History:      history,
		Loaded:       loaded,
		Ask:          ask,
		Hooks:        hooks,
		HooksFormat:  hooksFormat,
		HookTrust:    hookTrust,
	}, nil
}

// ToTOML formats the agent definition as TOML lines.
func (a AgentDef) ToTOML() []string {
	lines := []string{
		"[[agent]]",
		"id = " + cliutil.TomlString(a.ID),
		"name = " + cliutil.TomlString(a.Name),
		"dir = " + cliutil.TomlString(a.Dir),
	}
	if len(a.Reads) > 0 {
		lines = append(lines, "reads = "+cliutil.TomlStringList(a.Reads))
	}
	if a.Instructions != "" {
		lines = append(lines, "instructions = "+cliutil.TomlString(a.Instructions))
	}
	if a.History != "" {
		lines = append(lines, "history = "+cliutil.TomlString(a.History))
	}
	if len(a.Ask) > 0 {
		lines = append(lines, "ask = "+cliutil.TomlStringList(a.Ask))
	}
	if a.Loaded != "" {
		lines = append(lines, "loaded = "+cliutil.TomlString(a.Loaded))
	}
	if a.Hooks != "" {
		lines = append(lines, "hooks = "+cliutil.TomlString(a.Hooks))
	}
	if a.HooksFormat != "" {
		lines = append(lines, "hooks_format = "+cliutil.TomlString(a.HooksFormat))
	}
	if len(a.HookTrust) > 0 {
		lines = append(lines, "hook_trust = "+cliutil.TomlStringList(a.HookTrust))
	}
	return lines
}

// BuiltinAgents returns a fresh copy of the built-in coding agent table.
func BuiltinAgents() []AgentDef {
	return []AgentDef{
		{
			ID:           "claude",
			Name:         "Claude Code",
			Dir:          "~/.claude/skills",
			Instructions: "~/.claude/CLAUDE.md",
			History:      "~/.claude/projects",
			Ask: []string{
				"claude",
				"-p",
				"{question}",
				"--max-turns",
				"1",
				"--disallowedTools",
				"Bash,Read,Edit,Write,Grep,Glob,WebFetch,WebSearch,Task",
				"--no-session-persistence",
			},
			Loaded: `Base directory for this skill: [^"\\]*`,
			Hooks:  "~/.claude/settings.json",
		},
		{
			ID:           "codex",
			Name:         "Codex",
			Dir:          "~/.codex/skills",
			Instructions: "~/.codex/AGENTS.md",
			History:      "~/.codex/sessions",
			Ask: []string{
				"codex",
				"exec",
				"--ephemeral",
				"--skip-git-repo-check",
				"--sandbox",
				"read-only",
				"--output-last-message",
				"{out}",
				"{question}",
			},
			Loaded:    `(sed|cat|head|nl|less|bat|rg|Get-Content)[^"]{0,80}/skills/[A-Za-z0-9._-]+/SKILL\.md`,
			Hooks:     "~/.codex/hooks.json",
			HookTrust: []string{"codex", "app-server"},
		},
		{
			ID:           "opencode",
			Name:         "OpenCode",
			Dir:          "~/.config/opencode/skills",
			Reads:        []string{"~/.claude/skills"},
			Instructions: "~/.config/opencode/AGENTS.md",
		},
		{
			ID:           "pi",
			Name:         "Pi",
			Dir:          "~/.pi/agent/skills",
			Reads:        []string{"~/.agents/skills"},
			Instructions: "~/.pi/agent/AGENTS.md",
			History:      "~/.pi/agent/sessions",
			Loaded:       `"path":"[^"]*/skills/[A-Za-z0-9._-]+/SKILL\.md`,
		},
		{
			ID:   "cursor",
			Name: "Cursor Agent",
			Dir:  "~/.cursor/skills",
		},
		{
			ID:           "agy",
			Name:         "Antigravity",
			Dir:          "~/.gemini/config/skills",
			Reads:        []string{"~/.agents/skills"},
			Instructions: "~/.gemini/config/GEMINI.md",
			History:      "~/.gemini/antigravity-cli/brain",
			Loaded:       `"name":"read_file","args":\{[^}]*"Path":"(\\")?[^"]*/skills/[A-Za-z0-9._-]+/SKILL\.md`,
			Hooks:        "~/.gemini/config/hooks.json",
			HooksFormat:  "antigravity",
		},
	}
}

// SkillSettings holds the parsed contents of skills.toml.
type SkillSettings struct {
	Collections  []string
	Off          map[string][]string
	Instructions string
	Agents       []AgentDef
}

// ParseSettings parses skills.toml text.
func ParseSettings(text string) (*SkillSettings, error) {
	toml, err := cliutil.ParseTOML(text)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{
		"collections":  true,
		"off":          true,
		"instructions": true,
		"agent":        true,
	}
	var unknown []string
	for k := range toml {
		if !known[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return nil, &cliutil.TomlError{Msg: "unknown setting " + strings.Join(unknown, ", ")}
	}
	off := map[string][]string{}
	if rawOff, ok := toml["off"]; ok && rawOff != nil {
		tbl, ok := rawOff.(map[string]any)
		if !ok {
			return nil, &cliutil.TomlError{Msg: `off should be a table: [off] AGENT = ["SKILL"]`}
		}
		for k, v := range tbl {
			list, err := cliutil.TomlStrings(v, "off."+k)
			if err != nil {
				return nil, err
			}
			off[k] = list
		}
	}
	var agents []AgentDef
	if rawAgents, ok := toml["agent"]; ok && rawAgents != nil {
		list, ok := rawAgents.([]map[string]any)
		if !ok {
			return nil, &cliutil.TomlError{Msg: "agent should be [[agent]] tables"}
		}
		for _, tbl := range list {
			a, err := AgentDefFromTOML(tbl)
			if err != nil {
				return nil, err
			}
			agents = append(agents, a)
		}
	}
	collections, err := cliutil.TomlStrings(toml["collections"], "collections")
	if err != nil {
		return nil, err
	}
	instructions, err := cliutil.TomlText(toml["instructions"], "instructions")
	if err != nil {
		return nil, err
	}
	return &SkillSettings{
		Collections:  collections,
		Off:          off,
		Instructions: instructions,
		Agents:       agents,
	}, nil
}

// ToTOML serializes SkillSettings back to TOML.
func (s *SkillSettings) ToTOML() string {
	lines := []string{
		"# Collections of agent skills (folders of SKILL.md folders), home-relative so",
		"# the same list holds on every device. `fluttairbar-cli skills`.",
		"collections = " + cliutil.TomlStringList(s.Collections),
	}
	if s.Instructions != "" {
		lines = append(lines, "instructions = "+cliutil.TomlString(s.Instructions))
	}
	var offKeys []string
	for k, v := range s.Off {
		if len(v) > 0 {
			offKeys = append(offKeys, k)
		}
	}
	if len(offKeys) > 0 {
		slices.Sort(offKeys)
		lines = append(lines, "", "[off]")
		for _, k := range offKeys {
			lines = append(lines, k+" = "+cliutil.TomlStringList(s.Off[k]))
		}
	}
	for _, a := range s.Agents {
		lines = append(lines, "")
		lines = append(lines, a.ToTOML()...)
	}
	return strings.Join(lines, "\n") + "\n"
}

// AgentTable returns the built-in agents overlaid with settings [[agent]] entries.
func (s *SkillSettings) AgentTable() ([]AgentDef, error) {
	table := BuiltinAgents()
	for _, extra := range s.Agents {
		badRead := false
		for _, dir := range extra.Reads {
			if !cliutil.HomeFolder(dir) {
				badRead = true
				break
			}
		}
		if !cliutil.PlainName(extra.ID) ||
			!cliutil.HomeFolder(extra.Dir) ||
			badRead ||
			(extra.History != "" && !cliutil.HomeFolder(extra.History)) ||
			(extra.Hooks != "" && !cliutil.HomeFolder(extra.Hooks)) ||
			(extra.HooksFormat != "" && extra.HooksFormat != "claude" && extra.HooksFormat != "antigravity") ||
			(extra.Instructions != "" && !cliutil.HomeFolder(extra.Instructions)) {
			return nil, &cliutil.TomlError{
				Msg: fmt.Sprintf("agent %q needs a plain id and home-relative folders (~/...)", extra.ID),
			}
		}
		idx := slices.IndexFunc(table, func(a AgentDef) bool { return a.ID == extra.ID })
		if idx >= 0 {
			table[idx] = extra
		} else {
			table = append(table, extra)
		}
	}
	return table, nil
}

// SettingsStore reads and writes a settings file or reads from stdin ("-").
type SettingsStore struct {
	Local     cliutil.Local
	Given     string
	Name      string
	stdin     io.Reader
	stdinRead bool
	stdinText string
}

// NewSettingsStore builds a SettingsStore defaulting Name to "skills.toml".
func NewSettingsStore(local cliutil.Local, given, name string, in io.Reader) *SettingsStore {
	if name == "" {
		name = "skills.toml"
	}
	return &SettingsStore{
		Local: local,
		Given: given,
		Name:  name,
		stdin: in,
	}
}

// OwnPath returns this tool's default settings file path.
func (s *SettingsStore) OwnPath() string {
	return filepath.Join(s.Local.ConfigHome, "fluttairbar", s.Name)
}

// FromStdin reports whether settings come from standard input ("-").
func (s *SettingsStore) FromStdin() bool {
	return s.Given == "-"
}

// Path returns the effective settings path ("-" for stdin).
func (s *SettingsStore) Path() string {
	if s.Given != "" {
		return s.Given
	}
	return s.OwnPath()
}

// Exists reports whether the settings file exists (always true for stdin).
func (s *SettingsStore) Exists() bool {
	if s.FromStdin() {
		return true
	}
	_, err := os.Stat(s.Path())
	return err == nil
}

// Read returns the raw settings text, or "" if the file does not exist.
func (s *SettingsStore) Read() (string, error) {
	if s.FromStdin() {
		if !s.stdinRead {
			r := s.stdin
			if r == nil {
				r = os.Stdin
			}
			data, err := io.ReadAll(r)
			if err != nil {
				return "", err
			}
			s.stdinText = strings.ReplaceAll(string(data), "\r\n", "\n")
			s.stdinRead = true
		}
		return s.stdinText, nil
	}
	data, err := os.ReadFile(s.Path())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return string(data), nil
}

// Write atomically persists settings text to disk. Refuses stdin stores.
func (s *SettingsStore) Write(text string) error {
	if s.FromStdin() {
		return errors.New("these settings came from standard input; change them on the device they belong to")
	}
	return cliutil.WriteAtomically(s.Path(), text)
}

// LoadSettings loads and parses skills.toml from settingsPath (or stdin when "-").
func LoadSettings(local cliutil.Local, settingsPath string, stdin io.Reader) (*SettingsStore, *SkillSettings, error) {
	store := NewSettingsStore(local, settingsPath, "skills.toml", stdin)
	text, err := store.Read()
	if err != nil {
		return store, nil, err
	}
	cfg, err := ParseSettings(text)
	if err != nil {
		return store, nil, fmt.Errorf("%s: %w", store.Path(), err)
	}
	return store, cfg, nil
}
