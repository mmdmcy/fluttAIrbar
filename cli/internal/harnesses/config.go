package harnesses

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const maxConfigPreviewBytes = 256 * 1024

// Environment resolves standard harness config directories for one device.
type Environment struct {
	Home                  string
	ConfigHome            string
	DataHome              string
	PiDirectory           string
	CodexHome             string
	GrokConfigPath        string
	AppData               string
	LocalAppData          string
	IsWindows             bool
	IsMacOS               bool
	ClaudeConfigDirectory string
}

// SystemEnvironment reads standard environment variables for the current host.
func SystemEnvironment() Environment {
	home := os.Getenv("HOME")
	if home == "" {
		home = os.Getenv("USERPROFILE")
	}
	if home == "" {
		if drive, path := os.Getenv("HOMEDRIVE"), os.Getenv("HOMEPATH"); drive != "" && path != "" {
			home = drive + path
		}
	}
	isWin := runtime.GOOS == "windows"
	appData := os.Getenv("APPDATA")
	localAppData := os.Getenv("LOCALAPPDATA")

	configHome := os.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		if isWin && appData != "" {
			configHome = appData
		} else {
			configHome = filepath.Join(home, ".config")
		}
	}
	dataHome := os.Getenv("XDG_DATA_HOME")
	if dataHome == "" {
		if isWin && localAppData != "" {
			dataHome = localAppData
		} else {
			dataHome = filepath.Join(home, ".local", "share")
		}
	}
	piDir := os.Getenv("PI_CODING_AGENT_DIR")
	if piDir == "" {
		piDir = filepath.Join(home, ".pi", "agent")
	}
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	if appData == "" && isWin {
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	if localAppData == "" && isWin {
		localAppData = filepath.Join(home, "AppData", "Local")
	}
	return Environment{
		Home:                  home,
		ConfigHome:            configHome,
		DataHome:              dataHome,
		PiDirectory:           piDir,
		CodexHome:             codexHome,
		GrokConfigPath:        os.Getenv("GROK_CONFIG_PATH"),
		AppData:               appData,
		LocalAppData:          localAppData,
		IsWindows:             isWin,
		IsMacOS:               runtime.GOOS == "darwin",
		ClaudeConfigDirectory: os.Getenv("CLAUDE_CONFIG_DIR"),
	}
}

func (e Environment) claudeDirectory() string {
	if e.ClaudeConfigDirectory != "" {
		return e.ClaudeConfigDirectory
	}
	if e.Home == "" {
		return ""
	}
	return filepath.Join(e.Home, ".claude")
}

func (e Environment) claudeGlobalConfigPath() string {
	if e.ClaudeConfigDirectory != "" {
		return filepath.Join(e.ClaudeConfigDirectory, ".claude.json")
	}
	if e.Home == "" {
		return ""
	}
	return filepath.Join(e.Home, ".claude.json")
}

// Resolve expands a config path template, returning ok=false if a required
// placeholder is unset.
func (e Environment) Resolve(tmpl string) (string, bool) {
	values := map[string]string{
		"home":               e.Home,
		"configHome":         e.ConfigHome,
		"dataHome":           e.DataHome,
		"piDir":              e.PiDirectory,
		"codexHome":          e.CodexHome,
		"grokConfigPath":     e.GrokConfigPath,
		"appData":            e.AppData,
		"localAppData":       e.LocalAppData,
		"claudeDir":          e.claudeDirectory(),
		"claudeGlobalConfig": e.claudeGlobalConfigPath(),
	}
	result := tmpl
	for k, v := range values {
		token := "{" + k + "}"
		if v == "" {
			if strings.Contains(result, token) {
				return "", false
			}
			continue
		}
		result = strings.ReplaceAll(result, token, v)
	}
	if strings.Contains(result, "{") {
		return "", false
	}
	if strings.HasPrefix(result, "~/") {
		result = filepath.Join(e.Home, filepath.FromSlash(strings.TrimPrefix(result, "~/")))
	}
	return filepath.Clean(result), true
}

// InspectConfigs inspects a harness's configured files without ever printing
// sensitive file contents or secrets.
func InspectConfigs(def Definition, env Environment) []ConfigFile {
	seen := map[string]bool{}
	files := make([]ConfigFile, 0, len(def.Configs))
	for _, spec := range def.Configs {
		path, ok := env.Resolve(spec.PathTemplate)
		if !ok || seen[path] {
			continue
		}
		seen[path] = true
		files = append(files, inspectConfigFile(spec, path))
	}
	return files
}

func inspectConfigFile(spec ConfigSpec, path string) ConfigFile {
	info, err := os.Stat(path)
	if err != nil {
		return ConfigFile{
			Label:     spec.Label,
			Path:      path,
			Sensitive: spec.Sensitive,
			Exists:    false,
		}
	}
	if info.IsDir() {
		s := summarizeDirectory(path)
		return ConfigFile{
			Label:     spec.Label,
			Path:      path,
			Sensitive: spec.Sensitive,
			Exists:    true,
			Summary:   &s,
		}
	}
	if spec.Sensitive {
		s := "Present · contents hidden"
		return ConfigFile{
			Label:     spec.Label,
			Path:      path,
			Sensitive: true,
			Exists:    true,
			Summary:   &s,
		}
	}
	if info.Size() > maxConfigPreviewBytes {
		s := "Present · preview skipped for large file"
		return ConfigFile{
			Label:     spec.Label,
			Path:      path,
			Sensitive: false,
			Exists:    true,
			Summary:   &s,
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		s := "Present · could not inspect"
		return ConfigFile{
			Label:     spec.Label,
			Path:      path,
			Sensitive: false,
			Exists:    true,
			Summary:   &s,
		}
	}
	s := summarizeConfig(string(raw))
	return ConfigFile{
		Label:     spec.Label,
		Path:      path,
		Sensitive: false,
		Exists:    true,
		Summary:   &s,
	}
}

func summarizeDirectory(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "Folder · could not list"
	}
	count := 0
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") {
			count++
		}
	}
	if count == 1 {
		return "Folder · 1 entry"
	}
	return fmt.Sprintf("Folder · %d entries", count)
}

var (
	configSettingRe = regexp.MustCompile(`(?im)["']?(provider|defaultProvider|model|defaultModel|modelId|baseUrl|base_url)["']?\s*[:=]\s*["']?([^"'\s,}]+)`)
	secretValueRe   = regexp.MustCompile(`(?i)(token|api[_-]?key|secret|password)=`)
)

func summarizeConfig(contents string) string {
	lower := strings.ToLower(contents)
	var parts []string
	if strings.Contains(lower, "openrouter") {
		parts = append(parts, "OpenRouter referenced")
	}
	if strings.Contains(lower, "stealth/ox-alpha") {
		parts = append(parts, "Ox Alpha selected")
	}
	if strings.Contains(lower, "thinkingmachines/inkling-small:free") {
		parts = append(parts, "Inkling Small :free selected")
	}
	if strings.Contains(lower, "thinkingmachines/inkling:free") {
		parts = append(parts, "Inkling :free selected")
	}
	if strings.Contains(lower, "openrouter") && strings.Contains(lower, ":free") {
		parts = append(parts, "agentic harness required for some :free routes")
	}

	seen := map[string]bool{}
	for _, match := range configSettingRe.FindAllStringSubmatch(contents, -1) {
		key := match[1]
		val := match[2]
		if val == "{" || val == "[" {
			continue
		}
		item := key + ": " + safeConfigValue(val)
		lowerItem := strings.ToLower(item)
		if !seen[lowerItem] {
			seen[lowerItem] = true
			parts = append(parts, item)
		}
		if len(parts) >= 5 {
			break
		}
	}
	if len(parts) == 0 {
		return "Present"
	}
	return strings.Join(parts, " · ")
}

func safeConfigValue(val string) string {
	norm := strings.TrimSpace(val)
	if secretValueRe.MatchString(norm) {
		return "[redacted]"
	}
	if len(norm) > 80 {
		return norm[:77] + "…"
	}
	return norm
}
