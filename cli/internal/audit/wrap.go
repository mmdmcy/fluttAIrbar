package audit

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"fluttairbar/cli/internal/cliutil"
)

const wrapSchema = "fluttairbar.wrap.v1"

var validEnvNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var wrapSystemRO = []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc"}

var wrapHomeRO = []string{".local/bin", ".local/lib", ".gitconfig"}

var wrapBaselineEnvKeys = []string{"USER", "LOGNAME", "TERM", "COLORTERM", "LANG"}

var wrapDefaultPathDirs = []string{
	"/usr/local/sbin",
	"/usr/local/bin",
	"/usr/sbin",
	"/usr/bin",
	"/sbin",
	"/bin",
}

type wrapToolSpec struct {
	ID        string
	Binary    string
	StateDirs []string // relative to $HOME
}

var wrapTools = map[string]wrapToolSpec{
	"codex":        {ID: "codex", Binary: "codex", StateDirs: []string{".codex"}},
	"agy":          {ID: "agy", Binary: "agy", StateDirs: []string{".gemini"}},
	"grok":         {ID: "grok", Binary: "grok", StateDirs: []string{".grok"}},
	"opencode":     {ID: "opencode", Binary: "opencode", StateDirs: []string{".config/opencode", ".local/share/opencode"}},
	"pi":           {ID: "pi", Binary: "pi", StateDirs: []string{".pi"}},
	"cursor-agent": {ID: "cursor-agent", Binary: "cursor-agent", StateDirs: []string{".cursor", ".config/cursor"}},
	"shell":        {ID: "shell", Binary: "/bin/sh", StateDirs: nil},
}

func wrapToolIDs() []string {
	ids := make([]string, 0, len(wrapTools))
	for id := range wrapTools {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func wrapUsage() string {
	return "Usage: fluttairbar-cli wrap TOOL [--dir DIR] [--no-net] [--pass-env VAR]... [-n] [--json] [-- ARGS...]"
}

type wrapOptions struct {
	Tool     string
	Dir      string
	NoNet    bool
	PassEnv  []string
	DryRun   bool
	JSON     bool
	WithText bool
	ToolArgs []string
}

type wrapPlan struct {
	Tool        string   `json:"tool"`
	Dir         string   `json:"dir"`
	Network     string   `json:"network"`
	HiddenHome  bool     `json:"hidden_home"`
	MountedRW   []string `json:"mounted_rw"`
	MountedRO   []string `json:"mounted_ro"`
	PassedEnv   []string `json:"passed_env"`
	DisplayArgs []string `json:"bwrap_args"`
	ExecArgs    []string `json:"-"`
}

func parseWrapFlags(args []string) (*wrapOptions, error) {
	opts := &wrapOptions{}
	seenPassEnv := map[string]bool{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			opts.ToolArgs = append([]string(nil), args[i+1:]...)
			break
		}
		needVal := func(name string) (string, error) {
			if i+1 >= len(args) {
				return "", &cliutil.CliError{Exit: 64, Message: name + " needs a value\n" + wrapUsage()}
			}
			i++
			return args[i], nil
		}
		switch {
		case arg == "--json" || arg == "-ojson" || arg == "--format=json":
			opts.JSON = true
		case arg == "--format=text":
			opts.JSON = false
		case arg == "--format" || arg == "-o":
			v, err := needVal(arg)
			if err != nil || (v != "json" && v != "text") {
				return nil, &cliutil.CliError{Exit: 64, Message: wrapUsage()}
			}
			opts.JSON = v == "json"
		case arg == "--with-text":
			opts.WithText = true
		case arg == "-n" || arg == "--dry-run":
			opts.DryRun = true
		case arg == "--no-net":
			opts.NoNet = true
		case arg == "--dir":
			v, err := needVal("--dir")
			if err != nil || strings.TrimSpace(v) == "" {
				return nil, &cliutil.CliError{Exit: 64, Message: wrapUsage()}
			}
			opts.Dir = v
		case strings.HasPrefix(arg, "--dir="):
			v := strings.TrimPrefix(arg, "--dir=")
			if strings.TrimSpace(v) == "" {
				return nil, &cliutil.CliError{Exit: 64, Message: wrapUsage()}
			}
			opts.Dir = v
		case arg == "--pass-env":
			v, err := needVal("--pass-env")
			if err != nil {
				return nil, err
			}
			if !validEnvNameRe.MatchString(v) {
				return nil, &cliutil.CliError{Exit: 64, Message: fmt.Sprintf("Invalid environment variable name: %q", v)}
			}
			if !seenPassEnv[v] {
				seenPassEnv[v] = true
				opts.PassEnv = append(opts.PassEnv, v)
			}
		case strings.HasPrefix(arg, "--pass-env="):
			v := strings.TrimPrefix(arg, "--pass-env=")
			if !validEnvNameRe.MatchString(v) {
				return nil, &cliutil.CliError{Exit: 64, Message: fmt.Sprintf("Invalid environment variable name: %q", v)}
			}
			if !seenPassEnv[v] {
				seenPassEnv[v] = true
				opts.PassEnv = append(opts.PassEnv, v)
			}
		case strings.HasPrefix(arg, "-") && len(arg) > 1:
			return nil, &cliutil.CliError{Exit: 64, Message: "Unknown option: " + arg + "\n" + wrapUsage()}
		default:
			if opts.Tool != "" {
				return nil, &cliutil.CliError{Exit: 64, Message: "Unexpected argument: " + arg + "\n" + wrapUsage()}
			}
			opts.Tool = arg
		}
	}
	if opts.Tool == "" {
		return nil, &cliutil.CliError{Exit: 64, Message: wrapUsage()}
	}
	if _, ok := wrapTools[opts.Tool]; !ok {
		return nil, &cliutil.CliError{
			Exit:    64,
			Message: fmt.Sprintf("Unknown tool %q. Supported tools: %s", opts.Tool, strings.Join(wrapToolIDs(), ", ")),
		}
	}
	return opts, nil
}

func validateWrapDir(rawDir, cwd, home string) (realDir, realHome string, err error) {
	if home == "" || !filepath.IsAbs(home) {
		return "", "", &cliutil.CliError{Exit: 1, Message: "HOME must be an absolute path."}
	}
	realHome, err = filepath.EvalSymlinks(home)
	if err != nil {
		return "", "", &cliutil.CliError{Exit: 1, Message: "Cannot resolve HOME: " + err.Error()}
	}
	realHome = filepath.Clean(realHome)

	target := rawDir
	if target == "" {
		target = cwd
	}
	if target == "" {
		return "", "", &cliutil.CliError{Exit: 1, Message: "Cannot determine working directory."}
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return "", "", &cliutil.CliError{Exit: 1, Message: "Cannot resolve --dir: " + err.Error()}
	}
	realDir, err = filepath.EvalSymlinks(absTarget)
	if err != nil {
		return "", "", &cliutil.CliError{Exit: 1, Message: "Cannot resolve --dir: " + err.Error()}
	}
	realDir = filepath.Clean(realDir)

	info, err := os.Stat(realDir)
	if err != nil || !info.IsDir() {
		return "", "", &cliutil.CliError{Exit: 1, Message: "--dir must be an existing directory: " + realDir}
	}
	if filepath.Dir(realDir) == realDir {
		return "", "", &cliutil.CliError{Exit: 1, Message: "Refusing to wrap filesystem root: " + realDir}
	}
	if realDir == realHome {
		return "", "", &cliutil.CliError{Exit: 1, Message: "Refusing to wrap HOME directly: " + realDir}
	}
	if isWithinDir(realDir, realHome) {
		return "", "", &cliutil.CliError{Exit: 1, Message: "Refusing to wrap an ancestor of HOME: " + realDir}
	}
	if isWithinDir(realHome, realDir) {
		rel, rerr := filepath.Rel(realHome, realDir)
		if rerr == nil {
			first := strings.SplitN(rel, string(filepath.Separator), 2)[0]
			if strings.HasPrefix(first, ".") {
				return "", "", &cliutil.CliError{Exit: 1, Message: "Refusing to wrap a hidden directory under HOME: " + realDir}
			}
		}
	}
	return realDir, realHome, nil
}

func pathExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func isCovered(path string, roots []string) bool {
	clean := filepath.Clean(path)
	for _, r := range roots {
		rc := filepath.Clean(r)
		if clean == rc || isWithinDir(rc, clean) {
			return true
		}
	}
	return false
}

func isBlockedRuntimeBind(dir, realHome string) bool {
	clean := filepath.Clean(dir)
	if clean == realHome || isWithinDir(clean, realHome) {
		return true
	}
	blocked := []string{
		filepath.Join(realHome, ".local"),
		filepath.Join(realHome, ".local", "share"),
		filepath.Join(realHome, ".config"),
		filepath.Join(realHome, ".ssh"),
		filepath.Join(realHome, ".gnupg"),
	}
	for _, b := range blocked {
		if clean == b || isWithinDir(filepath.Join(realHome, ".ssh"), clean) || isWithinDir(filepath.Join(realHome, ".gnupg"), clean) {
			return true
		}
	}
	return false
}

func runtimeRootForExecutable(resolved, realHome string) string {
	clean := filepath.Clean(resolved)
	if !isWithinDir(realHome, clean) {
		return ""
	}
	slash := filepath.ToSlash(clean)
	if idx := strings.Index(slash, "/lib/node_modules/"); idx > 0 {
		candidate := filepath.FromSlash(slash[:idx])
		if !isBlockedRuntimeBind(candidate, realHome) {
			return candidate
		}
	}
	if idx := strings.Index(slash, "/node_modules/"); idx > 0 {
		candidate := filepath.FromSlash(slash[:idx])
		if !isBlockedRuntimeBind(candidate, realHome) {
			return candidate
		}
	}
	dir := filepath.Dir(clean)
	if filepath.Base(dir) == "bin" {
		parent := filepath.Dir(dir)
		if rel, err := filepath.Rel(realHome, parent); err == nil {
			parts := strings.Split(filepath.ToSlash(rel), "/")
			if len(parts) >= 3 && !isBlockedRuntimeBind(parent, realHome) {
				return parent
			}
		}
	}
	if !isBlockedRuntimeBind(dir, realHome) {
		return dir
	}
	return ""
}

func shebangUsesNode(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var buf [128]byte
	n, _ := f.Read(buf[:])
	if n == 0 {
		return false
	}
	line := string(bytes.SplitN(buf[:n], []byte("\n"), 2)[0])
	if !strings.HasPrefix(line, "#!") {
		return false
	}
	fields := strings.Fields(strings.TrimPrefix(line, "#!"))
	if len(fields) == 0 {
		return false
	}
	cmd := filepath.Base(fields[0])
	if cmd == "node" || cmd == "nodejs" {
		return true
	}
	if cmd == "env" {
		for _, f := range fields[1:] {
			if strings.HasPrefix(f, "-") {
				continue
			}
			b := filepath.Base(f)
			return b == "node" || b == "nodejs"
		}
	}
	return false
}

func resolveResolvConfTarget() string {
	const resolv = "/etc/resolv.conf"
	info, err := os.Lstat(resolv)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(resolv)
	if err != nil {
		return ""
	}
	resolved = filepath.Clean(resolved)
	if isWithinDir("/etc", resolved) {
		return ""
	}
	tinfo, err := os.Stat(resolved)
	if err != nil || !tinfo.Mode().IsRegular() {
		return ""
	}
	return resolved
}

func buildWrapPath(realHome, toolCmd string) string {
	seen := map[string]bool{}
	var parts []string
	add := func(p string) {
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if !seen[clean] {
			seen[clean] = true
			parts = append(parts, clean)
		}
	}
	localBin := filepath.Join(realHome, ".local", "bin")
	if pathExists(localBin) {
		add(localBin)
	}
	if filepath.IsAbs(toolCmd) {
		add(filepath.Dir(toolCmd))
	}
	for _, p := range wrapDefaultPathDirs {
		add(p)
	}
	return strings.Join(parts, ":")
}

func buildWrapPlan(opts *wrapOptions, env map[string]string, cwd string, lookPath func(string) (string, error)) (*wrapPlan, string, error) {
	spec := wrapTools[opts.Tool]
	realDir, realHome, err := validateWrapDir(opts.Dir, cwd, env["HOME"])
	if err != nil {
		return nil, "", err
	}

	toolCmd := spec.Binary
	toolFound := false
	if filepath.IsAbs(spec.Binary) {
		if info, serr := os.Stat(spec.Binary); serr == nil && !info.IsDir() {
			toolCmd = spec.Binary
			toolFound = true
		}
	} else if lookPath != nil {
		if p, lerr := lookPath(spec.Binary); lerr == nil && p != "" {
			if abs, aerr := filepath.Abs(p); aerr == nil {
				toolCmd = abs
			} else {
				toolCmd = p
			}
			toolFound = true
		}
	}
	if !toolFound && !opts.DryRun {
		return nil, "", &cliutil.CliError{
			Exit:    1,
			Message: fmt.Sprintf("Tool binary not found: %s", spec.Binary),
		}
	}

	mountedRO := make([]string, 0, len(wrapSystemRO)+len(wrapHomeRO)+2)
	addRO := func(p string) {
		clean := filepath.Clean(p)
		if !isCovered(clean, mountedRO) {
			mountedRO = append(mountedRO, clean)
		}
	}

	for _, p := range wrapSystemRO {
		if pathExists(p) {
			addRO(p)
		}
	}
	if !opts.NoNet {
		if target := resolveResolvConfTarget(); target != "" {
			addRO(target)
		}
	}
	for _, rel := range wrapHomeRO {
		p := filepath.Join(realHome, filepath.FromSlash(rel))
		if pathExists(p) {
			addRO(p)
		}
	}

	mountedRW := make([]string, 0, len(spec.StateDirs)+1)
	for _, rel := range spec.StateDirs {
		p := filepath.Join(realHome, filepath.FromSlash(rel))
		if pathExists(p) {
			mountedRW = append(mountedRW, filepath.Clean(p))
		}
	}
	mountedRW = append(mountedRW, realDir)

	if toolFound {
		checkRuntime := func(bin string) {
			resolved, rerr := filepath.EvalSymlinks(bin)
			if rerr != nil {
				return
			}
			if root := runtimeRootForExecutable(resolved, realHome); root != "" && !isCovered(root, mountedRW) {
				addRO(root)
			}
		}
		checkRuntime(toolCmd)
		if resolved, rerr := filepath.EvalSymlinks(toolCmd); rerr == nil && shebangUsesNode(resolved) && lookPath != nil {
			if nodePath, nerr := lookPath("node"); nerr == nil && nodePath != "" {
				checkRuntime(nodePath)
			}
		}
	}

	network := "enabled"
	if opts.NoNet {
		network = "disabled"
	}

	// Build with deterministic ordering: system RO, virtual fs, home RO, RW state + dir.
	execArgs := []string{"--unshare-pid", "--die-with-parent", "--new-session"}
	if opts.NoNet {
		execArgs = append(execArgs, "--unshare-net")
	}
	execArgs = append(execArgs, "--clearenv")

	var homeRO []string
	for _, p := range mountedRO {
		if isWithinDir(realHome, p) {
			homeRO = append(homeRO, p)
			continue
		}
		execArgs = append(execArgs, "--ro-bind", p, p)
	}
	execArgs = append(execArgs,
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
		"--tmpfs", realHome,
	)
	for _, p := range homeRO {
		execArgs = append(execArgs, "--ro-bind", p, p)
	}
	for _, p := range mountedRW {
		execArgs = append(execArgs, "--bind", p, p)
	}
	execArgs = append(execArgs, "--chdir", realDir)

	displayArgs := append([]string(nil), execArgs...)

	addEnv := func(k, v string, redact bool) {
		execArgs = append(execArgs, "--setenv", k, v)
		if redact {
			displayArgs = append(displayArgs, "--setenv", k, "<env>")
		} else {
			displayArgs = append(displayArgs, "--setenv", k, v)
		}
	}

	addEnv("HOME", realHome, false)
	for _, k := range wrapBaselineEnvKeys {
		if v, ok := env[k]; ok && v != "" {
			addEnv(k, v, false)
		}
	}
	var lcKeys []string
	for k, v := range env {
		if strings.HasPrefix(k, "LC_") && v != "" {
			lcKeys = append(lcKeys, k)
		}
	}
	sort.Strings(lcKeys)
	for _, k := range lcKeys {
		addEnv(k, env[k], false)
	}
	addEnv("PATH", buildWrapPath(realHome, toolCmd), false)
	addEnv("TMPDIR", "/tmp", false)
	addEnv("DO_NOT_TRACK", "1", false)

	passedEnv := make([]string, 0, len(opts.PassEnv))
	for _, k := range opts.PassEnv {
		if v, ok := env[k]; ok {
			addEnv(k, v, true)
			passedEnv = append(passedEnv, k)
		}
	}

	execArgs = append(execArgs, "--", toolCmd)
	execArgs = append(execArgs, opts.ToolArgs...)
	displayArgs = append(displayArgs, "--", toolCmd)
	displayArgs = append(displayArgs, opts.ToolArgs...)

	plan := &wrapPlan{
		Tool:        opts.Tool,
		Dir:         realDir,
		Network:     network,
		HiddenHome:  true,
		MountedRW:   mountedRW,
		MountedRO:   mountedRO,
		PassedEnv:   passedEnv,
		DisplayArgs: displayArgs,
		ExecArgs:    execArgs,
	}
	return plan, toolCmd, nil
}

func formatWrapPlanText(plan *wrapPlan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "tool: %s\n", plan.Tool)
	fmt.Fprintf(&b, "dir: %s\n", plan.Dir)
	fmt.Fprintf(&b, "network: %s\n", plan.Network)
	fmt.Fprintf(&b, "hidden_home: %t\n", plan.HiddenHome)
	fmt.Fprintf(&b, "mounted_rw: %s\n", strings.Join(plan.MountedRW, ", "))
	fmt.Fprintf(&b, "mounted_ro: %s\n", strings.Join(plan.MountedRO, ", "))
	if len(plan.PassedEnv) > 0 {
		fmt.Fprintf(&b, "passed_env: %s\n", strings.Join(plan.PassedEnv, ", "))
	}
	fmt.Fprintf(&b, "bwrap %s\n", strings.Join(plan.DisplayArgs, " "))
	return b.String()
}

// RunWrap runs an allowlisted AI CLI inside a project-scoped Linux bubblewrap sandbox.
func RunWrap(args []string, in io.Reader, out, errOut io.Writer) int {
	cwd, _ := os.Getwd()
	return runWrap(args, in, out, errOut, envMap(), cwd, runtime.GOOS, exec.LookPath, defaultWrapExec)
}

func defaultWrapExec(bwrapPath string, args []string, in io.Reader, out, errOut io.Writer) int {
	cmd := exec.Command(bwrapPath, args...)
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.Stderr = errOut
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		_, _ = fmt.Fprintf(errOut, "Failed to run bwrap: %v\n", err)
		return 1
	}
	return 0
}

func runWrap(
	args []string,
	in io.Reader,
	out, errOut io.Writer,
	env map[string]string,
	cwd string,
	goos string,
	lookPath func(string) (string, error),
	runExec func(string, []string, io.Reader, io.Writer, io.Writer) int,
) int {
	opts, err := parseWrapFlags(args)
	if err != nil {
		jsonMode := false
		for _, a := range args {
			if a == "--" {
				break
			}
			if a == "--json" || a == "-ojson" || a == "--format=json" {
				jsonMode = true
			}
		}
		return cliutil.WriteError(out, errOut, jsonMode, err)
	}

	if goos != "linux" && !opts.DryRun {
		return cliutil.WriteError(out, errOut, opts.JSON, &cliutil.CliError{
			Exit:    1,
			Message: "fluttairbar-cli wrap requires Linux bubblewrap (bwrap).",
		})
	}

	plan, _, err := buildWrapPlan(opts, env, cwd, lookPath)
	if err != nil {
		return cliutil.WriteError(out, errOut, opts.JSON, err)
	}

	if opts.DryRun {
		payload := map[string]any{
			"schema":      wrapSchema,
			"tool":        plan.Tool,
			"dir":         plan.Dir,
			"network":     plan.Network,
			"hidden_home": plan.HiddenHome,
			"mounted_rw":  plan.MountedRW,
			"mounted_ro":  plan.MountedRO,
			"passed_env":  plan.PassedEnv,
			"bwrap_args":  plan.DisplayArgs,
		}
		cliOpts := &cliutil.AgentOptions{JSON: opts.JSON, WithText: opts.WithText}
		if werr := cliutil.WriteOutput(out, cliOpts, payload, formatWrapPlanText(plan)); werr != nil {
			return 1
		}
		return 0
	}

	bwrapPath, err := lookPath("bwrap")
	if err != nil || bwrapPath == "" {
		return cliutil.WriteError(out, errOut, opts.JSON, &cliutil.CliError{
			Exit:    1,
			Message: "bubblewrap (bwrap) not found on PATH; install bubblewrap and retry.",
		})
	}

	return runExec(bwrapPath, plan.ExecArgs, in, out, errOut)
}
