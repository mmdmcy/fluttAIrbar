package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	defaultCodexUsageURL  = "https://chatgpt.com/backend-api/wham/usage"
	defaultClaudeUsageURL = "https://api.anthropic.com/api/oauth/usage"
	defaultCursorBaseURL  = "https://cursor.com"
	claudeBetaHeader      = "oauth-2025-04-20"
	userAgent             = "fluttAIrbar/1.0"
	maxBodyBytes          = 2 << 20

	sessionWindowSeconds = 5 * 3600
	weekWindowSeconds    = 7 * 86400
)

type rateWindow struct {
	id                 string
	label              string
	usedPercent        float64
	resetAt            *time.Time
	resetAfterSeconds  *int
	limitWindowSeconds *int
}

type codexUsageResult struct {
	state     usageState
	planType  string
	primary   *rateWindow
	secondary *rateWindow
	fetchedAt time.Time
	errMsg    string
}

type claudeUsageResult struct {
	state     usageState
	plan      string
	windows   []rateWindow
	fetchedAt time.Time
	errMsg    string
}

type cursorUsageResult struct {
	state           usageState
	planName        string
	usedPercent     *float64
	billingCycleEnd *time.Time
	fetchedAt       time.Time
	errMsg          string
}

func fetchCodexUsage(ctx context.Context, client *http.Client, usageURL string, creds *codexCredentials, now time.Time) (*codexUsageResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, usageURL, nil)
	if err != nil {
		return nil, newAuthError("ChatGPT request failed.")
	}
	req.Header.Set("Authorization", "Bearer "+creds.accessToken)
	req.Header.Set("ChatGPT-Account-Id", creds.accountID)
	req.Header.Set("OpenAI-Beta", "codex-1")
	req.Header.Set("originator", "Codex Desktop")
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, classifyNetError(err, "Codex", 20)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))

	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return nil, newExpiredError("ChatGPT auth failed (401). Re-login via OpenCode or Codex CLI.")
	case http.StatusForbidden:
		return nil, newAuthError("ChatGPT auth failed (403). Re-login via OpenCode or Codex CLI.")
	case http.StatusTooManyRequests:
		return nil, newAuthError("Rate limited by ChatGPT — retry shortly.")
	case http.StatusOK:
	default:
		snippet := string(body)
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return nil, newAuthError(fmt.Sprintf("wham/usage HTTP %d: %s", resp.StatusCode, snippet))
	}

	var data map[string]any
	if err := json.Unmarshal(body, &data); err != nil || data == nil {
		return nil, newAuthError("Codex usage returned an unexpected answer.")
	}

	rateLimit, _ := data["rate_limit"].(map[string]any)
	var parsed []rateWindow
	if rateLimit != nil {
		if raw, ok := rateLimit["primary_window"].(map[string]any); ok {
			parsed = append(parsed, parseCodexWindow(raw))
		}
		if raw, ok := rateLimit["secondary_window"].(map[string]any); ok {
			parsed = append(parsed, parseCodexWindow(raw))
		}
	}

	var session, weekly *rateWindow
	for i := range parsed {
		w := &parsed[i]
		secs := 0
		if w.limitWindowSeconds != nil {
			secs = *w.limitWindowSeconds
		}
		if secs > 0 && secs <= 50000 {
			if session == nil {
				session = w
			}
		} else if secs >= 200000 {
			if weekly == nil {
				weekly = w
			}
		}
	}
	if weekly == nil && session == nil && len(parsed) > 0 {
		only := &parsed[0]
		secs := 0
		if only.limitWindowSeconds != nil {
			secs = *only.limitWindowSeconds
		}
		if secs >= 200000 || len(parsed) == 1 {
			weekly = only
		} else {
			session = only
		}
	}

	st := stateOK
	if creds.stale {
		st = stateStale
	}
	return &codexUsageResult{
		state:     st,
		planType:  stringField(data, "plan_type"),
		primary:   session,
		secondary: weekly,
		fetchedAt: now,
	}, nil
}

func parseCodexWindow(m map[string]any) rateWindow {
	used := firstNumber(m, "used_percent", "usedPercent")
	if used < 0 {
		used = 0
	} else if used > 100 {
		used = 100
	}
	var resetAt *time.Time
	for _, key := range []string{"reset_at", "resetsAt", "resetAt"} {
		if v, ok := m[key]; ok && v != nil {
			if t := parseWindowTimestamp(v); t != nil {
				resetAt = t
				break
			}
		}
	}
	resetAfter := firstIntPtr(m, "reset_after_seconds", "resetAfterSeconds")
	windowSecs := firstIntPtr(m, "limit_window_seconds", "limitWindowSeconds")
	label := "Window"
	if windowSecs != nil {
		if *windowSecs <= 50000 {
			label = "5h"
		} else if *windowSecs >= 200000 {
			label = "Weekly"
		} else {
			label = fmt.Sprintf("%dh", int(math.Round(float64(*windowSecs)/3600)))
		}
	}
	return rateWindow{
		label:              label,
		usedPercent:        used,
		resetAt:            resetAt,
		resetAfterSeconds:  resetAfter,
		limitWindowSeconds: windowSecs,
	}
}

func fetchClaudeUsage(ctx context.Context, client *http.Client, usageURL string, creds *claudeCredentials, now time.Time) (*claudeUsageResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, usageURL, nil)
	if err != nil {
		return nil, newAuthError("Claude usage request failed.")
	}
	req.Header.Set("Authorization", "Bearer "+creds.accessToken)
	req.Header.Set("anthropic-beta", claudeBetaHeader)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := client.Do(req)
	if err != nil {
		return nil, classifyNetError(err, "Claude", 20)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))

	// Never quote Claude response bodies in errors: they can carry account data.
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return nil, newExpiredError("Claude rejected the saved session (401): run claude to renew it.")
	case http.StatusForbidden:
		return nil, newAuthError("Claude usage is not available for this session (403).")
	case http.StatusTooManyRequests:
		return nil, newAuthError("Rate limited by Claude: retry shortly.")
	case http.StatusOK:
	default:
		return nil, newAuthError(fmt.Sprintf("Claude usage answered HTTP %d.", resp.StatusCode))
	}

	var data map[string]any
	if err := json.Unmarshal(body, &data); err != nil || data == nil {
		return nil, newAuthError("Claude usage returned an unexpected answer.")
	}

	return &claudeUsageResult{
		state:     stateOK,
		plan:      creds.subscriptionType,
		windows:   parseClaudeWindows(data),
		fetchedAt: now,
	}, nil
}

// parseClaudeWindows parses both top-level window objects (five_hour, seven_day,
// seven_day_*) and the newer limits array, deduplicating by stable window ID.
func parseClaudeWindows(data map[string]any) []rateWindow {
	// Keep deterministic order while preserving insertion order from top-level then limits.
	var order []string
	byID := map[string]rateWindow{}
	add := func(w rateWindow) {
		if _, exists := byID[w.id]; exists {
			return
		}
		order = append(order, w.id)
		byID[w.id] = w
	}

	for key, val := range data {
		m, ok := val.(map[string]any)
		if !ok {
			continue
		}
		util, ok := asFloat(m["utilization"])
		if !ok {
			continue
		}
		id, label, secs := namedClaudeWindow(key)
		add(buildClaudeWindow(id, label, secs, util, m["resets_at"]))
	}

	if limits, ok := data["limits"].([]any); ok {
		for _, item := range limits {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			percent, ok := asFloat(m["percent"])
			if !ok {
				percent, ok = asFloat(m["utilization"])
			}
			kind := stringField(m, "kind")
			if !ok || kind == "" {
				continue
			}
			id, label, secs := limitClaudeWindow(kind, scopeName(m["scope"]))
			add(buildClaudeWindow(id, label, secs, percent, m["resets_at"]))
		}
	}

	out := make([]rateWindow, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

func buildClaudeWindow(id, label string, secs *int, percent float64, resetsAtRaw any) rateWindow {
	if percent < 0 {
		percent = 0
	} else if percent > 100 {
		percent = 100
	}
	var resetAt *time.Time
	if s, ok := resetsAtRaw.(string); ok {
		if t, err := parseTimestampString(s); err == nil {
			local := t.Local()
			resetAt = &local
		}
	}
	return rateWindow{
		id:                 id,
		label:              label,
		usedPercent:        percent,
		resetAt:            resetAt,
		limitWindowSeconds: secs,
	}
}

func namedClaudeWindow(key string) (id, label string, secs *int) {
	switch {
	case key == "five_hour":
		s := sessionWindowSeconds
		return "session", "5 hours", &s
	case key == "seven_day":
		s := weekWindowSeconds
		return "weekly", "7 days", &s
	case strings.HasPrefix(key, "seven_day_"):
		scope := strings.TrimPrefix(key, "seven_day_")
		s := weekWindowSeconds
		return "weekly-" + slugify(scope), "7 days · " + humanize(scope), &s
	default:
		return slugify(key), humanize(key), nil
	}
}

func limitClaudeWindow(kind, scope string) (id, label string, secs *int) {
	switch kind {
	case "session":
		return namedClaudeWindow("five_hour")
	case "weekly_all":
		return namedClaudeWindow("seven_day")
	case "weekly_scoped":
		name := scope
		if name == "" {
			name = "scoped"
		}
		s := weekWindowSeconds
		return "weekly-" + slugify(name), "7 days · " + name, &s
	default:
		l := humanize(kind)
		if scope == "" {
			return slugify(kind), l, nil
		}
		return slugify(kind) + "-" + slugify(scope), l + " · " + scope, nil
	}
}

func scopeName(raw any) string {
	m, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	if model, ok := m["model"].(map[string]any); ok {
		if name := strings.TrimSpace(firstString(model, "display_name", "id")); name != "" {
			return name
		}
	}
	return strings.TrimSpace(stringField(m, "surface"))
}

func fetchCursorUsage(ctx context.Context, client *http.Client, baseURL string, creds *cursorCredentials, now time.Time) (*cursorUsageResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/usage-summary", nil)
	if err != nil {
		return nil, newAuthError("Cursor usage request failed.")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cookie", creds.cookieHeader)
	req.Header.Set("User-Agent", userAgent)

	resp, err := client.Do(req)
	if err != nil {
		return nil, classifyNetError(err, "Cursor", 20)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, newAuthError(fmt.Sprintf("Cursor auth failed (%d). Sign in to Cursor again.", resp.StatusCode))
	}
	if resp.StatusCode != http.StatusOK {
		return nil, newAuthError(fmt.Sprintf("Cursor usage-summary HTTP %d", resp.StatusCode))
	}

	var data map[string]any
	if err := json.Unmarshal(body, &data); err != nil || data == nil {
		return nil, newAuthError("Cursor usage returned an unexpected answer.")
	}

	individual, _ := data["individualUsage"].(map[string]any)
	plan, _ := individual["plan"].(map[string]any)
	overall, _ := individual["overall"].(map[string]any)
	team, _ := data["teamUsage"].(map[string]any)
	pooled, _ := team["pooled"].(map[string]any)

	var usedPercent *float64
	setClamped := func(v float64) {
		if v < 0 {
			v = 0
		} else if v > 100 {
			v = 100
		}
		usedPercent = &v
	}

	if v, ok := mapFloat(plan, "totalPercentUsed"); ok {
		setClamped(v)
	} else {
		auto, hasAuto := mapFloat(plan, "autoPercentUsed")
		api, hasAPI := mapFloat(plan, "apiPercentUsed")
		switch {
		case hasAuto && hasAPI:
			setClamped((auto + api) / 2)
		case hasAuto:
			setClamped(auto)
		case hasAPI:
			setClamped(api)
		case plan != nil:
			used := firstNumber(plan, "used")
			limit := firstNumber(plan, "limit")
			if limit > 0 {
				setClamped((used / limit) * 100)
			}
		case overall != nil:
			used := firstNumber(overall, "used")
			limit := firstNumber(overall, "limit")
			if limit > 0 {
				setClamped((used / limit) * 100)
			}
		case pooled != nil:
			used := firstNumber(pooled, "used")
			limit := firstNumber(pooled, "limit")
			if limit > 0 {
				setClamped((used / limit) * 100)
			}
		}
	}

	var cycleEnd *time.Time
	if endRaw := stringField(data, "billingCycleEnd"); endRaw != "" {
		if t, err := parseTimestampString(endRaw); err == nil {
			local := t.Local()
			cycleEnd = &local
		}
	}

	planName := firstString(data, "membershipType", "planName")
	if planName == "" && plan != nil {
		planName = stringField(plan, "name")
	}

	return &cursorUsageResult{
		state:           stateOK,
		planName:        planName,
		usedPercent:     usedPercent,
		billingCycleEnd: cycleEnd,
		fetchedAt:       now,
	}, nil
}

func classifyNetError(err error, provider string, timeoutSecs int) error {
	if err == context.DeadlineExceeded || strings.Contains(strings.ToLower(err.Error()), "deadline exceeded") {
		return newAuthError(fmt.Sprintf("%s usage did not answer within %d seconds.", provider, timeoutSecs))
	}
	return newAuthError(err.Error())
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func mapFloat(m map[string]any, key string) (float64, bool) {
	if m == nil {
		return 0, false
	}
	return asFloat(m[key])
}

func firstNumber(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if f, ok := asFloat(m[k]); ok {
			return f
		}
	}
	return 0
}

func firstIntPtr(m map[string]any, keys ...string) *int {
	for _, k := range keys {
		if f, ok := asFloat(m[k]); ok {
			n := int(f)
			return &n
		}
	}
	return nil
}

func parseWindowTimestamp(v any) *time.Time {
	if f, ok := asFloat(v); ok {
		t := time.UnixMilli(int64(math.Round(f * 1000))).UTC().Local()
		return &t
	}
	if s, ok := v.(string); ok {
		if t, err := parseTimestampString(s); err == nil {
			local := t.Local()
			return &local
		}
	}
	return nil
}

var (
	nonSlugRe = regexp.MustCompile(`[^a-z0-9]+`)
	trimHypRe = regexp.MustCompile(`^-+|-+$`)
	wsUnderRe = regexp.MustCompile(`[_\s]+`)
)

func slugify(value string) string {
	s := strings.ToLower(value)
	s = nonSlugRe.ReplaceAllString(s, "-")
	s = trimHypRe.ReplaceAllString(s, "")
	if s == "" {
		return "window"
	}
	return s
}

func humanize(value string) string {
	s := strings.TrimSpace(wsUnderRe.ReplaceAllString(value, " "))
	if s == "" {
		return "Window"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
