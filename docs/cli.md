# Command line and agent management

Contents: [Linux project sessions](#linux-project-sessions) · [Agent management](#agent-management)

`fluttairbar-cli` reports the harnesses and usage, and manages skills and hooks for each coding agent.

`fluttairbar-cli` is the headless command-line tool. It is implemented in pure
Go (`cli/`, standard library only, `CGO_ENABLED=0`), so a single host builds
static binaries for Linux, macOS, and Windows without Flutter or Dart on target
devices, and it is what fleet tools call. Build it with Go:

```bash
cd cli
CGO_ENABLED=0 go build -trimpath -o ~/.local/bin/fluttairbar-cli ./cmd/fluttairbar-cli
# Cross-compile for macOS (Apple Silicon) or Windows:
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o fluttairbar-cli-darwin-arm64 ./cmd/fluttairbar-cli
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o fluttairbar-cli-windows-amd64.exe ./cmd/fluttairbar-cli
```

The Dart entrypoint (`dart run tool/fluttairbar_cli.dart`) stays in the repo
for the Flutter desktop app's shared tests and Linux tray installer
(`tool/install_linux.sh`).

For AI agents, [`skills/fluttairbar/SKILL.md`](../skills/fluttairbar/SKILL.md) is
an [Agent Skill](https://agentskills.io) that tells any coding agent (Claude
Code, Codex, OpenCode, Pi, Cursor, ...) how to use `fluttairbar-cli`: which
command answers which question, how to read the JSON, and to ask before
updating. Link the folder into your agent's skills folder, for example
`ln -s "$PWD/skills/fluttairbar" ~/.claude/skills/fluttairbar`.

```text
fluttairbar-cli harnesses [--json] [--only ID,ID] [--update] [--sync-codex-daemon]
fluttairbar-cli usage [--json]
fluttairbar-cli version
fluttairbar-cli --help
```

`harnesses` is the same command as `dart run tool/update_harnesses.dart` (that
script stays and runs the same code). Without a flag it only reads: installed
version, latest release, update source and redacted config files per harness.
`--update` and `--sync-codex-daemon` behave as described under
[Harness updates](harness-updates.md). The JSON is a list with one object per
harness: `id`, `name`, `installed`, `path`, `currentVersion`, `latestVersion`,
`daemonVersion`, `daemonAhead`, `publishedAt`, `updateAvailable`,
`ageGateSatisfied`, `updateSource` (`npm`, `githubRelease` or
`officialChannel`), `checkError` and `configs`.

`usage` prints one line per provider, or with `--json` one document:

```json
{
  "schema": "fluttairbar.usage.v1",
  "providers": [
    {
      "id": "claude",
      "state": "ok",
      "detail": "Read from the Claude Code session.",
      "plan": "max",
      "windows": [
        {"id": "session", "label": "5 hours", "used_percent": 3.0, "resets_at": "2026-11-01T17:59:59.635Z"},
        {"id": "weekly", "label": "7 days", "used_percent": 47.0, "resets_at": "2026-11-03T07:59:59.635Z"},
        {"id": "weekly-opus", "label": "7 days · Opus", "used_percent": 86.0, "resets_at": "2026-11-03T07:59:59.635Z"}
      ]
    }
  ]
}
```

- `providers` always lists `codex`, `claude` and `cursor`, in that order.
- `state` is one of `ok`, `signed-out`, `expired`, `stale`, `paused` or
  `error`; `detail` is one plain sentence saying what happened and what to run.
  A `stale` Codex session still carries its windows when the fetch worked.
- `plan` is the provider's plan name (`pro`, `max`, `plus`, ...) or `""`.
- `windows[].id` is `session`, `weekly`, `weekly-<model>` for model-specific
  weekly limits, `plan` for Cursor's billing cycle, or a slug of a new window
  name; unknown windows from the provider are passed through, never fatal.
  `resets_at` is ISO-8601 UTC or `null`.
- Paused providers follow the app's `Settings` (Cursor off by default, Claude
  on when a session exists). The CLI never rewrites a credentials file, even
  when the app may renew Codex, and never prints tokens, emails or account ids.
- The compiled binary cannot load SQLite, so it reads Cursor only from
  `~/.config/cursor/auth.json`; when only the Cursor app's database holds the
  session it says so with state `error` instead of guessing.

Exit codes: `0` when the command ran (also when a provider is signed out or
expired), `1` when an update, a sync or a change failed (or a quiz answer was
not as expected), `3` when a change needs approval, `64` for wrong usage.

## Linux project sessions

Preview with `fluttairbar-cli codex-project -n` and install with
`fluttairbar-cli codex-project -y`. Start `codex -p project` from the
project root. The default profile and existing sessions stay unchanged.
A differing profile is left alone.

The profile limits Codex shell commands. Commands outside the permitted
scope fail without an approval prompt. Git metadata is read-only and
the shell has no network access. Run commits and pushes separately.
Avoid starting from a home directory or a parent of multiple repositories.
The environment-file filters scan up to 12 levels. Keep secrets outside
the checkout. Review connectors and hooks separately.

## Agent management

The same command line manages the coding agents on a device: one collection
of [Agent Skills](https://agentskills.io) linked into every agent, one
instructions file every agent starts with, hooks added to each agent's own
settings, a quiz of what an agent knows
before it opens a project, and a kept copy of the Claude Code, Codex and
Antigravity (`agy`) conversation history. It works on its own; a fleet tool can run it on each
device over SSH with `--format json` and present the answers.

```text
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
fluttairbar-cli conversations [pack | copy [-n]] [--exclude TEXT]... [--json]
```

A change asks first: `-y` approves it, `-n` shows what it would do and
changes nothing, and without a terminal to ask on it stops with exit `3`.
`--json` is also spelled `--format json` or `-o json`; with `--json`, an error
is `{"error": {"code", "exit", "message", "hint"}}` on stdout. `--with-text`
adds the text view to the JSON as `text`.

**Skills.** `~/.config/fluttairbar/skills.toml`:

```toml
collections = ["~/Documents/github/myskills", "~/Documents/github/team/skills"]
instructions = "~/Documents/github/team/agents/AGENTS.md"

[off]
pi = ["safe-yeet"]       # skills switched off for one agent

[[agent]]                # an agent the built-in table lacks, or a change to one
id = "gemini"
name = "Gemini CLI"
dir = "~/.gemini/skills"
reads = ["~/.agents/skills"]
```

Built in: Claude Code, Codex, OpenCode (it also reads `~/.claude/skills`), Pi
(also `~/.agents/skills`), Cursor Agent and Antigravity (`agy`,
`~/.gemini/config/skills`, also `~/.agents/skills`, instructions at
`~/.gemini/config/GEMINI.md`). `skills` reports
(`fluttairbar.skills.v1`) the collections and their commit, and per skill and
agent `linked`, `via DIR` (linked in another folder the agent reads), `copy`,
`link -> TARGET`, `off` or `missing`, with how many sessions of the last 30
days loaded it (from Claude Code, Codex, Pi and Antigravity history) and what keeps an
agent from seeing it (a SKILL.md without a header, name or description).
`install` links skills, and with `--all` also links the shared instructions file as each
agent's own (`~/.claude/CLAUDE.md`, `~/.codex/AGENTS.md`, ...) while removing
symlinks pointing into registered collections for skills switched `off` or
retired (missing `SKILL.md` or dangling); real folders and external links are
untouched, and it refuses to link a missing instructions file. Nothing is overwritten: a folder or file in the
way is moved to `~/.local/share/fluttairbar/retired/` only with `--replace`.
`off` removes one agent's link (never a copy, never the skill) and keeps the
skill out of `install --all`; `on` links it again. `add` registers a folder,
or clones a git URL into `~/Documents/github/NAME` first; `remove` only
unregisters. `--settings FILE` reads other settings (`-` reads them from
standard input, read only, so a fleet tool can apply one device's list on
another); `skills settings` prints the settings in use.

**Hooks.** A hook collection is a folder with a `hooks.toml`:

```toml
[[hook]]
name = "promise-check"
agent = "claude"             # the agent id that runs it
event = "Stop"               # as that agent spells it
command = "python3 -I {dir}/promise-check.py"   # {dir}: this folder
timeout = 10                 # optional, seconds
matcher = "Bash"             # optional, for tool events
description = "What it does"
```

`~/.config/fluttairbar/hooks.toml` lists the collections
(`collections = ["~/Documents/github/team/agents/hooks"]`); `hooks add
~/PATH` registers one. An agent has hooks when its entry in the agent table
names a hook settings file, a JSON file with a `hooks` object in Claude
Code's shape: built in for Claude Code (`~/.claude/settings.json`) and Codex
(`~/.codex/hooks.json`), or Antigravity's native named-block format
(`~/.gemini/config/hooks.json`, `hooks_format = "antigravity"`); an `[[agent]]` in skills.toml can set
`hooks = "~/PATH"` for another agent that reads the same shape. Codex runs a
hook from that file only once its exact definition is trusted (its `/hooks`
review); its entry's `hook_trust = ["codex", "app-server"]` names the app
server `hooks` asks for each hook's trust (`hooks/list`), and `install` has
it record the trust of the hooks it adds or finds untrusted
(`config/batchWrite`, `[hooks.state."KEY"] trusted_hash` in Codex's
config.toml, kept as `config.toml.bak-DATE` first). `hooks` reports
(`fluttairbar.hooks.v1`) each hook's state for its agent: `installed`,
`untrusted` (installed, not trusted by an agent with `hook_trust`), `missing`,
`different` (its command with another event, matcher or timeout), `no hooks`
(the agent has none),
`not here`, `unknown agent` or `unreadable`; hooks in an agent's settings that
no collection declares are listed as `others`. A hook is known by its
command. `install` adds a missing hook once, as a matcher group of its own;
`remove` takes every entry of its command out. Both keep the file as it was
next to it (`settings.json.bak-DATE`, then `-2`, `-3`, ...), keep its
permissions and a link to it, change nothing else, and refuse a file that is
not valid JSON or a result that does not read back as intended; a
`different` hook is put as `hooks.toml` says only with `--replace`.

**Quiz.** `quiz.txt` beside the shared instructions: a line starting with `?`
is a question, the `=` lines under it are accepted answers (any one,
case-insensitive), `#` lines are comments; an answer that appears in its own
question is refused. Each agent with a one-shot mode (Claude Code, Codex) is
asked every question from an empty folder with no tools, so only what it
knows before opening a project counts. It uses the agents' own
subscriptions: run it when you mean it. Exit `1` when an answer was not as
expected.

**Conversations.** History is kept, always: nothing deletes or prunes a
session, only the projects you `exclude` are left out, and a copy never
touches its source. `pack` writes a slim copy
of this device's history (Claude Code `~/.claude/projects` and
`history.jsonl`; Codex `sessions`, `archived_sessions`, `history.jsonl`,
`session_index.jsonl`; Antigravity `~/.gemini/antigravity-cli/history.jsonl`
and `brain/<id>/.system_generated/logs/transcript.jsonl` only, skipping media,
logs and scratch files) to `~/Backups/conversations/DEVICE/`: every word kept,
screenshots replaced by a note of their size, gzip, only files that changed.
`copy` packs both devices of each pair and rsyncs each side's folder to the
other, never with `--delete`; the other device needs `fluttairbar-cli` too.
`~/.config/fluttairbar/conversations.toml`:

```toml
bwlimit_kbps = 1000      # upload cap per copy in KB/s (0 = none)
exclude = ["/Documents/acme", "acme-intern"]   # projects never packed or copied

[[pair]]
devices = ["laptop", "desktop"]

[[extra]]                # a folder copied (compressed, as it is) with a device's history
device = "desktop"
path = "/srv/backups/old-sessions"
```

`copy` reaches the other device with `ssh -o BatchMode=yes NAME`;
`--rsh NAME=COMMAND` and `--host NAME=USER@HOST` change that per device, and
`--bwlimit KBPS` caps the upload when the settings set no cap. When a device
does not have `fluttairbar-cli` installed yet, `--pack NAME=COMMAND` names a
fallback shell command that packs there; it must write the same slim copy to
`~/Backups/conversations/NAME` and print a JSON report with a
`schema_version`. The status
(`fluttairbar.conversations.v1`) lists the copies held here, the last copy in
each direction and, in `behind`, each direction that keeps failing with for
how many days. To copy every night, run `fluttairbar-cli conversations copy`
from a systemd user timer or cron. Unreachable peers (SSH exit 255) are
recorded as `failed` with `"unreachable": true` so `behind` tracks them while
`copy` exits 0; real pack or copy errors exit 1.

`exclude` (or `--exclude TEXT`, added to the settings' list) keeps projects
off the other device, for example an employer's: a project whose path
contains one of its entries is never packed and never copied, in either
direction. Claude Code's project folder name is its path; a Codex session
names the folder it ran in (`cwd`, or `<cwd>` in older sessions), and one
that names none is copied. Antigravity history lines name their `workspace`,
and matching `conversationId` entries exclude both the history line and
`brain/<id>/.system_generated/logs/transcript.jsonl.gz` (plus any transcript
carrying a matching structured top-level `workspace` field). Paths are compared the way Claude Code spells
them in folder names (`/`, `.`, `_` and `-` are one character to it) and
without regard to case, so an entry leaves out at least what it names. The
lines of those projects are left out of the slim `history.jsonl` and
`session_index.jsonl` (written again at each pack). `copy` passes the list to
the other side's pack, and refuses to copy from a side whose report does not
say it applied it (an older fluttairbar-cli, or a `--pack` command that does
not take `--exclude TEXT` and report `exclude`). Excluding only stops
copying and deletes nothing: copies of those sessions made before stay where
they are, on both devices, and are not sent on (the pack names them in
`excluded_paths`). The status and the pack report, per entry, how many
projects and sessions it leaves out (`excluded`: `match`, `projects`,
`sessions`); an entry at 0 names nothing here. An `[[extra]]` folder is
copied as it is.
