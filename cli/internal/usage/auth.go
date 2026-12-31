package usage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	claudeKeychainService = "Claude Code-credentials"
	claudeSecurityTool    = "/usr/bin/security"
	codexStaleAfter       = 8 * 24 * time.Hour
)

type usageState string

const (
	stateOK        usageState = "ok"
	stateSignedOut usageState = "signed-out"
	stateExpired   usageState = "expired"
	stateStale     usageState = "stale"
	statePaused    usageState = "paused"
	stateError     usageState = "error"
)

type authErrorKind int

const (
	errAuthGeneric authErrorKind = iota
	errSignedOut
	errSessionExpired
)

type authError struct {
	kind    authErrorKind
	message string
}

func (e *authError) Error() string { return e.message }

func newSignedOutError(msg string) error {
	return &authError{kind: errSignedOut, message: msg}
}

func newExpiredError(msg string) error {
	return &authError{kind: errSessionExpired, message: msg}
}

func newAuthError(msg string) error {
	return &authError{kind: errAuthGeneric, message: msg}
}

type usageEnv struct {
	home            string
	configHome      string
	xdgConfigHome   string
	appData         string
	claudeConfigDir string
	codexHome       string
	goos            string
	readKeychain    func(ctx context.Context) (string, bool)
	querySQLite     func(ctx context.Context, dbPath, query string) (string, bool, error)
}

func systemEnv() usageEnv {
	home := os.Getenv("HOME")
	if home == "" {
		home = os.Getenv("USERPROFILE")
	}
	xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	appData := strings.TrimSpace(os.Getenv("APPDATA"))
	configHome := xdg
	if configHome == "" {
		if runtime.GOOS == "windows" && appData != "" {
			configHome = appData
		} else if home != "" {
			configHome = filepath.Join(home, ".config")
		}
	}
	return usageEnv{
		home:            home,
		configHome:      configHome,
		xdgConfigHome:   xdg,
		appData:         appData,
		claudeConfigDir: strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")),
		codexHome:       strings.TrimSpace(os.Getenv("CODEX_HOME")),
		goos:            runtime.GOOS,
		readKeychain:    readClaudeKeychain,
		querySQLite:     runSQLiteQuery,
	}
}

func readClaudeKeychain(ctx context.Context) (string, bool) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, claudeSecurityTool, "find-generic-password", "-s", claudeKeychainService, "-w")
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	secret := strings.TrimSpace(string(out))
	if secret == "" {
		return "", false
	}
	return secret, true
}

func runSQLiteQuery(ctx context.Context, dbPath, query string) (string, bool, error) {
	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil {
		return "", false, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, sqliteBin, "-readonly", dbPath, query)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if runErr := cmd.Run(); runErr != nil {
		return "", true, fmt.Errorf("sqlite3 query failed")
	}
	return strings.TrimSpace(stdout.String()), true, nil
}

type claudeCredentials struct {
	accessToken      string
	subscriptionType string
	expiresAt        *time.Time
}

func (c *claudeCredentials) isExpiredAt(now time.Time) bool {
	if c.expiresAt == nil {
		return false
	}
	return !now.UTC().Before(c.expiresAt.UTC())
}

func claudeCredentialsPath(env usageEnv) string {
	if env.claudeConfigDir != "" {
		return filepath.Join(env.claudeConfigDir, ".credentials.json")
	}
	return filepath.Join(env.home, ".claude", ".credentials.json")
}

func loadClaudeAuth(ctx context.Context, env usageEnv) (*claudeCredentials, error) {
	if env.goos == "darwin" && env.claudeConfigDir == "" && env.readKeychain != nil {
		if secret, ok := env.readKeychain(ctx); ok {
			return parseClaudeCredentials(secret)
		}
	}
	path := claudeCredentialsPath(env)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, newAuthError("Claude Code credentials could not be read. Run claude to sign in again.")
	}
	return parseClaudeCredentials(string(data))
}

func parseClaudeCredentials(contents string) (*claudeCredentials, error) {
	var decoded map[string]any
	if err := json.Unmarshal([]byte(contents), &decoded); err != nil || decoded == nil {
		return nil, newAuthError("Claude Code credentials are not valid JSON. Run claude to sign in again.")
	}
	oauth, ok := decoded["claudeAiOauth"].(map[string]any)
	if !ok {
		return nil, nil
	}
	token, ok := oauth["accessToken"].(string)
	if !ok || strings.TrimSpace(token) == "" {
		return nil, nil
	}
	plan := ""
	if p, ok := oauth["subscriptionType"].(string); ok && p != "" {
		plan = p
	}
	return &claudeCredentials{
		accessToken:      token,
		subscriptionType: plan,
		expiresAt:        parseClaudeExpiry(oauth["expiresAt"]),
	}, nil
}

func parseClaudeExpiry(v any) *time.Time {
	switch val := v.(type) {
	case float64:
		t := time.UnixMilli(int64(val)).UTC()
		return &t
	case json.Number:
		if n, err := val.Int64(); err == nil {
			t := time.UnixMilli(n).UTC()
			return &t
		}
		if f, err := val.Float64(); err == nil {
			t := time.UnixMilli(int64(f)).UTC()
			return &t
		}
	case string:
		if t, err := parseTimestampString(val); err == nil {
			utc := t.UTC()
			return &utc
		}
	}
	return nil
}

type codexCredentials struct {
	accessToken string
	accountID   string
	stale       bool
}

func codexAuthPath(env usageEnv) string {
	if env.codexHome != "" {
		return filepath.Join(env.codexHome, "auth.json")
	}
	return filepath.Join(env.home, ".codex", "auth.json")
}

func loadCodexAuth(env usageEnv, now time.Time) (*codexCredentials, error) {
	path := codexAuthPath(env)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, newSignedOutError("No ChatGPT/Codex credentials found.\nRun `codex login` (writes ~/.codex/auth.json).")
		}
		return nil, newAuthError("Codex CLI auth could not be read. Check `codex login` status.")
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil || data == nil {
		return nil, newAuthError("Codex CLI auth could not be read. Check `codex login` status.")
	}

	var access, refresh, accountID string
	if tokens, ok := data["tokens"].(map[string]any); ok {
		access = firstString(tokens, "access_token", "accessToken")
		refresh = firstString(tokens, "refresh_token", "refreshToken")
		accountID = firstString(tokens, "account_id", "accountId")
	}
	if access == "" {
		access = stringField(data, "OPENAI_API_KEY")
	}
	if strings.TrimSpace(access) == "" {
		return nil, newSignedOutError("No ChatGPT/Codex credentials found.\nRun `codex login` (writes ~/.codex/auth.json).")
	}

	var lastRefresh *time.Time
	if rawRefresh := stringField(data, "last_refresh"); rawRefresh != "" {
		if t, err := parseTimestampString(rawRefresh); err == nil {
			lastRefresh = &t
		}
	}
	stale := refresh != "" && (lastRefresh == nil || now.Sub(*lastRefresh) >= codexStaleAfter)

	if accountID == "" {
		if id, err := accountIDFromOpenAIJWT(access); err == nil && id != "" {
			accountID = id
		} else {
			return nil, newAuthError("Codex auth.json missing account id. Re-run: codex login")
		}
	}

	return &codexCredentials{
		accessToken: access,
		accountID:   accountID,
		stale:       stale,
	}, nil
}

type cursorCredentials struct {
	userID       string
	cookieHeader string
}

func cursorCandidateDBPaths(env usageEnv) []string {
	switch env.goos {
	case "darwin":
		return []string{
			filepath.Join(env.home, "Library", "Application Support", "Cursor", "User", "globalStorage", "state.vscdb"),
		}
	case "windows":
		if env.appData == "" {
			return nil
		}
		return []string{
			filepath.Join(env.appData, "Cursor", "User", "globalStorage", "state.vscdb"),
		}
	default:
		base := env.xdgConfigHome
		if base == "" {
			base = filepath.Join(env.home, ".config")
		}
		return []string{
			filepath.Join(base, "Cursor", "User", "globalStorage", "state.vscdb"),
			filepath.Join(base, "cursor", "User", "globalStorage", "state.vscdb"),
		}
	}
}

func cursorAuthJSONPath(env usageEnv) string {
	if env.goos == "windows" {
		if env.appData == "" {
			return ""
		}
		return filepath.Join(env.appData, "cursor", "auth.json")
	}
	base := env.xdgConfigHome
	if base == "" {
		base = filepath.Join(env.home, ".config")
	}
	a := filepath.Join(base, "cursor", "auth.json")
	if fileExists(a) {
		return a
	}
	b := filepath.Join(base, "Cursor", "auth.json")
	if fileExists(b) {
		return b
	}
	return a
}

func loadCursorAuth(ctx context.Context, env usageEnv, now time.Time) (*cursorCredentials, error) {
	var unreadable error
	for _, dbPath := range cursorCandidateDBPaths(env) {
		if !fileExists(dbPath) {
			continue
		}
		if env.querySQLite == nil {
			if unreadable == nil {
				unreadable = newAuthError("The Cursor app session could not be read because sqlite3 is not available in this build; the fluttAIrbar app can read it.")
			}
			continue
		}
		token, available, err := env.querySQLite(ctx, dbPath, "SELECT value FROM ItemTable WHERE key = 'cursorAuth/accessToken' LIMIT 1;")
		if !available {
			if unreadable == nil {
				unreadable = newAuthError("The Cursor app session could not be read because sqlite3 is not available in this build; the fluttAIrbar app can read it.")
			}
			continue
		}
		if err != nil || strings.TrimSpace(token) == "" {
			continue
		}
		creds, parseErr := cursorCredentialsFromToken(strings.TrimSpace(token), now)
		if parseErr != nil {
			var ae *authError
			if errors.As(parseErr, &ae) && unreadable == nil {
				unreadable = ae
			}
			continue
		}
		return creds, nil
	}

	if jsonPath := cursorAuthJSONPath(env); jsonPath != "" && fileExists(jsonPath) {
		if raw, err := os.ReadFile(jsonPath); err == nil {
			var data map[string]any
			if json.Unmarshal(raw, &data) == nil && data != nil {
				if token := firstString(data, "accessToken", "access_token"); strings.TrimSpace(token) != "" {
					return cursorCredentialsFromToken(strings.TrimSpace(token), now)
				}
			}
		}
	}

	if unreadable != nil {
		return nil, unreadable
	}
	return nil, newSignedOutError("No Cursor credentials found.\nSign in to the Cursor app (writes state.vscdb) or ensure ~/.config/cursor/auth.json exists.")
}

func cursorCredentialsFromToken(token string, now time.Time) (*cursorCredentials, error) {
	payload, err := decodeJWTPayload(token)
	if err != nil {
		return nil, err
	}
	if expNum, ok := payload["exp"].(float64); ok {
		expires := time.UnixMilli(int64(expNum * 1000)).UTC()
		if expires.Before(now.UTC().Add(60 * time.Second)) {
			return nil, newExpiredError("Cursor access token expired. Open Cursor (or Cursor CLI) and sign in again.")
		}
	}
	sub := stringField(payload, "sub")
	if sub == "" {
		return nil, newAuthError("Cursor token missing sub claim")
	}
	parts := strings.Split(sub, "|")
	userID := parts[len(parts)-1]
	if userID == "" {
		return nil, newAuthError("Cursor token missing user id")
	}
	return &cursorCredentials{
		userID:       userID,
		cookieHeader: "WorkosCursorSessionToken=" + userID + "%3A%3A" + token,
	}, nil
}

func decodeJWTPayload(token string) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return nil, newAuthError("Invalid JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return nil, newAuthError("Invalid JWT")
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return nil, newAuthError("Invalid JWT")
	}
	return payload, nil
}

func accountIDFromOpenAIJWT(token string) (string, error) {
	payload, err := decodeJWTPayload(token)
	if err != nil {
		return "", err
	}
	if auth, ok := payload["https://api.openai.com/auth"].(map[string]any); ok {
		if id := stringField(auth, "chatgpt_account_id"); id != "" {
			return id, nil
		}
	}
	if id := stringField(payload, "account_id"); id != "" {
		return id, nil
	}
	return "", newAuthError("JWT missing chatgpt_account_id — re-login with ChatGPT Plus/Pro OAuth")
}

func parseTimestampString(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp")
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := stringField(m, k); s != "" {
			return s
		}
	}
	return ""
}

func stringField(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
