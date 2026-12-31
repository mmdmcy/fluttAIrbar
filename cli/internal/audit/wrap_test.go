package audit

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func wrapTestFixture(t *testing.T) (home, project, sibling string, env map[string]string) {
	t.Helper()
	base := t.TempDir()
	home = filepath.Join(base, "home")
	project = filepath.Join(home, "projects", "demo")
	sibling = filepath.Join(home, "projects", "other")
	for _, d := range []string{
		project,
		sibling,
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".config", "demo"),
		filepath.Join(home, ".codex"),
		filepath.Join(home, ".gemini"),
		filepath.Join(home, ".grok"),
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".local", "lib"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[user]\nname = Jane Doe\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "id_example"), []byte("SECRET_MARKER"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sibling, "note.txt"), []byte("SIBLING_MARKER"), 0o644); err != nil {
		t.Fatal(err)
	}
	env = map[string]string{
		"HOME":              home,
		"USER":              "janedoe",
		"TERM":              "xterm-256color",
		"LANG":              "C.UTF-8",
		"LC_ALL":            "C.UTF-8",
		"SSH_AUTH_SOCK":     "/tmp/fake-agent.sock",
		"XDG_RUNTIME_DIR":   "/run/user/1000",
		"AWS_SECRET_KEY":    "aws-secret-value",
		"OPENAI_API_KEY":    "openai-secret-value",
		"ANTHROPIC_API_KEY": "anthropic-secret-value",
		"GITHUB_TOKEN":      "gh-secret-value",
		"GH_TOKEN":          "gh-token-value",
		"STRIPE_API_KEY":    "stripe-secret-value",
		"CUSTOM_TOKEN":      "custom-secret-value",
	}
	return home, project, sibling, env
}

func fakeLookPath(home string) func(string) (string, error) {
	return func(name string) (string, error) {
		switch name {
		case "bwrap":
			return "/usr/bin/bwrap", nil
		case "codex", "agy", "grok", "opencode", "pi", "cursor-agent":
			return filepath.Join(home, ".local", "bin", name), nil
		default:
			return "", exec.ErrNotFound
		}
	}
}

func argPair(args []string, flag string) []string {
	var out []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			out = append(out, args[i+1])
		}
	}
	return out
}

func hasTriple(args []string, flag, a, b string) bool {
	for i := 0; i+2 < len(args); i++ {
		if args[i] == flag && args[i+1] == a && args[i+2] == b {
			return true
		}
	}
	return false
}

func TestWrapRefusesUnsafeDirsAndUnknownTools(t *testing.T) {
	home, project, _, env := wrapTestFixture(t)
	linkToSSH := filepath.Join(home, "projects", "link-ssh")
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(home, ".ssh"), linkToSSH); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"unknown tool", []string{"not-a-tool", "--dir", project, "-n"}, "Unknown tool"},
		{"missing tool", []string{"--dir", project, "-n"}, "Usage:"},
		{"root dir", []string{"shell", "--dir", string(filepath.Separator), "-n"}, "filesystem root"},
		{"home dir", []string{"shell", "--dir", home, "-n"}, "HOME directly"},
		{"ancestor of home", []string{"shell", "--dir", filepath.Dir(home), "-n"}, "ancestor of HOME"},
		{"ssh dir", []string{"shell", "--dir", filepath.Join(home, ".ssh"), "-n"}, "hidden directory"},
		{"config subdir", []string{"shell", "--dir", filepath.Join(home, ".config", "demo"), "-n"}, "hidden directory"},
		{"invalid env name", []string{"shell", "--dir", project, "--pass-env", "BAD-NAME", "-n"}, "Invalid environment"},
		{"empty env name", []string{"shell", "--dir", project, "--pass-env", "", "-n"}, "Invalid environment"},
	}
	if runtime.GOOS != "windows" {
		cases = append(cases, struct {
			name string
			args []string
			want string
		}{"symlink to ssh", []string{"shell", "--dir", linkToSSH, "-n"}, "hidden directory"})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := runWrap(tc.args, strings.NewReader(""), &out, &errOut, env, project, "linux", fakeLookPath(home), nil)
			if code == 0 {
				t.Fatalf("expected non-zero exit for %s, got 0 (out=%q)", tc.name, out.String())
			}
			if !strings.Contains(errOut.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", errOut.String(), tc.want)
			}
		})
	}
}

func TestWrapBuildArgsIsolationAndEnvFiltering(t *testing.T) {
	home, project, _, env := wrapTestFixture(t)
	lp := fakeLookPath(home)

	cases := []struct {
		tool       string
		wantRW     string
		forbidPath string
	}{
		{"codex", filepath.Join(home, ".codex"), filepath.Join(home, ".gemini")},
		{"agy", filepath.Join(home, ".gemini"), filepath.Join(home, ".codex")},
		{"grok", filepath.Join(home, ".grok"), filepath.Join(home, ".codex")},
		{"shell", "", filepath.Join(home, ".codex")},
	}

	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			var out, errOut bytes.Buffer
			args := []string{tc.tool, "--dir", project, "--no-net", "--pass-env", "CUSTOM_TOKEN", "-n", "--json", "--", "-V"}
			code := runWrap(args, strings.NewReader(""), &out, &errOut, env, project, "linux", lp, nil)
			if code != 0 {
				t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
			}
			var got struct {
				Schema     string   `json:"schema"`
				Tool       string   `json:"tool"`
				Dir        string   `json:"dir"`
				Network    string   `json:"network"`
				HiddenHome bool     `json:"hidden_home"`
				MountedRW  []string `json:"mounted_rw"`
				MountedRO  []string `json:"mounted_ro"`
				PassedEnv  []string `json:"passed_env"`
				BwrapArgs  []string `json:"bwrap_args"`
			}
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatalf("invalid json: %v\n%s", err, out.String())
			}
			if got.Schema != wrapSchema || got.Tool != tc.tool || got.Network != "disabled" || !got.HiddenHome {
				t.Fatalf("unexpected plan header: %+v", got)
			}
			realHome, _ := filepath.EvalSymlinks(home)
			realProject, _ := filepath.EvalSymlinks(project)
			if got.Dir != realProject {
				t.Fatalf("dir = %q, want %q", got.Dir, realProject)
			}
			for _, flag := range []string{"--unshare-pid", "--die-with-parent", "--new-session", "--unshare-net", "--clearenv"} {
				if !slices.Contains(got.BwrapArgs, flag) {
					t.Fatalf("missing %s in %v", flag, got.BwrapArgs)
				}
			}
			if !hasTriple(got.BwrapArgs, "--bind", realProject, realProject) {
				t.Fatalf("missing project bind in %v", got.BwrapArgs)
			}
			if !slices.Contains(argPair(got.BwrapArgs, "--tmpfs"), realHome) {
				t.Fatalf("missing --tmpfs HOME in %v", got.BwrapArgs)
			}
			if tc.wantRW != "" {
				realState, _ := filepath.EvalSymlinks(tc.wantRW)
				if !slices.Contains(got.MountedRW, realState) {
					t.Fatalf("mounted_rw %v missing %s", got.MountedRW, realState)
				}
			}
			realForbid, _ := filepath.EvalSymlinks(tc.forbidPath)
			if slices.Contains(got.BwrapArgs, realForbid) || slices.Contains(got.MountedRW, realForbid) {
				t.Fatalf("tool %s leaked sibling tool dir %s", tc.tool, realForbid)
			}
			if !slices.Contains(got.PassedEnv, "CUSTOM_TOKEN") {
				t.Fatalf("passed_env = %v, want CUSTOM_TOKEN", got.PassedEnv)
			}
			// Dry-run output must never print secret env values.
			raw := out.String()
			for _, secret := range []string{
				"SSH_AUTH_SOCK", "XDG_RUNTIME_DIR", "aws-secret-value", "openai-secret-value",
				"anthropic-secret-value", "gh-secret-value", "gh-token-value", "stripe-secret-value",
				"custom-secret-value",
			} {
				if strings.Contains(raw, secret) {
					t.Fatalf("dry-run json leaked %q: %s", secret, raw)
				}
			}
			if !hasTriple(got.BwrapArgs, "--setenv", "CUSTOM_TOKEN", "<env>") {
				t.Fatalf("expected redacted CUSTOM_TOKEN placeholder in %v", got.BwrapArgs)
			}
			if !hasTriple(got.BwrapArgs, "--setenv", "TMPDIR", "/tmp") || !hasTriple(got.BwrapArgs, "--setenv", "DO_NOT_TRACK", "1") {
				t.Fatalf("missing baseline env vars in %v", got.BwrapArgs)
			}
		})
	}

	// Verify real exec args carry actual --pass-env value while omitting unrequested secrets.
	opts, err := parseWrapFlags([]string{"shell", "--dir", project, "--pass-env", "CUSTOM_TOKEN"})
	if err != nil {
		t.Fatal(err)
	}
	plan, _, err := buildWrapPlan(opts, env, project, lp)
	if err != nil {
		t.Fatal(err)
	}
	if !hasTriple(plan.ExecArgs, "--setenv", "CUSTOM_TOKEN", "custom-secret-value") {
		t.Fatalf("ExecArgs missing CUSTOM_TOKEN value: %v", plan.ExecArgs)
	}
	if slices.Contains(plan.ExecArgs, "SSH_AUTH_SOCK") || slices.Contains(plan.ExecArgs, "OPENAI_API_KEY") {
		t.Fatalf("ExecArgs leaked unrequested env var: %v", plan.ExecArgs)
	}
}

func TestWrapNonLinuxBehavior(t *testing.T) {
	home, project, _, env := wrapTestFixture(t)
	var out, errOut bytes.Buffer
	code := runWrap([]string{"shell", "--dir", project}, strings.NewReader(""), &out, &errOut, env, project, "darwin", fakeLookPath(home), nil)
	if code == 0 || !strings.Contains(errOut.String(), "Linux bubblewrap") {
		t.Fatalf("darwin run exit=%d err=%q", code, errOut.String())
	}

	out.Reset()
	errOut.Reset()
	code = runWrap([]string{"shell", "--dir", project, "-n"}, strings.NewReader(""), &out, &errOut, env, project, "darwin", fakeLookPath(home), nil)
	if code != 0 || !strings.Contains(out.String(), "tool: shell") {
		t.Fatalf("darwin dry-run exit=%d out=%q err=%q", code, out.String(), errOut.String())
	}
}

func TestWrapMissingBwrapMessage(t *testing.T) {
	_, project, _, env := wrapTestFixture(t)
	var out, errOut bytes.Buffer
	code := runWrap([]string{"shell", "--dir", project}, strings.NewReader(""), &out, &errOut, env, project, "linux", func(string) (string, error) {
		return "", exec.ErrNotFound
	}, func(string, []string, io.Reader, io.Writer, io.Writer) int {
		t.Fatal("must not exec when bwrap is missing")
		return 1
	})
	if code == 0 || !strings.Contains(errOut.String(), "install bubblewrap") {
		t.Fatalf("exit=%d err=%q", code, errOut.String())
	}
}

func TestWrapRuntimeRootForNpmPrefix(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	resolved := filepath.Join(home, ".local", "agent-tools", "opencode", "lib", "node_modules", "opencode-ai", "bin", "opencode")
	got := runtimeRootForExecutable(resolved, home)
	want := filepath.Join(home, ".local", "agent-tools", "opencode")
	if got != want {
		t.Fatalf("runtimeRootForExecutable = %q, want %q", got, want)
	}
	// ~/.local itself must stay blocked.
	localResolved := filepath.Join(home, ".local", "lib", "node_modules", "pkg", "bin", "tool")
	gotLocal := runtimeRootForExecutable(localResolved, home)
	wantLocal := filepath.Join(home, ".local", "lib")
	if gotLocal != wantLocal {
		t.Fatalf("runtimeRootForExecutable(~/.local) = %q, want %q", gotLocal, wantLocal)
	}
}

func TestWrapLiveBwrapIsolation(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux-only live bwrap test")
	}
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap not installed")
	}
	home, project, sibling, env := wrapTestFixture(t)
	script := `
set -eu
test ! -e "$HOME/.ssh/id_example"
test ! -e "` + filepath.Join(sibling, "note.txt") + `"
test -z "${SSH_AUTH_SOCK:-}"
test -z "${OPENAI_API_KEY:-}"
echo ok > inside.txt
test "$(cat inside.txt)" = "ok"
echo "pid=$$"
`
	var out, errOut bytes.Buffer
	code := runWrap([]string{"shell", "--dir", project, "--no-net", "--", "-c", script}, strings.NewReader(""), &out, &errOut, env, project, "linux", exec.LookPath, defaultWrapExec)
	if code != 0 {
		t.Fatalf("sandbox failed exit=%d stdout=%q stderr=%q", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "pid=2") && !strings.Contains(out.String(), "pid=1") {
		t.Fatalf("expected isolated small PID, got %q", out.String())
	}
	if data, err := os.ReadFile(filepath.Join(project, "inside.txt")); err != nil || strings.TrimSpace(string(data)) != "ok" {
		t.Fatalf("expected writable project dir, got err=%v data=%q", err, string(data))
	}
	// Verify hidden file outside DIR still exists on host untouched.
	if _, err := os.Stat(filepath.Join(home, ".ssh", "id_example")); err != nil {
		t.Fatalf("host fixture damaged: %v", err)
	}
}
