package main

import (
	"fmt"
	"io"
	"os"
	"strings"

	"fluttairbar/cli/internal/audit"
	"fluttairbar/cli/internal/conversations"
	"fluttairbar/cli/internal/harnesses"
	"fluttairbar/cli/internal/hooks"
	"fluttairbar/cli/internal/quiz"
	"fluttairbar/cli/internal/skills"
	"fluttairbar/cli/internal/usage"
)

// Version stays equal to the base version in pubspec.yaml (verified by test).
const Version = "0.1.0"

func cliHelp() string {
	ids := strings.Join(harnesses.CatalogIDs(), ", ")
	return fmt.Sprintf(`fluttairbar-cli: AI tools on this device, read-only unless you ask.

Usage:
  fluttairbar-cli harnesses [--json] [--only ID,ID] [--update] [--sync-codex-daemon]
  fluttairbar-cli privacy [--windows-device NAME] [--compare FILE.json] [--json]
  fluttairbar-cli isolation [--windows-device NAME] [-n|-y] [--json]
  fluttairbar-cli codex-project [-n|-y]
  fluttairbar-cli wrap TOOL [--dir DIR] [--no-net] [--pass-env VAR]... [-n] [--json] [-- ARGS...]
  fluttairbar-cli usage [--json]
  fluttairbar-cli skills [settings] [--json]
  fluttairbar-cli skills install (SKILL... | --all) [--agent ID] [--replace] [-y|-n]
  fluttairbar-cli skills add ~/PATH|URL [-y|-n]
  fluttairbar-cli skills remove ~/PATH [-y|-n]
  fluttairbar-cli skills on|off SKILL [--agent ID] [-y|-n]
  fluttairbar-cli hooks [--json]
  fluttairbar-cli hooks install (HOOK... | --all) [--replace] [-y|-n]
  fluttairbar-cli hooks remove HOOK... [-y|-n]
  fluttairbar-cli hooks add ~/PATH [-y|-n]
  fluttairbar-cli quiz [--agent ID] [--json]
  fluttairbar-cli conversations [pack | copy [-n] | verify claude | verify codex] [--exclude TEXT]... [--json]
  fluttairbar-cli version
  fluttairbar-cli --help

Commands:
  harnesses  Allowlisted AI command-line tools: installed version, latest
             release, update source and redacted config files. Nothing is
             changed without a flag. --update installs verified releases
             (npm and GitHub releases must be 14 days old); --sync-codex-daemon
             syncs Codex to its self-updating background daemon.
  isolation  Test synthetic file boundaries offline. Preview unless -y.
             Linux runs Hermes with a mock model. Windows checks a ZCode CLI launch.
  privacy    Inspect local command paths, privacy flags, and leftover residue
             from uninstalled AI tools (separating preserved history). On
             Windows, snapshot desktop apps and TCP counts. --windows-device
             uses lmice.
  codex-project  Preview or install a Linux profile for codex -p project.
             Start it inside a project. No approvals or shell network access.
  wrap       Run an allowlisted AI CLI (codex, agy, grok, opencode, pi,
             cursor-agent, shell) inside a project-scoped Linux Bubblewrap
             sandbox with an empty in-memory HOME, cleaned environment, and
             PID isolation. --no-net disables network access, --pass-env VAR
             forwards one host variable, and -n previews the plan.
  usage      Codex, Claude and Cursor usage windows from the sessions already
             on this device. --json prints schema fluttairbar.usage.v1.
             Never prints tokens, emails or account ids, and never rewrites
             a credentials file.
  skills     Agent skills (folders with a SKILL.md) from collections listed
             in ~/.config/fluttairbar/skills.toml, linked into every coding
             agent here (Claude Code, Codex, OpenCode, Pi, Cursor Agent, more
             with [[agent]]): per skill and agent linked, via another folder
             the agent reads, a copy, off or missing, and how often each
             agent loaded it in the last 30 days. `+"`instructions`"+` in the
             settings names one file linked as every agent's global
             instructions. install links (a folder in the way is moved to
             ~/.local/share/fluttairbar/retired only with --replace), add
             registers a folder or clones a git URL into ~/Documents/github,
             remove unregisters (folders and links stay), off removes one
             agent's link and keeps the skill out of install --all, on
             links it again. settings prints the settings in use;
             --settings FILE (- for standard input) reads others, read
             only for -.
  hooks      Agent hooks declared in a hooks.toml in each folder listed in
             ~/.config/fluttairbar/hooks.toml, per agent here: installed,
             missing, different (its command with another event, matcher
             or timeout) or no hooks (an agent without hook settings).
             install adds a hook to its agent's settings once (Claude Code:
             ~/.claude/settings.json), remove takes it out; both keep a
             dated copy (FILE.bak-DATE), change nothing else and refuse a
             result that does not read back as intended. --replace puts a
             different one as hooks.toml says. add registers a folder.
  quiz       Asks every agent here with an ask line the questions in
             quiz.txt beside the shared instructions, in a fresh session
             from an empty folder with no tools, and checks the answers.
             Uses the agents' own subscriptions: run it when you mean it.
  conversations
             Verify compares local JSONL records with the compressed archive.
             Pack writes Claude Code and Codex history to
             ~/Backups/conversations/DEVICE (every word, screenshots left
             out, gzip, only changed files, never deletes); copy packs both
             devices of each [[pair]] in ~/.config/fluttairbar/
             conversations.toml and rsyncs each side to the other over SSH,
             never --delete (--rsh NAME=COMMAND and --host NAME=USER@HOST
             say how to reach a device, --pack NAME=COMMAND what packs
             there when fluttairbar-cli is not installed on it, --bwlimit
             KBPS caps it when the settings set none). exclude = ["TEXT"]
             in the settings (or --exclude TEXT) leaves out every project
             whose path contains TEXT: never packed, never copied in either
             direction, and its lines left out of the slim history files;
             status says how many projects each entry leaves out. Excluding
             only stops copying and deletes nothing: copies of its sessions
             made before stay where they are.
  version    Print the version.

JSON: --json, --format json or -o json. A change asks first: -y approves it,
-n shows what it would do and changes nothing, and without a terminal to ask
on it stops with exit 3. --with-text adds the text view to the JSON.

Harness ids: %s

Exit codes: 0 done (also when a provider is signed out), 1 failed (an update,
a sync, a change, or a quiz answer not as expected), 3 needs approval, 64
wrong usage.
`, ids)
}

func runCLI(args []string, in io.Reader, out, errOut io.Writer) int {
	if len(args) == 0 {
		_, _ = io.WriteString(errOut, cliHelp())
		return 64
	}
	command := args[0]
	rest := make([]string, 0, len(args)-1)
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if (arg == "--format" || arg == "-o") && i+1 < len(args) && args[i+1] == "json" {
			rest = append(rest, "--json")
			i++
		} else if arg == "--format=json" || arg == "-ojson" {
			rest = append(rest, "--json")
		} else {
			rest = append(rest, arg)
		}
	}
	if command == "--help" || command == "-h" || command == "help" {
		_, _ = io.WriteString(out, cliHelp())
		return 0
	}
	for _, a := range rest {
		if a == "--" {
			break
		}
		if a == "--help" || a == "-h" {
			_, _ = io.WriteString(out, cliHelp())
			return 0
		}
	}
	switch command {
	case "isolation":
		return audit.RunIsolation(rest, in, out, errOut)
	case "privacy":
		return audit.RunPrivacy(rest, in, out, errOut)
	case "codex-project":
		return audit.RunCodexProject(rest, in, out, errOut)
	case "wrap":
		return audit.RunWrap(rest, in, out, errOut)
	case "harnesses":
		return harnesses.Run(rest, in, out, errOut)
	case "usage":
		return usage.Run(rest, in, out, errOut)
	case "skills":
		return skills.Run(rest, in, out, errOut)
	case "hooks":
		return hooks.Run(rest, in, out, errOut)
	case "quiz":
		return quiz.Run(rest, in, out, errOut)
	case "conversations":
		return conversations.Run(rest, in, out, errOut)
	case "version", "--version":
		_, _ = fmt.Fprintf(out, "fluttairbar-cli %s\n", Version)
		return 0
	}
	_, _ = fmt.Fprintf(errOut, "Unknown command: %s\n%s", command, cliHelp())
	return 64
}

func main() {
	os.Exit(runCLI(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
