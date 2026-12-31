# Privacy, platforms and future work

## Inspect a device

Run `fluttairbar-cli privacy` locally. Add `--json` for a timestamped
`fluttairbar.privacy.v1` snapshot. To inspect a managed Windows desktop,
run `fluttairbar-cli privacy --windows-device NAME` from the machine with
lmice access. The command starts no agents and sends no model requests.

On Linux, commands indicate files found in PATH. Separately,
`desktopVersions.zcode` reports the version in the filename of an executable
AppImage referenced by the user's ZCode menu entry, or unknown. This does
not verify publisher, package contents, active provider or running state. The ZCode full-retention boolean concerns local model diagnostics only.
False means bounded logging. It says nothing about account training.
Counts use established
non-loopback TCP sockets visible to ss under exact process names. A shared
Python or Node process may hide an agent. The flags describe this shell
and selected Codex user settings. Other profiles and command overrides
can differ.

Windows matches process names including Gemini, its launcher and crash handler, Claude, Zed, Hermes Agent,
Kimi, its web bridge and DeepSeek Harness. A name match cannot
authenticate the binary or distinguish every CLI from its desktop app.
It reads process counts, file versions, TCP counts, user environment
flags, Zed telemetry switches and the default Hermes provider and shared
metrics when recognizable. Codex reports allowlisted user-level provider,
sandbox and approval settings. Profile overrides, alternative endpoints,
launch flags and fallback routes can differ. These fields cannot identify
the actual recipient or effective access of a running session.
Gemini diagnostics and the DeepSeek Harness session-log switch are
local choices. The latter requires a single default-home profile and
the canonical desktop patch without a home override. Missing or
ambiguous values stay unknown. Neither switch proves that model training,
other analytics or feedback uploads are off.

A DNS hint is a cached address match against a fixed domain list.
Shared addresses can match unrelated services. An empty list can also
mean the cache was unavailable. No lookup is sent. Neither a connection
nor a cache match establishes what was sent. A zero count can miss
short connections, subprocesses, proxies or UDP.

Use `--compare FILE.json` with an earlier single-device JSON report from
the same machine. The caller selects the matching device. The report
omits machine identifiers. The comparison tracks settings, command
presence, Windows app starts and stops, visible version changes and
listener counts. It excludes transient connection counts and DNS hints.
Compare idle and synthetic-task snapshots after each update. Keep snapshots
private. Check the inference provider, account controls, retention and plugins
separately. An unset flag means the auditor did not find an explicit setting.

## Leftover residue scan

`fluttairbar-cli privacy` includes a read-only `leftovers` section in both text
and JSON output. It checks well-known paths and, on macOS, allowlisted Keychain
label names left behind by uninstalled or retired AI tools.

- Only items whose matching app or CLI is absent are marked `leftover`.
- Preserved conversation history (`~/.claude/projects` and
  `~/.claude/history.jsonl`) is always marked `history` and never flagged as
  removable residue.
- Active tools are skipped: for example, `~/.codex`, `~/.local/bin/codex`,
  `~/.config/cursor`, and the macOS Keychain label `Codex MCP Credentials` are
  never flagged.
- Linux checks Claude Desktop/Code, ChatGPT Desktop, Cursor Desktop (uppercase
  `Cursor` folders only), and Windsurf paths.
- macOS checks Claude Desktop/Code, ChatGPT Desktop, and Codex Desktop app
  residue plus Keychain metadata labels (`Claude Code-credentials`,
  `Claude Safe Storage`, `Claude Key`, `Codex Safe Storage`) via
  `security dump-keychain` without `-d`.
- Windows checks `%APPDATA%\Claude` and `%LOCALAPPDATA%\AnthropicClaude` when
  Claude Desktop is absent.
- The scan never reads file contents, decrypts secrets, inspects browser or
  messenger profiles, or emits absolute home directory paths.

## Other operations

- Tokens stay on your machine; fluttAIrbar does not upload them to any fluttAIrbar server.
- Usage queries contact the corresponding account provider. Release checks also contact distribution services.
- The Claude Code session and `~/.claude.json` are never shown or rewritten; only the plan name, usage percentages and reset times leave the credentials reader.
- Reset credits are redeemed only after **two** confirmation dialogs; each redeem requires an explicit credit id.
- Harness scanning reads file presence and redacted provider/model hints; credential contents are never shown.
- Codex shortcut installation is opt-in and only removes files or PATH blocks it owns.
- Updates run fixed, reviewed argument lists; GUI early updates require explicit confirmation.

The macOS target is intentionally unsandboxed because the app must read and
manage user-level CLI credentials, configuration, skills, and shortcut files.
This is suitable for a personal/local install; App Store distribution would
require a different security-scoped access design.

## Platforms

| OS | Status |
|----|--------|
| Linux | Primary (tested) |
| Windows | Same codebase (`flutter run -d windows`) |
| macOS | Native arm64 tested (`flutter run -d macos`) |

## Future

- More providers if useful

## License

MIT — see [LICENSE](../LICENSE).

Unofficial project; not affiliated with OpenAI, Anthropic, Cursor, or CodexBar.
