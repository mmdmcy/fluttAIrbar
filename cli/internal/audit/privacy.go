package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"fluttairbar/cli/internal/cliutil"
)

const (
	privacySchema        = "fluttairbar.privacy.v1"
	maxPrivacyConfigSize = 512 * 1024
	maxLauncherSize      = 64 * 1024
)

var privacySwitches = []string{
	"DO_NOT_TRACK",
	"DSH_TELEMETRY_DISABLED",
	"DSH_TELEMETRY_MODE",
	"KIMI_DISABLE_TELEMETRY",
	"OTEL_SDK_DISABLED",
	"OPENCODE_DISABLE_AUTOUPDATE",
	"OPENCODE_DISABLE_MODELS_FETCH",
	"PI_OFFLINE",
	"PI_TELEMETRY",
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC",
	"DISABLE_TELEMETRY",
	"DISABLE_ERROR_REPORTING",
}

var allowedPrivacyValues = map[string]bool{
	"1":             true,
	"0":             true,
	"true":          true,
	"false":         true,
	"FEEDBACK_ONLY": true,
	"DISABLED":      true,
	"none":          true,
	"save-all":      true,
	"off":           true,
}

var codexKeys = []string{
	"analytics.enabled",
	"feedback.enabled",
	"otel.metrics_exporter",
	"otel.exporter",
	"otel.trace_exporter",
	"otel.log_user_prompt",
	"history.persistence",
}

var codexRootAllow = map[string]map[string]bool{
	"model_provider":  {"openai": true, "ollama": true, "lmstudio": true, "azure": true},
	"sandbox_mode":    {"read-only": true, "workspace-write": true, "danger-full-access": true},
	"approval_policy": {"untrusted": true, "on-failure": true, "on-request": true, "never": true},
}

// Harness executables kept in sync with lib/services/harness_catalog.dart.
var harnessExecutables = map[string]string{
	"openclaw":     "openclaw-status",
	"pi":           "pi",
	"codex":        "codex",
	"claude":       "claude",
	"grok":         "grok",
	"cursor-agent": "cursor-agent",
	"opencode":     "opencode",
	"fx":           "fx",
	"ori":          "ori",
	"zcode":        "zcode",
	"agy":          "agy",
}

var extraPrivacyTools = map[string]string{
	"hermes":          "hermes",
	"kimi":            "kimi",
	"deepseek":        "dsh",
	"gemini":          "gemini",
	"aider":           "aider",
	"zed":             "zed",
	"grok-bot":        "grok-bot",
	"claude-desktop":  "claude-desktop",
	"deepseek-lab":    "deepseek-lab",
	"ollama":          "ollama",
	"openclaw-status": "openclaw-status",
	"code":            "code",
}

var (
	deviceNameRe    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)
	execLineRe      = regexp.MustCompile(`^Exec=(?:"(/[^"]+)"|(/\S+))(?: %[fFuU])?$`)
	zcodeAppImageRe = regexp.MustCompile(`^ZCode-([0-9]{1,6}(?:\.[0-9]{1,6}){2,3})-linux-(?:x64|arm64)\.AppImage$`)
	modelIoKeyRe    = regexp.MustCompile(`"modelIoFullRetentionEnabled"\s*:`)
	loopbackPeerRe  = regexp.MustCompile(`^(127\.|\[::1\]:|\[::ffff:127\.)`)
	whitespaceRe    = regexp.MustCompile(`\s+`)
)

func privacyValue(v any) string {
	if v == nil {
		return "unset"
	}
	s := fmt.Sprint(v)
	if allowedPrivacyValues[s] {
		return s
	}
	return "other"
}

func codexSignals(text string) (map[string]string, error) {
	cfg, err := cliutil.ParseTOML(text)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(codexRootAllow)+len(codexKeys))
	for key, allow := range codexRootAllow {
		val, exists := cfg[key]
		if !exists {
			out[key] = "unset"
		} else if s, ok := val.(string); ok && allow[s] {
			out[key] = s
		} else {
			out[key] = "other"
		}
	}
	for _, dotted := range codexKeys {
		parts := strings.SplitN(dotted, ".", 2)
		if tbl, ok := cfg[parts[0]].(map[string]any); ok {
			out[dotted] = privacyValue(tbl[parts[1]])
		} else {
			out[dotted] = "unset"
		}
	}
	return out, nil
}

func codexSettings(env map[string]string) map[string]string {
	home, ok := env["CODEX_HOME"]
	if !ok {
		if h, hok := env["HOME"]; hok {
			home = filepath.Join(h, ".codex")
		} else {
			return map[string]string{"status": "unknown"}
		}
	}
	if !filepath.IsAbs(home) || isSymlink(home) {
		return map[string]string{"status": "unavailable"}
	}
	cfgPath := filepath.Join(home, "config.toml")
	info, err := os.Lstat(cfgPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPrivacyConfigSize {
		return map[string]string{"status": "unavailable"}
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return map[string]string{"status": "unreadable"}
	}
	signals, err := codexSignals(string(raw))
	if err != nil {
		return map[string]string{"status": "unreadable"}
	}
	return signals
}

func isSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func isRegularNoFollow(path string) (os.FileInfo, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	return info, true
}

// zcodeDesktopVersion inspects only the canonical AppImage name in zcode.desktop.
// It never executes Exec or returns a local path.
func zcodeDesktopVersion(env map[string]string) string {
	home := env["HOME"]
	if home == "" || !filepath.IsAbs(home) {
		return "unknown"
	}
	data, ok := env["XDG_DATA_HOME"]
	if !ok {
		data = filepath.Join(home, ".local", "share")
	}
	if !filepath.IsAbs(data) {
		return "unknown"
	}
	launcher := filepath.Join(data, "applications", "zcode.desktop")
	info, ok := isRegularNoFollow(launcher)
	if !ok || info.Size() > maxLauncherSize {
		return "unknown"
	}
	raw, err := os.ReadFile(launcher)
	if err != nil {
		return "unknown"
	}
	var execLines []string
	for _, line := range splitLines(string(raw)) {
		if strings.HasPrefix(line, "Exec=") {
			execLines = append(execLines, line)
		}
	}
	if len(execLines) != 1 {
		return "unknown"
	}
	m := execLineRe.FindStringSubmatch(execLines[0])
	if m == nil {
		return "unknown"
	}
	target := m[1]
	if target == "" {
		target = m[2]
	}
	vm := zcodeAppImageRe.FindStringSubmatch(filepath.Base(target))
	if vm == nil {
		return "unknown"
	}
	tInfo, ok := isRegularNoFollow(target)
	if !ok || tInfo.Mode().Perm()&0o111 == 0 {
		return "unknown"
	}
	return vm[1]
}

// zcodeFullRetention reads modelIoFullRetentionEnabled only if it is an
// unambiguous top-level boolean in a regular non-symlink setting.json.
func zcodeFullRetention(home string) string {
	if home == "" || !filepath.IsAbs(home) {
		return "unknown"
	}
	dir := home
	for _, part := range []string{".zcode", "v2"} {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if err != nil || !info.Mode().IsDir() {
			return "unknown"
		}
	}
	filePath := filepath.Join(dir, "setting.json")
	info, ok := isRegularNoFollow(filePath)
	if !ok || info.Size() > maxPrivacyConfigSize {
		return "unknown"
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return "unknown"
	}
	if len(modelIoKeyRe.FindAll(raw, -1)) != 1 {
		return "unknown"
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		return "unknown"
	}
	val, exists := data["modelIoFullRetentionEnabled"]
	if !exists {
		return "unknown"
	}
	b, ok := val.(bool)
	if !ok {
		return "unknown"
	}
	if b {
		return "true"
	}
	return "false"
}

func envMap() map[string]string {
	m := make(map[string]string)
	for _, kv := range os.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

func localPrivacy(env map[string]string) map[string]any {
	return localPrivacyWithKeychain(env, nil)
}

func localPrivacyWithKeychain(env map[string]string, keychainFn func() ([]string, bool)) map[string]any {
	var dirs []string
	for _, d := range strings.Split(env["PATH"], ":") {
		if filepath.IsAbs(d) {
			dirs = append(dirs, d)
		}
	}
	envFlags := make(map[string]string, len(privacySwitches))
	for _, k := range privacySwitches {
		if v, ok := env[k]; ok {
			envFlags[k] = privacyValue(v)
		} else {
			envFlags[k] = "unset"
		}
	}
	tools := make(map[string]string, len(harnessExecutables)+len(extraPrivacyTools))
	for k, v := range harnessExecutables {
		tools[k] = v
	}
	for k, v := range extraPrivacyTools {
		tools[k] = v
	}
	commands := make(map[string]bool, len(tools))
	for id, exe := range tools {
		found := false
		for _, dir := range dirs {
			info, err := os.Stat(filepath.Join(dir, exe))
			if err == nil && !info.IsDir() {
				found = true
				break
			}
		}
		commands[id] = found
	}
	snap := map[string]any{
		"scope":       "Local PATH file presence and CLI config flags",
		"environment": envFlags,
		"codex":       codexSettings(env),
		"commands":    commands,
		"leftovers": scanLeftovers(leftoverEnv{
			goos:           runtime.GOOS,
			env:            env,
			keychainLabels: keychainFn,
		}),
	}
	if runtime.GOOS == "linux" {
		snap["desktopVersions"] = map[string]string{
			"zcode": zcodeDesktopVersion(env),
		}
		snap["desktopSettings"] = map[string]string{
			"zcodeFullRetention": zcodeFullRetention(env["HOME"]),
		}
	}
	return snap
}

// tcpCounts counts established non-loopback sockets matching exact process names.
// No command lines, addresses, identifiers, or raw process names leave this function.
func tcpCounts(rows string, commands []string) map[string]int {
	counts := make(map[string]int, len(commands))
	for _, id := range commands {
		counts[id] = 0
	}
	for _, line := range splitLines(rows) {
		fields := whitespaceRe.Split(strings.TrimSpace(line), -1)
		if len(fields) < 5 {
			continue
		}
		if loopbackPeerRe.MatchString(fields[3]) {
			continue
		}
		for id := range counts {
			if strings.Contains(line, `("`+id+`",pid=`) {
				counts[id]++
			}
		}
	}
	return counts
}

func tcpCommandList() []string {
	seen := make(map[string]bool)
	var list []string
	add := func(exe string) {
		if !seen[exe] {
			seen[exe] = true
			list = append(list, exe)
		}
	}
	for _, exe := range harnessExecutables {
		add(exe)
	}
	for _, exe := range []string{
		"hermes", "dsh", "kimi", "gemini", "aider", "openclaw",
		"zed", "grok-bot", "claude-desktop", "code", "ollama",
	} {
		add(exe)
	}
	return list
}

func localSnapshot() map[string]any {
	var kcFn func() ([]string, bool)
	if runtime.GOOS == "darwin" {
		kcFn = macOSKeychainLabels
	}
	snap := localPrivacyWithKeychain(envMap(), kcFn)
	if runtime.GOOS == "linux" {
		snap["scope"] = "Local PATH, desktop launcher filename, config and visible established non-loopback TCP by exact process name. Missing attribution is common for scripts."
		snap["tcpByProcessName"] = "unknown"
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/bin/ss", "-Htnp", "state", "established")
		var outBuf bytes.Buffer
		cmd.Stdout = &outBuf
		if err := cmd.Run(); err == nil {
			snap["tcpByProcessName"] = tcpCounts(outBuf.String(), tcpCommandList())
		}
	}
	return snap
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func parsePrivacyFlags(args []string) (jsonMode, withText bool, device, baseline string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		needVal := func() (string, error) {
			if i+1 >= len(args) {
				return "", &cliutil.CliError{Exit: 64, Message: privacyUsage()}
			}
			i++
			return args[i], nil
		}
		switch arg {
		case "--json", "-ojson", "--format=json":
			jsonMode = true
		case "--format=text":
			jsonMode = false
		case "--format", "-o":
			v, verr := needVal()
			if verr != nil || (v != "json" && v != "text") {
				return false, false, "", "", &cliutil.CliError{Exit: 64, Message: privacyUsage()}
			}
			jsonMode = v == "json"
		case "--with-text":
			withText = true
		case "--compare":
			if baseline != "" {
				return false, false, "", "", &cliutil.CliError{Exit: 64, Message: privacyUsage()}
			}
			v, verr := needVal()
			if verr != nil || strings.HasPrefix(v, "-") {
				return false, false, "", "", &cliutil.CliError{Exit: 64, Message: privacyUsage()}
			}
			baseline = v
		case "--windows-device":
			if device != "" {
				return false, false, "", "", &cliutil.CliError{Exit: 64, Message: privacyUsage()}
			}
			v, verr := needVal()
			if verr != nil || !deviceNameRe.MatchString(v) {
				return false, false, "", "", &cliutil.CliError{Exit: 64, Message: privacyUsage()}
			}
			device = v
		default:
			return false, false, "", "", &cliutil.CliError{Exit: 64, Message: privacyUsage()}
		}
	}
	return jsonMode, withText, device, baseline, nil
}

func privacyUsage() string {
	return "Usage: fluttairbar-cli privacy [--windows-device NAME] [--compare FILE.json] [--json]"
}

func formatPrivacyText(report map[string]any, sectionOrder []string) string {
	var b strings.Builder
	for _, key := range sectionOrder {
		val, exists := report[key]
		if !exists || key == "schema" {
			continue
		}
		switch m := val.(type) {
		case map[string]any:
			if key == "changes" && len(m) == 0 {
				b.WriteString("No tracked changes\n")
			} else {
				b.WriteString(key + "\n")
			}
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(&b, "  %s  %v\n", k, m[k])
			}
		case map[string]string:
			if key == "changes" && len(m) == 0 {
				b.WriteString("No tracked changes\n")
			} else {
				b.WriteString(key + "\n")
			}
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(&b, "  %s  %s\n", k, m[k])
			}
		case map[string]bool:
			b.WriteString(key + "\n")
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(&b, "  %s  %t\n", k, m[k])
			}
		case map[string]int:
			b.WriteString(key + "\n")
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(&b, "  %s  %d\n", k, m[k])
			}
		case LeftoverReport:
			b.WriteString(key + "\n")
			if m.Status != "ok" {
				fmt.Fprintf(&b, "  status  %s\n", m.Status)
				break
			}
			fmt.Fprintf(&b, "  %d leftover(s), %d history item(s)\n", m.LeftoverCount, m.HistoryCount)
			if m.Keychain == "unavailable" {
				b.WriteString("  keychain  unavailable\n")
			}
			for _, item := range m.Items {
				meta := item.Type
				if item.Type == "file" {
					meta = fmt.Sprintf("file, %s", formatBytes(item.Size))
				}
				fmt.Fprintf(&b, "  %-8s  %-15s  %-8s  %s (%s)\n", item.Category, item.Tool, item.Kind, item.Location, meta)
			}
		default:
			fmt.Fprintf(&b, "%v\n", val)
		}
	}
	return b.String()
}

// RunPrivacy executes the `privacy` subcommand.
func RunPrivacy(args []string, in io.Reader, out, errOut io.Writer) int {
	_ = in
	return runPrivacy(args, out, errOut, windowsPrivacy)
}

func runPrivacy(args []string, out, errOut io.Writer, winProbe func(string) (map[string]any, error)) int {
	jsonMode, withText, device, baseline, err := parsePrivacyFlags(args)
	if err != nil {
		return cliutil.WriteError(out, errOut, jsonMode, err)
	}
	remote := device != ""
	var snapshot map[string]any
	if remote || runtime.GOOS == "windows" {
		snapshot, err = winProbe(device)
		if err != nil {
			return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
				Exit:    1,
				Message: "Privacy snapshot unavailable. Check access and the target platform.",
			})
		}
		if !remote && runtime.GOOS == "windows" {
			snapshot["leftovers"] = scanLeftovers(leftoverEnv{
				goos: runtime.GOOS,
				env:  envMap(),
			})
		}
	} else {
		snapshot = localSnapshot()
	}

	report := map[string]any{
		"schema":     privacySchema,
		"observedAt": time.Now().UTC().Format(time.RFC3339Nano),
	}
	for k, v := range snapshot {
		report[k] = v
	}
	if remote || runtime.GOOS == "windows" {
		report["review"] = map[string]string{
			"Gemini":           "Check Gemini History and model training on the signed-in account. Crash handler presence does not establish a report.",
			"Hermes":           "Check inference routing and provider retention separately from shared metrics.",
			"DeepSeek Harness": "Check session-log upload, feedback and product analytics independently.",
			"Kimi":             "Verify desktop data-use terms and workspace permissions. CLI switches may not apply.",
		}
	} else {
		report["review"] = map[string]string{
			"Codex":       "Check account training settings separately from analytics and the active sandbox.",
			"Other tools": "PATH presence does not establish use. Check provider and plugin settings.",
		}
	}
	report["limits"] = "Snapshot only. No payload, account consent, training or retention verification."

	if baseline != "" {
		before, berr := readPrivacyBaseline(baseline)
		if berr != nil {
			return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
				Exit:    65,
				Message: "Invalid privacy baseline. Use a single compatible snapshot from the same device.",
			})
		}
		changes, cerr := privacyChanges(before, report)
		if cerr != nil {
			return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
				Exit:    65,
				Message: "Invalid privacy baseline. Use a single compatible snapshot from the same device.",
			})
		}
		report["changes"] = changes
	}

	sectionOrder := []string{
		"observedAt", "scope", "environment", "codex",
		"desktopVersions", "desktopSettings", "commands",
		"tcpByProcessName", "apps", "settings", "leftovers", "review",
		"limits", "changes",
	}
	text := ""
	if !jsonMode || withText {
		text = formatPrivacyText(report, sectionOrder)
	}
	opts := &cliutil.AgentOptions{JSON: jsonMode, WithText: withText}
	if err := cliutil.WriteOutput(out, opts, report, text); err != nil {
		return 1
	}
	return 0
}
