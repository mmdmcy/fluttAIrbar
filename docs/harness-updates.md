# Harness updates, Codex packs and shortcuts

Contents: [Harness updates](#harness-updates) · [Codex capability packs](#codex-capability-packs) · [Optional Codex terminal shortcuts](#optional-codex-terminal-shortcuts) · [OpenRouter notes](#openrouter-notes)

Harnesses are the AI command-line tools fluttAIrbar checks and updates.

## Harness updates

The harness view scans only this fixed allowlist: `pi`, `codex`, `claude`,
`grok`, `cursor-agent`, `opencode`, `fx`, `ori`, `zcode`, and `agy`. It never accepts an
arbitrary package or shell command. Open the labeled `Harnesses` button in the
panel header, expand any harness to see its config files, and use its
individual `Update` action or the safe `Update all` button. The default
terminal command is read-only:

```bash
dart run tool/update_harnesses.dart
dart run tool/update_harnesses.dart --only pi,codex
```

After reviewing the result, explicitly opt in to updates:

```bash
dart run tool/update_harnesses.dart --update
```

The terminal updater checks npm and fx releases against their public release
timestamp and installs the newest stable release that is at least 14 days old
(for npm, from the registry's `time` map; prereleases and versions newer than
npm's `latest` tag are never chosen; for a GitHub release only the latest one is
looked at). The scan shows it as `eligibleVersion` beside `latestVersion`, and
the update is verified against it. If release metadata cannot be verified, the
update is skipped. The scan also notes a copy of the same CLI in npm's
configured global prefix that is not the copy PATH runs (`otherCopies`), where a
self-updater such as Codex's may write without reaching the binary that runs. In the GUI, an individual
`Update now` or confirmed `Update all` explicitly allows an early release, but
only for the fixed allowlist and only when metadata is verified. Grok Build uses
its own official non-npm channel and is labeled separately in the panel.
Claude Code's native install (`~/.local/bin/claude`) is labeled the same way:
its latest version comes from Anthropic's official release channel
(`https://downloads.claude.ai/claude-code-releases/latest`, or `stable` when
`autoUpdatesChannel` in `~/.claude/settings.json` says so) and its update action
is `claude update`. An npm install of `@anthropic-ai/claude-code` is detected
by its location under `node_modules` and follows the npm path instead,
including the 14-day release-age gate and the scoped exemption described
below. Cursor
Agent is shown as manual-only until it exposes a reliable update check; the app
will not guess or run its updater. Ori is a launcher/adapter for other
harnesses, not a standalone agent runtime. ZCode is shown for configuration
access but has no safe updater command.

When updating Codex, Claude Code (npm) or OpenCode, fluttAIrbar exempts the selected CLI and its
platform binary packages from npm's configured minimum release age for that
install, including child npm processes started by the installer. Other
dependencies retain the age gate; the user's npm configuration is unchanged.
Codex discovery checks all npm installations visible on PATH and updates each
outdated copy in its owning prefix, so terminal and tray launches stay current.

### Background daemon sync

Codex runs a background app-server daemon that updates itself on an hourly
schedule, outside npm, so it regularly runs a newer version than the
npm-installed CLI. That skew makes every Codex launch prompt about
"incompatible feature settings". fluttAIrbar's Codex scan queries
`codex app-server daemon version` and flags the mismatch. When the daemon is
ahead, the panel offers `Sync to daemon`, `Update all` includes the sync, and
the terminal tool accepts a dedicated flag:

```bash
dart run tool/update_harnesses.dart --sync-codex-daemon
```

Syncing installs the daemon's exact version into every npm copy of Codex on
PATH. Because that version already runs on the machine — it was installed by
Codex's own updater — the sync applies the same scoped release-age exemption
as a confirmed early update, and only for `@openai/codex`.

The durable local harness context is documented in
[`docs/harnesses/context.md`](harnesses/context.md), with one runbook per
harness in [`docs/harnesses/`](harnesses/).

## Codex capability packs

Open the panel view menu and choose `Capabilities`, then press `Scan`. The
panel can independently enable or disable standalone skills discovered in
`$HOME/.agents/skills` and `$CODEX_HOME/skills`, installed Codex plugins, and
whole MCP servers by editing `$CODEX_HOME/config.toml`. System-bundled and
repository-scoped skills are not included in this user-level view. Confirm
changes only while Codex is idle; fluttAIrbar never restarts or interrupts a
running CLI. Restart Codex manually, then scan again.

The repository also includes a first-party Codex port of the official Cursor
pstack source. Install it deliberately from the local marketplace before
scanning:

```bash
codex plugin marketplace add .
codex plugin add pstack@fluttairbar-local
```

See [`plugins/pstack/README.md`](../plugins/pstack/README.md) and the
[`Codex capability research notes`](harnesses/codex-capability-packs.md)
for the port boundary, categories, attribution, and safety model.

## Optional Codex terminal shortcuts

Open the panel view menu, choose `Settings`, and expand `Codex terminal
shortcuts` if you want the two local shortcuts used by this machine:

```text
codexunsafe
codexunsaferesume
```

The installer is opt-in. It writes executable, shell-independent wrappers to
`~/.local/bin`, preserves the exact Codex argument profiles, and refuses to
replace files it did not create. If `~/.local/bin` is not already on the
current PATH or in the detected Bash, Zsh, or Fish startup file, it adds a
managed PATH block and tells the user to open a new terminal. Repair and
Uninstall are available later; Uninstall removes only fluttAIrbar's files and
its own PATH block. Codex itself, credentials, and other shell configuration
are not changed apart from that managed PATH block.

## OpenRouter notes

Grok Build may list multiple Inkling entries: `thinkingmachines/inkling` is
the large paid model, while `thinkingmachines/inkling:free` is its restricted
free route. OpenRouter also lists `thinkingmachines/inkling-small:free` as a
separate smaller free model. The official Ori guide supports Claude Code,
Codex, Grok Build, Hermes, OpenCode, Pi, Prime Agent, and DeepSeek Harness;
these are agent runtimes, while Ori is their launcher/adapter. A free route
can still apply a narrower provider-side client check: the verified Pi,
Codex, and OpenCode paths accept both Inkling IDs, while the current Grok
request path returns `403` for them and succeeds for Ox Alpha. See the
[cross-harness request matrix](harnesses/context.md) before treating a
visible model alias as usable. The harness overview shows provider/model hints
without printing API keys, so use it to confirm that the selected model and
provider match the command you are actually running.
