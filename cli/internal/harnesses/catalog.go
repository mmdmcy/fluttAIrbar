package harnesses

// Catalog returns the allowlisted harness definitions matching HarnessCatalog.definitions order.
func Catalog() []Definition {
	return []Definition{
		{
			ID:             "openclaw",
			DisplayName:    "OpenClaw",
			Executable:     "openclaw-status",
			VersionArgs:    []string{"status"},
			UpdateArgs:     []string{},
			UpdateSource:   SourceOfficialChannel,
			Configs:        []ConfigSpec{},
			SupportsUpdate: false,
			StatusOutput:   true,
			Description:    "Read-only status from the local OpenClaw adapter.",
		},
		{
			ID:           "pi",
			DisplayName:  "Pi coding agent",
			Executable:   "pi",
			VersionArgs:  []string{"--version"},
			UpdateArgs:   []string{"update", "--self"},
			UpdateSource: SourceNPM,
			NPMPackages: []string{
				"@earendil-works/pi-coding-agent",
				"@mariozechner/pi-coding-agent",
			},
			Configs: []ConfigSpec{
				{Label: "Settings", PathTemplate: "{piDir}/settings.json"},
				{Label: "Model catalog", PathTemplate: "{piDir}/models.json"},
				{Label: "Credentials", PathTemplate: "{piDir}/auth.json", Sensitive: true},
			},
			SupportsUpdate: true,
			Description:    "OpenRouter/provider and model settings live in Pi settings.",
		},
		{
			ID:           "codex",
			DisplayName:  "Codex CLI",
			Executable:   "codex",
			VersionArgs:  []string{"--version"},
			UpdateArgs:   []string{"update"},
			UpdateSource: SourceNPM,
			NPMPackage:   "@openai/codex",
			Configs: []ConfigSpec{
				{Label: "Settings", PathTemplate: "{codexHome}/config.toml"},
				{Label: "Credentials", PathTemplate: "{codexHome}/auth.json", Sensitive: true},
			},
			SupportsUpdate:         true,
			UpdateWithNPMGlobal:    true,
			NPMMinReleaseAgeExempt: true,
			DaemonVersionArgs:      []string{"app-server", "daemon", "version"},
			Description:            "Codex uses config.toml for model, sandbox, and MCP settings.",
		},
		{
			ID:           "claude",
			DisplayName:  "Claude Code",
			Executable:   "claude",
			VersionArgs:  []string{"--version"},
			UpdateArgs:   []string{"update"},
			UpdateSource: SourceOfficialChannel,
			ReleaseChannel: &ReleaseChannel{
				URLTemplate:          "https://downloads.claude.ai/claude-code-releases/{channel}",
				Channels:             []string{"latest", "stable"},
				SettingsPathTemplate: "{claudeDir}/settings.json",
				SettingsKey:          "autoUpdatesChannel",
			},
			NPMPackage: "@anthropic-ai/claude-code",
			Configs: []ConfigSpec{
				{Label: "Settings", PathTemplate: "{claudeDir}/settings.json"},
				{Label: "User instructions", PathTemplate: "{claudeDir}/CLAUDE.md"},
				{Label: "Skills", PathTemplate: "{claudeDir}/skills"},
				{Label: "Global state", PathTemplate: "{claudeGlobalConfig}", Sensitive: true},
				{Label: "Credentials", PathTemplate: "{claudeDir}/.credentials.json", Sensitive: true},
			},
			SupportsUpdate:         true,
			UpdateWithNPMGlobal:    true,
			NPMMinReleaseAgeExempt: true,
			Description:            "The native install updates itself through Anthropic's official channel; npm installs follow the npm release-age gate.",
		},
		{
			ID:           "grok",
			DisplayName:  "Grok Build",
			Executable:   "grok",
			VersionArgs:  []string{"--version"},
			UpdateArgs:   []string{"update", "--stable"},
			CheckArgs:    []string{"update", "--check", "--json"},
			UpdateSource: SourceOfficialChannel,
			Configs: []ConfigSpec{
				{Label: "Settings", PathTemplate: "{grokConfigPath}"},
				{Label: "Default settings", PathTemplate: "{home}/.grok/config.toml"},
				{Label: "Credentials", PathTemplate: "{home}/.grok/auth.json", Sensitive: true},
			},
			SupportsUpdate: true,
			Description:    "Grok Build reads config.toml and can route models through OpenRouter.",
		},
		{
			ID:           "cursor-agent",
			DisplayName:  "Cursor Agent",
			Executable:   "cursor-agent",
			VersionArgs:  []string{"--version"},
			UpdateArgs:   []string{"update"},
			UpdateSource: SourceOfficialChannel,
			Configs: []ConfigSpec{
				{Label: "CLI settings", PathTemplate: "{home}/.cursor/cli-config.json"},
				{Label: "Credentials", PathTemplate: "{configHome}/cursor/auth.json", Sensitive: true},
				{Label: "App state", PathTemplate: "{configHome}/Cursor/User/globalStorage/state.vscdb", Sensitive: true},
			},
			SupportsUpdate: false,
			Description:    "Cursor Agent keeps CLI preferences separate from app credentials.",
		},
		{
			ID:           "opencode",
			DisplayName:  "OpenCode",
			Executable:   "opencode",
			VersionArgs:  []string{"--version"},
			UpdateArgs:   []string{"upgrade"},
			UpdateSource: SourceNPM,
			NPMPackage:   "opencode-ai",
			Configs: []ConfigSpec{
				{Label: "Settings", PathTemplate: "{configHome}/opencode/opencode.json"},
				{Label: "Package plugins", PathTemplate: "{configHome}/opencode/package.json"},
				{Label: "Credentials", PathTemplate: "{dataHome}/opencode/auth.json", Sensitive: true},
			},
			SupportsUpdate:         true,
			UpdatePackageInPlace:   true,
			NPMMinReleaseAgeExempt: true,
			Description:            "OpenCode provider/model configuration lives in opencode.json.",
		},
		{
			ID:                "fx",
			DisplayName:       "fx (Vercel Labs)",
			Executable:        "fx",
			VersionArgs:       []string{"--version"},
			UpdateArgs:        []string{"upgrade", "--channel", "stable"},
			UpdateSource:      SourceGitHubRelease,
			ReleaseRepository: "vercel-labs/fx",
			Configs: []ConfigSpec{
				{Label: "Settings", PathTemplate: "{home}/.fx/settings.json"},
				{Label: "Credentials", PathTemplate: "{home}/.fx/auth.json", Sensitive: true},
			},
			SupportsUpdate: true,
			Description:    "Vercel Labs fx is a native agent with its own release channel.",
		},
		{
			ID:           "ori",
			DisplayName:  "Ori harness launcher",
			Executable:   "ori",
			VersionArgs:  []string{"version", "--json"},
			UpdateArgs:   []string{"update", "--stable"},
			UpdateSource: SourceOfficialChannel,
			CheckArgs:    []string{"update", "--check", "--json"},
			Configs: []ConfigSpec{
				{Label: "Settings", PathTemplate: "{home}/.ori/config.json"},
				{Label: "Pi model catalog", PathTemplate: "{home}/.ori/pi-agent/models.json"},
				{Label: "Credentials", PathTemplate: "{home}/.ori/credentials.json", Sensitive: true},
			},
			SupportsUpdate: true,
			Description:    "Ori launches other harnesses with OpenRouter settings and credentials; it is not a standalone agent.",
		},
		{
			ID:             "zcode",
			DisplayName:    "ZCode",
			Executable:     "zcode",
			VersionArgs:    []string{"--version"},
			UpdateArgs:     []string{},
			UpdateSource:   SourceOfficialChannel,
			SupportsUpdate: false,
			Configs: []ConfigSpec{
				{Label: "CLI settings", PathTemplate: "{home}/.zcode/cli/config.json"},
				{Label: "Runtime settings", PathTemplate: "{home}/.zcode/v2/config.json"},
			},
			Description: "ZCode is configured for Z.AI directly and has no safe built-in updater command.",
		},
		{
			ID:           "agy",
			DisplayName:  "Antigravity CLI",
			Executable:   "agy",
			VersionArgs:  []string{"--version"},
			UpdateArgs:   []string{"update"},
			UpdateSource: SourceOfficialChannel,
			Configs: []ConfigSpec{
				{Label: "Settings", PathTemplate: "{home}/.gemini/antigravity-cli/settings.json"},
				{Label: "User instructions", PathTemplate: "{home}/.gemini/config/GEMINI.md"},
				{Label: "Hooks", PathTemplate: "{home}/.gemini/config/hooks.json"},
				{Label: "MCP config", PathTemplate: "{home}/.gemini/config/mcp_config.json"},
				{Label: "Credentials", PathTemplate: "{home}/.gemini/antigravity-cli/antigravity-oauth-token-unified", Sensitive: true},
			},
			SupportsUpdate: true,
			Description:    "Antigravity CLI stores settings and credentials under ~/.gemini/antigravity-cli and shared config under ~/.gemini/config.",
		},
	}
}

// CatalogIDs returns the allowlisted harness IDs matching HarnessCatalog.definitions order.
func CatalogIDs() []string {
	defs := Catalog()
	ids := make([]string, len(defs))
	for i, d := range defs {
		ids[i] = d.ID
	}
	return ids
}
