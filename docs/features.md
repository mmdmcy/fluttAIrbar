# Features

What the tray panel and fluttairbar-cli do, in the v0.1 release.

- Codex / ChatGPT: session (5h) and/or weekly usage meters (weekly-only plans show just Weekly)
- Claude (Claude Code subscription): 5-hour, weekly and model-specific weekly meters, on by default when a Claude Code session exists
- Banked **limit reset credits** with double-confirm redeem
- Cursor plan usage % (opt-in from the Settings view; paused by default)
- System tray icon + tooltip; click to open the panel
- Supports quiet `--background` launch for desktop login integration
- Verified allowlisted updates for Pi, Codex, Claude Code, Antigravity CLI, Grok Build, OpenCode, and Vercel Labs fx
- Detects when Codex's self-updating background daemon outruns the installed CLI and offers a one-click sync to the daemon's exact version
- Redacted configuration overview with one-click file opening
- Manual Codex capability controls for standalone user skills, installed plugins, and whole MCP servers
- Optional Codex terminal shortcut installer for `codexunsafe` and `codexunsaferesume`
- Dark mode by default (toggle in header)
- Refresh only on demand from the panel or tray menu
- `fluttairbar-cli`: harness check and usage meters as text or JSON for scripts and fleet tools
- Agent management in `fluttairbar-cli`: one collection of skills and one instructions file linked into every coding agent, agent hooks from a collection added to each agent's settings, a quiz of what each agent knows, and a kept, slim copy of Claude Code, Codex and Antigravity history on two devices ([Agent management](cli.md#agent-management))
