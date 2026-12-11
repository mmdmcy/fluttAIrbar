# Privacy, platforms and future work



- Tokens stay on your machine; fluttAIrbar does not upload them to any fluttAIrbar server.
- HTTP calls go to OpenAI / Anthropic / Cursor endpoints only, using your existing session.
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
