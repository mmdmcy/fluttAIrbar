package audit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"fluttairbar/cli/internal/cliutil"
)

const codexJSWrapperSuffix = "/@openai/codex/bin/codex.js"

func codexProjectUsage() string {
	return "Usage: fluttairbar-cli codex-project [-n|-y]"
}

func parseCodexProjectFlags(args []string) (jsonMode, withText, yes, dryRun bool, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		needVal := func() (string, error) {
			if i+1 >= len(args) {
				return "", &cliutil.CliError{Exit: 64, Message: codexProjectUsage()}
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
				return false, false, false, false, &cliutil.CliError{Exit: 64, Message: codexProjectUsage()}
			}
			jsonMode = v == "json"
		case "--with-text":
			withText = true
		case "-n", "--dry-run":
			dryRun = true
		case "-y", "--yes":
			yes = true
		default:
			return false, false, false, false, &cliutil.CliError{Exit: 64, Message: codexProjectUsage()}
		}
	}
	if yes && dryRun {
		return false, false, false, false, &cliutil.CliError{Exit: 64, Message: codexProjectUsage()}
	}
	return jsonMode, withText, yes, dryRun, nil
}

// RunCodexProject installs an opt-in Codex project configuration profile without changing defaults.
func RunCodexProject(args []string, in io.Reader, out, errOut io.Writer) int {
	_ = in
	cwd, _ := os.Getwd()
	return runCodexProject(args, out, errOut, envMap(), cwd)
}

func runCodexProject(args []string, out, errOut io.Writer, env map[string]string, workingDir string) int {
	jsonMode, withText, yes, dryRun, err := parseCodexProjectFlags(args)
	if err != nil {
		return cliutil.WriteError(out, errOut, jsonMode, err)
	}
	if runtime.GOOS != "linux" {
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "codex-project supports Linux only.",
		})
	}
	home := env["HOME"]
	if home == "" || !filepath.IsAbs(home) {
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "HOME must be an absolute path.",
		})
	}
	cwd, err := filepath.EvalSymlinks(workingDir)
	if err != nil {
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "Cannot install Codex project profile: " + err.Error(),
		})
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "Cannot install Codex project profile: " + err.Error(),
		})
	}
	binary, err := findCodex(env["PATH"], cwd, realHome)
	if err != nil {
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: err.Error(),
		})
	}
	codexHome, ok := env["CODEX_HOME"]
	if !ok {
		codexHome = filepath.Join(realHome, ".codex")
	}
	if !filepath.IsAbs(codexHome) {
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "Codex home must be an existing absolute directory.",
		})
	}
	chInfo, err := os.Lstat(codexHome)
	if err != nil || !chInfo.Mode().IsDir() {
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "Codex home must be an existing absolute directory.",
		})
	}
	realCodexHome, err := filepath.EvalSymlinks(codexHome)
	if err != nil {
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "Cannot install Codex project profile: " + err.Error(),
		})
	}
	if err := checkSafePath(realCodexHome, cwd, realHome); err != nil {
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: err.Error(),
		})
	}

	destination := filepath.Join(codexHome, "project.config.toml")
	content := codexProfile(binary)

	destInfo, statErr := os.Lstat(destination)
	if statErr == nil {
		if destInfo.Mode().IsRegular() {
			existing, rerr := os.ReadFile(destination)
			if rerr != nil {
				return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
					Exit:    1,
					Message: "Cannot install Codex project profile: " + rerr.Error(),
				})
			}
			if string(existing) == content {
				msg := "Codex project profile already matches: " + destination
				opts := &cliutil.AgentOptions{JSON: jsonMode, WithText: withText}
				payload := map[string]any{
					"status":      "unchanged",
					"destination": destination,
					"message":     msg,
				}
				if werr := cliutil.WriteOutput(out, opts, payload, msg+"\n"); werr != nil {
					return 1
				}
				return 0
			}
		}
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "Existing Codex project profile differs or is not a regular file; left unchanged.",
		})
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "Cannot install Codex project profile: " + statErr.Error(),
		})
	}

	planMsg := "Install Codex project profile: " + destination
	if dryRun {
		opts := &cliutil.AgentOptions{JSON: jsonMode, WithText: withText}
		payload := map[string]any{
			"status":      "preview",
			"destination": destination,
			"message":     planMsg,
		}
		if werr := cliutil.WriteOutput(out, opts, payload, planMsg+"\n"); werr != nil {
			return 1
		}
		return 0
	}
	if !yes {
		if !jsonMode {
			fmt.Fprintln(out, planMsg)
		}
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    3,
			Message: "Use -y to install, or -n to preview.",
		})
	}

	f, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "Cannot install Codex project profile: " + err.Error(),
		})
	}
	if _, err := io.WriteString(f, content); err != nil {
		_ = f.Close()
		_ = os.Remove(destination)
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "Cannot install Codex project profile: " + err.Error(),
		})
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(destination)
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "Cannot install Codex project profile: " + err.Error(),
		})
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(destination)
		return cliutil.WriteError(out, errOut, jsonMode, &cliutil.CliError{
			Exit:    1,
			Message: "Cannot install Codex project profile: " + err.Error(),
		})
	}

	opts := &cliutil.AgentOptions{JSON: jsonMode, WithText: withText}
	payload := map[string]any{
		"status":      "installed",
		"destination": destination,
		"message":     planMsg,
	}
	if werr := cliutil.WriteOutput(out, opts, payload, planMsg+"\n"); werr != nil {
		return 1
	}
	return 0
}

func findCodex(pathEnv, cwd, home string) (string, error) {
	for _, entry := range strings.Split(pathEnv, ":") {
		if entry == "" || !filepath.IsAbs(entry) {
			return "", errors.New("Refusing a relative PATH entry before Codex.")
		}
		candidate := filepath.Join(entry, "codex")
		if info, err := os.Stat(candidate); err != nil || info.IsDir() {
			continue
		}
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			return "", errors.New("Cannot install Codex project profile: " + err.Error())
		}
		if err := checkSafePath(resolved, cwd, home); err != nil {
			return "", err
		}
		native := resolved
		if strings.HasSuffix(filepath.ToSlash(resolved), codexJSWrapperSuffix) {
			var npmArch, rustArch string
			switch runtime.GOARCH {
			case "amd64":
				npmArch, rustArch = "x64", "x86_64"
			case "arm64":
				npmArch, rustArch = "arm64", "aarch64"
			default:
				return "", errors.New("Unsupported Linux architecture.")
			}
			pkg := filepath.Dir(filepath.Dir(resolved))
			native = filepath.Join(
				pkg,
				"node_modules",
				"@openai",
				"codex-linux-"+npmArch,
				"vendor",
				rustArch+"-unknown-linux-musl",
				"bin",
				"codex",
			)
			native, err = filepath.EvalSymlinks(native)
			if err != nil {
				return "", errors.New("Cannot install Codex project profile: " + err.Error())
			}
			if err := checkSafePath(native, cwd, home); err != nil {
				return "", err
			}
		}
		if strings.ContainsAny(native, "?*[]{}") {
			return "", errors.New("Codex path contains a permission glob.")
		}
		info, err := os.Stat(native)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			return "", errors.New("Codex native binary is not executable.")
		}
		f, err := os.Open(native)
		if err != nil {
			return "", errors.New("Cannot install Codex project profile: " + err.Error())
		}
		var magic [4]byte
		n, rerr := io.ReadFull(f, magic[:])
		_ = f.Close()
		if rerr != nil && !errors.Is(rerr, io.ErrUnexpectedEOF) && !errors.Is(rerr, io.EOF) {
			return "", errors.New("Cannot install Codex project profile: " + rerr.Error())
		}
		if n != 4 || magic[0] != 0x7f || magic[1] != 0x45 || magic[2] != 0x4c || magic[3] != 0x46 {
			return "", errors.New("Unsupported Codex executable layout.")
		}
		return native, nil
	}
	return "", errors.New("Codex was not found on an absolute PATH entry.")
}

func isWithinDir(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func checkSafePath(path, cwd, home string) error {
	if cwd != home && (path == cwd || isWithinDir(cwd, path)) {
		return errors.New("Refusing a Codex executable inside the working directory.")
	}
	current := path
	for {
		info, err := os.Stat(current)
		if err != nil {
			return errors.New("Cannot install Codex project profile: " + err.Error())
		}
		mode := info.Mode()
		if mode.Perm()&0o002 != 0 && mode&os.ModeSticky == 0 {
			return errors.New("Refusing a world-writable Codex executable path.")
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	return nil
}

func jsonStringNoEscape(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}

func codexProfile(native string) string {
	return `approval_policy = "never"
default_permissions = "project"

[permissions.project.filesystem]
":minimal" = "read"
` + jsonStringNoEscape(native) + ` = "read"
glob_scan_max_depth = 12

[permissions.project.filesystem.":workspace_roots"]
"." = "write"
".git" = "read"
".agents" = "read"
".codex" = "read"
"**/.env" = "deny"
"**/.env.*" = "deny"

[permissions.project.network]
enabled = false

[shell_environment_policy]
inherit = "core"
`
}
