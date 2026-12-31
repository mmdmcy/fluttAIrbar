package hooks

import (
	"fmt"
	"os"
	"path/filepath"

	"fluttairbar/cli/internal/cliutil"
)

// AgentDef holds the fields of an agent entry relevant to hook management.
type AgentDef struct {
	ID           string
	Name         string
	Dir          string
	Reads        []string
	Instructions string
	History      string
	Hooks        string
	HooksFormat  string
	HookTrust    []string
}

var builtinAgents = []AgentDef{
	{
		ID:           "claude",
		Name:         "Claude Code",
		Dir:          "~/.claude/skills",
		Instructions: "~/.claude/CLAUDE.md",
		History:      "~/.claude/projects",
		Hooks:        "~/.claude/settings.json",
	},
	{
		ID:           "codex",
		Name:         "Codex",
		Dir:          "~/.codex/skills",
		Instructions: "~/.codex/AGENTS.md",
		History:      "~/.codex/sessions",
		Hooks:        "~/.codex/hooks.json",
		HookTrust:    []string{"codex", "app-server"},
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
		Hooks:        "~/.gemini/config/hooks.json",
		HooksFormat:  "antigravity",
	},
}

func loadAgentTable(local cliutil.Local) ([]AgentDef, error) {
	table := make([]AgentDef, len(builtinAgents))
	copy(table, builtinAgents)

	skillsPath := filepath.Join(local.ConfigHome, "fluttairbar", "skills.toml")
	data, err := os.ReadFile(skillsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return table, nil
		}
		return nil, fmt.Errorf("%s: %w", skillsPath, err)
	}
	parsed, err := cliutil.ParseTOML(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", skillsPath, err)
	}
	for k := range parsed {
		switch k {
		case "collections", "off", "instructions", "agent":
		default:
			return nil, fmt.Errorf("%s: unknown setting %s", skillsPath, k)
		}
	}
	rawAgents, exists := parsed["agent"]
	if !exists || rawAgents == nil {
		return table, nil
	}
	agentTables, ok := rawAgents.([]map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: agent should be [[agent]] tables", skillsPath)
	}
	for _, tbl := range agentTables {
		def, err := parseAgentDef(tbl)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", skillsPath, err)
		}
		if err := validateAgentDef(def); err != nil {
			return nil, fmt.Errorf("%s: %w", skillsPath, err)
		}
		replaced := false
		for i := range table {
			if table[i].ID == def.ID {
				table[i] = def
				replaced = true
				break
			}
		}
		if !replaced {
			table = append(table, def)
		}
	}
	return table, nil
}

func parseAgentDef(tbl map[string]any) (AgentDef, error) {
	id, err := cliutil.TomlText(tbl["id"], "agent id")
	if err != nil {
		return AgentDef{}, err
	}
	name, err := cliutil.TomlText(tbl["name"], "agent "+id+" name")
	if err != nil {
		return AgentDef{}, err
	}
	dir, err := cliutil.TomlText(tbl["dir"], "agent "+id+" dir")
	if err != nil {
		return AgentDef{}, err
	}
	reads, err := cliutil.TomlStrings(tbl["reads"], "agent "+id+" reads")
	if err != nil {
		return AgentDef{}, err
	}
	instructions, err := cliutil.TomlText(tbl["instructions"], "agent "+id+" instructions")
	if err != nil {
		return AgentDef{}, err
	}
	history, err := cliutil.TomlText(tbl["history"], "agent "+id+" history")
	if err != nil {
		return AgentDef{}, err
	}
	// Validate optional skill-only fields without storing them.
	if _, err := cliutil.TomlText(tbl["loaded"], "agent "+id+" loaded"); err != nil {
		return AgentDef{}, err
	}
	if _, err := cliutil.TomlStrings(tbl["ask"], "agent "+id+" ask"); err != nil {
		return AgentDef{}, err
	}
	hooksPath, err := cliutil.TomlText(tbl["hooks"], "agent "+id+" hooks")
	if err != nil {
		return AgentDef{}, err
	}
	hooksFormat, err := cliutil.TomlText(tbl["hooks_format"], "agent "+id+" hooks_format")
	if err != nil {
		return AgentDef{}, err
	}
	hookTrust, err := cliutil.TomlStrings(tbl["hook_trust"], "agent "+id+" hook_trust")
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
		Hooks:        hooksPath,
		HooksFormat:  hooksFormat,
		HookTrust:    hookTrust,
	}, nil
}

func validateAgentDef(def AgentDef) error {
	if !cliutil.PlainName(def.ID) || !cliutil.HomeFolder(def.Dir) {
		return fmt.Errorf(`agent "%s" needs a plain id and home-relative folders (~/...)`, def.ID)
	}
	for _, r := range def.Reads {
		if !cliutil.HomeFolder(r) {
			return fmt.Errorf(`agent "%s" needs a plain id and home-relative folders (~/...)`, def.ID)
		}
	}
	if def.History != "" && !cliutil.HomeFolder(def.History) {
		return fmt.Errorf(`agent "%s" needs a plain id and home-relative folders (~/...)`, def.ID)
	}
	if def.Hooks != "" && !cliutil.HomeFolder(def.Hooks) {
		return fmt.Errorf(`agent "%s" needs a plain id and home-relative folders (~/...)`, def.ID)
	}
	if def.HooksFormat != "" && def.HooksFormat != "claude" && def.HooksFormat != "antigravity" {
		return fmt.Errorf(`agent "%s" needs a plain id and home-relative folders (~/...)`, def.ID)
	}
	if def.Instructions != "" && !cliutil.HomeFolder(def.Instructions) {
		return fmt.Errorf(`agent "%s" needs a plain id and home-relative folders (~/...)`, def.ID)
	}
	return nil
}
