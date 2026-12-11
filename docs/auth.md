# Authentication

fluttAIrbar does not sign in. It reads the sessions the CLIs already keep on the device.

fluttAIrbar never asks for your password. It reads local sessions and calls the same unofficial usage APIs CodexBar uses.

`~/.codex/auth.json` is read-only by default. When the Codex session is older
than 8 days fluttAIrbar reports it as stale (run `codex` to renew it) instead of
refreshing the token itself, because rewriting the file while the Codex CLI
refreshes it too can log the CLI out. If you prefer fluttAIrbar to renew a stale
session and write it back, enable **Renew stale session in auth.json** in the
`Settings` view (stored locally, off by default).

The Claude Code session is always read-only. fluttAIrbar never refreshes the
Claude token or rewrites the credentials; when the stored access token has
expired it reports `expired: run claude to renew it`, and starting `claude`
renews it. Claude usage is polled by default only when a Claude Code session
exists, and can be paused or enabled in the `Settings` view.

| Provider | Where tokens come from | API |
|----------|------------------------|-----|
| Codex | `~/.codex/auth.json` (Codex CLI session) | `GET https://chatgpt.com/backend-api/wham/usage` |
| Reset credits | Same OAuth | `GET .../wham/rate-limit-reset-credits` · `POST .../consume` (double-confirm in UI) |
| Claude | Claude Code session: `~/.claude/.credentials.json` (`$CLAUDE_CONFIG_DIR/.credentials.json` when set) on Linux and Windows, Keychain item `Claude Code-credentials` on macOS (falls back to the file) | `GET https://api.anthropic.com/api/oauth/usage` with `anthropic-beta: oauth-2025-04-20`, the endpoint Claude Code's `/usage` view uses |
| Cursor | Cursor app `state.vscdb` (`cursorAuth/accessToken`) or `~/.config/cursor/auth.json` | `GET https://cursor.com/api/usage-summary` |

### Prerequisites

**Codex / ChatGPT**

```bash
# Codex CLI (fluttAIrbar reuses this session)
codex login
```

**Claude**

```bash
# Claude Code (fluttAIrbar reuses this session)
claude
```

Sign in once with a Claude subscription (Pro, Max, Team or Enterprise). An
API-key-only setup has no subscription usage windows and reads as signed out.
On macOS the first read can show a Keychain prompt for the
`Claude Code-credentials` item.

**Cursor**

Cursor polling is paused by default. If you later resubscribe, open the
`Settings` view from the panel's view menu and enable it there, then sign in to
the Cursor desktop app (or Cursor CLI) so a local access token exists.
