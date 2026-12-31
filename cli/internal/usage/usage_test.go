package usage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeJWT(t *testing.T, payload map[string]any) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(raw) + ".sig"
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUsageReportSchemaAndNoLeak(t *testing.T) {
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	email := "jane.doe@example.com"
	accountID := "acct-0123456789abcdef0123456789abcdef"
	token := "test-token-0123456789abcdefghijklmnopqrstuv"

	after := 3600
	sessSecs := 18000
	weekSecs := 604800
	weekReset := time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC)
	claudeReset := time.Date(2026, 11, 1, 18, 0, 0, 0, time.UTC)

	report := buildReport(
		&codexUsageResult{
			state:     stateOK,
			planType:  "pro",
			fetchedAt: now,
			primary: &rateWindow{
				usedPercent:        12.5,
				resetAfterSeconds:  &after,
				limitWindowSeconds: &sessSecs,
				label:              "5h",
			},
			secondary: &rateWindow{
				usedPercent:        40,
				resetAt:            &weekReset,
				limitWindowSeconds: &weekSecs,
				label:              "Weekly",
			},
		},
		&claudeUsageResult{
			state:     stateOK,
			plan:      "max",
			fetchedAt: now,
			windows: []rateWindow{
				{id: "session", label: "5 hours", usedPercent: 3, resetAt: &claudeReset, limitWindowSeconds: &sessSecs},
				{id: "weekly-opus", label: "7 days · Opus", usedPercent: 86, limitWindowSeconds: &weekSecs},
			},
		},
		nil,
		now,
	)

	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["schema"] != "fluttairbar.usage.v1" {
		t.Fatalf("unexpected schema: %v", decoded["schema"])
	}
	providers := decoded["providers"].([]any)
	if len(providers) != 3 {
		t.Fatalf("expected 3 providers, got %d", len(providers))
	}

	codex := providers[0].(map[string]any)
	if codex["id"] != "codex" || codex["state"] != "ok" || codex["plan"] != "pro" {
		t.Fatalf("unexpected codex provider: %v", codex)
	}
	codexWins := codex["windows"].([]any)
	if len(codexWins) != 2 {
		t.Fatalf("expected 2 codex windows, got %d", len(codexWins))
	}
	w0 := codexWins[0].(map[string]any)
	if w0["id"] != "session" || w0["label"] != "5 hours" || w0["used_percent"] != 12.5 || w0["resets_at"] != "2026-11-01T13:00:00.000Z" {
		t.Fatalf("unexpected session window: %v", w0)
	}
	w1 := codexWins[1].(map[string]any)
	if w1["id"] != "weekly" || w1["label"] != "7 days" || w1["used_percent"] != float64(40) || w1["resets_at"] != "2026-11-03T08:00:00.000Z" {
		t.Fatalf("unexpected weekly window: %v", w1)
	}

	claude := providers[1].(map[string]any)
	if claude["id"] != "claude" || claude["state"] != "ok" || claude["plan"] != "max" {
		t.Fatalf("unexpected claude provider: %v", claude)
	}
	claudeWins := claude["windows"].([]any)
	lastWin := claudeWins[len(claudeWins)-1].(map[string]any)
	if lastWin["id"] != "weekly-opus" || lastWin["resets_at"] != nil {
		t.Fatalf("unexpected last claude window: %v", lastWin)
	}

	cursor := providers[2].(map[string]any)
	if cursor["id"] != "cursor" || cursor["state"] != "paused" || cursor["plan"] != "" {
		t.Fatalf("unexpected cursor provider: %v", cursor)
	}
	if len(cursor["windows"].([]any)) != 0 {
		t.Fatalf("expected empty cursor windows, got %v", cursor["windows"])
	}

	// Verify redaction of emails, account IDs, bearer tokens, and newlines.
	errReport := buildReport(
		&codexUsageResult{
			state:  stateError,
			errMsg: fmt.Sprintf("wham/usage HTTP 500: {\"user\":%q,\"account\":%q,\"auth\":\"Bearer %s\"}\nsecond line", email, accountID, token),
		},
		&claudeUsageResult{state: stateExpired, errMsg: claudeExpiredMessage},
		&cursorUsageResult{state: stateSignedOut, errMsg: "No Cursor credentials found.\nSign in to the Cursor app."},
		now,
	)
	errRaw, _ := json.Marshal(errReport)
	combined := string(errRaw) + "\n" + formatReportLines(errReport)
	for _, secret := range []string{email, accountID, token, "test-token"} {
		if strings.Contains(combined, secret) {
			t.Fatalf("leaked sensitive value %q in output: %s", secret, combined)
		}
	}
	if strings.Contains(errReport.Providers[0].Detail, "\n") {
		t.Fatalf("expected single-line detail, got %q", errReport.Providers[0].Detail)
	}
}

func TestRunWithConfigEndToEndReadOnly(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

	codexJWT := makeJWT(t, map[string]any{
		"https://api.openai.com/auth":    map[string]any{"chatgpt_account_id": "acct-test-123"},
		"https://api.openai.com/profile": map[string]any{"email": "jane.doe@example.com"},
	})
	codexPath := filepath.Join(home, ".codex", "auth.json")
	staleTime := now.Add(-10 * 24 * time.Hour).Format(time.RFC3339)
	codexContent := fmt.Sprintf(`{"tokens":{"access_token":%q,"refresh_token":"rt-secret"},"last_refresh":%q}`, codexJWT, staleTime)
	writeFile(t, codexPath, codexContent)

	claudePath := filepath.Join(home, ".claude", ".credentials.json")
	writeFile(t, claudePath, fmt.Sprintf(`{"claudeAiOauth":{"accessToken":"claude-secret-tok","subscriptionType":"max","expiresAt":%d}}`, now.Add(time.Hour).UnixMilli()))

	cursorJWT := makeJWT(t, map[string]any{
		"sub": "auth0|user_999",
		"exp": now.Add(time.Hour).Unix(),
	})
	cursorPath := filepath.Join(home, ".config", "cursor", "auth.json")
	writeFile(t, cursorPath, fmt.Sprintf(`{"accessToken":%q}`, cursorJWT))

	// Enable Cursor via preferences.
	prefsPath := filepath.Join(home, ".config", "fluttairbar", "usage.json")
	writeFile(t, prefsPath, `{"schema":1,"cursorEnabled":true}`)

	var gotCodexAccount, gotClaudeBeta, gotCursorCookie string
	codexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCodexAccount = r.Header.Get("ChatGPT-Account-Id")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":25,"limit_window_seconds":18000,"reset_after_seconds":1200},"secondary_window":{"used_percent":60,"limit_window_seconds":604800,"reset_at":1793700000}}}`)
	}))
	defer codexSrv.Close()

	claudeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotClaudeBeta = r.Header.Get("anthropic-beta")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"five_hour":{"utilization":10,"resets_at":"2026-11-01T16:00:00Z"},"limits":[{"kind":"session","percent":99},{"kind":"weekly_scoped","percent":77,"scope":{"model":{"display_name":"Opus"}}}]}`)
	}))
	defer claudeSrv.Close()

	cursorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/usage-summary" {
			t.Errorf("unexpected cursor path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotCursorCookie = r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"membershipType":"pro","billingCycleEnd":"2026-11-20T00:00:00Z","individualUsage":{"plan":{"autoPercentUsed":30,"apiPercentUsed":50}}}`)
	}))
	defer cursorSrv.Close()

	cfg := runConfig{
		env: usageEnv{
			home:       home,
			configHome: filepath.Join(home, ".config"),
			goos:       "linux",
		},
		client:         codexSrv.Client(),
		codexUsageURL:  codexSrv.URL,
		claudeUsageURL: claudeSrv.URL,
		cursorBaseURL:  cursorSrv.URL,
		now:            func() time.Time { return now },
		timeout:        5 * time.Second,
	}

	var out, errOut bytes.Buffer
	code := runWithConfig([]string{"--format", "json", "--with-text"}, &out, &errOut, cfg)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr: %s)", code, errOut.String())
	}

	// Verify headers sent.
	if gotCodexAccount != "acct-test-123" {
		t.Fatalf("unexpected codex account header: %q", gotCodexAccount)
	}
	if gotClaudeBeta != claudeBetaHeader {
		t.Fatalf("unexpected claude beta header: %q", gotClaudeBeta)
	}
	if !strings.HasPrefix(gotCursorCookie, "WorkosCursorSessionToken=user_999%3A%3A") {
		t.Fatalf("unexpected cursor cookie: %q", gotCursorCookie)
	}

	// Verify credentials file was NEVER rewritten.
	afterCodex, _ := os.ReadFile(codexPath)
	if string(afterCodex) != codexContent {
		t.Fatalf("codex auth.json was mutated!")
	}

	// Verify JSON payload and --with-text.
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if payload["schema"] != "fluttairbar.usage.v1" {
		t.Fatalf("bad schema: %v", payload["schema"])
	}
	if _, ok := payload["text"].(string); !ok {
		t.Fatalf("expected text field with --with-text")
	}

	// Verify NO secrets or emails in output.
	rawOut := out.String()
	for _, secret := range []string{"jane.doe@example.com", "acct-test-123", "rt-secret", "claude-secret-tok", cursorJWT, codexJWT} {
		if strings.Contains(rawOut, secret) {
			t.Fatalf("leaked %q in output: %s", secret, rawOut)
		}
	}

	providers := payload["providers"].([]any)
	// Codex is stale (10 days > 8 days) but keeps its windows.
	codexP := providers[0].(map[string]any)
	if codexP["state"] != "stale" || len(codexP["windows"].([]any)) != 2 {
		t.Fatalf("unexpected codex provider: %v", codexP)
	}
	// Claude deduplicated session (top-level 10%, not limits 99%) and added weekly-opus (77%).
	claudeP := providers[1].(map[string]any)
	if claudeP["state"] != "ok" {
		t.Fatalf("unexpected claude state: %v", claudeP)
	}
	cWins := claudeP["windows"].([]any)
	if len(cWins) != 2 {
		t.Fatalf("expected 2 claude windows, got %v", cWins)
	}
	if cWins[0].(map[string]any)["used_percent"] != float64(10) {
		t.Fatalf("expected top-level session window 10%%, got %v", cWins[0])
	}
	if cWins[1].(map[string]any)["id"] != "weekly-opus" {
		t.Fatalf("expected weekly-opus, got %v", cWins[1])
	}
	// Cursor averaged autoPercentUsed (30) and apiPercentUsed (50) => 40.
	cursorP := providers[2].(map[string]any)
	if cursorP["state"] != "ok" || cursorP["windows"].([]any)[0].(map[string]any)["used_percent"] != float64(40) {
		t.Fatalf("unexpected cursor provider: %v", cursorP)
	}
}

func TestClaudeCorruptJSONAndCursorSQLiteFallback(t *testing.T) {
	home := t.TempDir()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

	claudePath := filepath.Join(home, ".claude", ".credentials.json")
	writeFile(t, claudePath, `{bad json containing super-secret-token-value`)
	_, err := loadClaudeAuth(context.Background(), usageEnv{home: home, goos: "linux"})
	if err == nil || strings.Contains(err.Error(), "super-secret-token-value") {
		t.Fatalf("expected sanitized error, got %v", err)
	}

	// Missing sqlite3 when state.vscdb exists should report clear authError.
	dbPath := filepath.Join(home, ".config", "Cursor", "User", "globalStorage", "state.vscdb")
	writeFile(t, dbPath, "sqlite-placeholder")
	env := usageEnv{
		home: home,
		goos: "linux",
		querySQLite: func(context.Context, string, string) (string, bool, error) {
			return "", false, nil
		},
	}
	_, err = loadCursorAuth(context.Background(), env, now)
	if err == nil || !strings.Contains(err.Error(), "sqlite3") {
		t.Fatalf("expected sqlite3 unavailable message, got %v", err)
	}

	// When sqlite3 returns a valid JWT, use it.
	validJWT := makeJWT(t, map[string]any{"sub": "github|u42", "exp": now.Add(time.Hour).Unix()})
	env.querySQLite = func(context.Context, string, string) (string, bool, error) {
		return validJWT, true, nil
	}
	creds, err := loadCursorAuth(context.Background(), env, now)
	if err != nil || creds.userID != "u42" {
		t.Fatalf("expected u42 from sqlite, got creds=%v err=%v", creds, err)
	}

	// Expired Cursor JWT returns expired error.
	expiredJWT := makeJWT(t, map[string]any{"sub": "github|u42", "exp": now.Add(-time.Minute).Unix()})
	env.querySQLite = func(context.Context, string, string) (string, bool, error) {
		return expiredJWT, true, nil
	}
	_, err = loadCursorAuth(context.Background(), env, now)
	st, _ := classifyAuthError(err)
	if st != stateExpired {
		t.Fatalf("expected expired state, got %s (%v)", st, err)
	}
}

func TestUsagePreferencesAndFlags(t *testing.T) {
	home := t.TempDir()
	prefsPath := filepath.Join(home, ".config", "fluttairbar", "usage.json")
	writeFile(t, prefsPath, `{"schema":1,"claudeEnabled":false,"cursorEnabled":false}`)

	cfg := runConfig{
		env: usageEnv{
			home:       home,
			configHome: filepath.Join(home, ".config"),
			goos:       "linux",
		},
		client:  http.DefaultClient,
		now:     time.Now,
		timeout: time.Second,
	}

	var out, errOut bytes.Buffer
	if code := runWithConfig([]string{"-o", "json"}, &out, &errOut, cfg); code != 0 {
		t.Fatalf("expected 0, got %d", code)
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	providers := payload["providers"].([]any)
	if providers[0].(map[string]any)["state"] != "signed-out" {
		t.Fatalf("expected codex signed-out, got %v", providers[0])
	}
	if providers[1].(map[string]any)["state"] != "paused" {
		t.Fatalf("expected claude paused, got %v", providers[1])
	}
	if providers[2].(map[string]any)["state"] != "paused" {
		t.Fatalf("expected cursor paused, got %v", providers[2])
	}

	// Plain text mode.
	out.Reset()
	if code := runWithConfig(nil, &out, &errOut, cfg); code != 0 {
		t.Fatalf("expected 0, got %d", code)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "codex  signed-out") || !strings.HasPrefix(lines[1], "claude paused") {
		t.Fatalf("unexpected text output:\n%s", out.String())
	}

	// Unknown option exits 64.
	if code := runWithConfig([]string{"--jsn"}, &out, &errOut, cfg); code != 64 {
		t.Fatalf("expected exit 64, got %d", code)
	}
}

func TestCursorUsageFallbackModes(t *testing.T) {
	cases := []struct {
		name string
		body string
		want float64
	}{
		{"totalPercentUsed", `{"individualUsage":{"plan":{"totalPercentUsed":72.5}}}`, 72.5},
		{"usedOverLimit", `{"individualUsage":{"plan":{"used":30,"limit":120}}}`, 25},
		{"overall", `{"individualUsage":{"overall":{"used":1,"limit":4}}}`, 25},
		{"teamPooled", `{"teamUsage":{"pooled":{"used":40,"limit":80}}}`, 50},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			res, err := fetchCursorUsage(context.Background(), srv.Client(), srv.URL, &cursorCredentials{cookieHeader: "c=1"}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if res.usedPercent == nil || *res.usedPercent != tc.want {
				t.Fatalf("want %v, got %v", tc.want, res.usedPercent)
			}
		})
	}
}

func TestCodexWeeklyOnlyPlanAnd401(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"plan_type":"team","rate_limit":{"primary_window":{"used_percent":88,"limit_window_seconds":604800}}}`)
	}))
	defer srv.Close()

	res, err := fetchCodexUsage(context.Background(), srv.Client(), srv.URL, &codexCredentials{accessToken: "t", accountID: "a"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if res.primary != nil || res.secondary == nil || res.secondary.usedPercent != 88 {
		t.Fatalf("expected weekly-only secondary window, got primary=%v secondary=%v", res.primary, res.secondary)
	}

	srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv401.Close()
	_, err = fetchCodexUsage(context.Background(), srv401.Client(), srv401.URL, &codexCredentials{accessToken: "t", accountID: "a"}, time.Now())
	st, _ := classifyAuthError(err)
	if st != stateExpired {
		t.Fatalf("expected expired on 401, got %s", st)
	}
}
