package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"fluttairbar/cli/internal/cliutil"
)

const (
	Schema = "fluttairbar.usage.v1"

	codexStaleMessage    = "Codex session is older than 8 days: run codex to renew it."
	claudeExpiredMessage = "Claude session expired: run claude to renew it."
	claudeSignedOutMsg   = "No Claude Code session found: run claude to sign in."
	defaultTimeout       = 20 * time.Second
)

// WindowReport represents one usage window in fluttairbar.usage.v1.
type WindowReport struct {
	ID          string  `json:"id"`
	Label       string  `json:"label"`
	UsedPercent float64 `json:"used_percent"`
	ResetsAt    *string `json:"resets_at"`

	resetDescription string
}

// ProviderReport represents one provider entry in fluttairbar.usage.v1.
type ProviderReport struct {
	ID      string         `json:"id"`
	State   string         `json:"state"`
	Detail  string         `json:"detail"`
	Plan    string         `json:"plan"`
	Windows []WindowReport `json:"windows"`
}

// Report is the top-level fluttairbar.usage.v1 payload.
type Report struct {
	Schema    string           `json:"schema"`
	Providers []ProviderReport `json:"providers"`
}

type preferences struct {
	claudeEnabled *bool
	cursorEnabled bool
}

func loadPreferences(env usageEnv) preferences {
	path := filepath.Join(env.configHome, "fluttairbar", "usage.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return preferences{}
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded == nil {
		return preferences{}
	}
	schemaNum, ok := asFloat(decoded["schema"])
	if !ok || int(schemaNum) != 1 {
		return preferences{}
	}
	var prefs preferences
	if b, ok := decoded["claudeEnabled"].(bool); ok {
		prefs.claudeEnabled = &b
	}
	if b, ok := decoded["cursorEnabled"].(bool); ok {
		prefs.cursorEnabled = b
	}
	return prefs
}

type runConfig struct {
	env            usageEnv
	client         *http.Client
	codexUsageURL  string
	claudeUsageURL string
	cursorBaseURL  string
	now            func() time.Time
	timeout        time.Duration
}

func defaultRunConfig() runConfig {
	return runConfig{
		env:            systemEnv(),
		client:         &http.Client{},
		codexUsageURL:  defaultCodexUsageURL,
		claudeUsageURL: defaultClaudeUsageURL,
		cursorBaseURL:  defaultCursorBaseURL,
		now:            time.Now,
		timeout:        defaultTimeout,
	}
}

// Run executes `fluttairbar-cli usage`.
// It is strictly read-only: credentials are never rewritten, and tokens,
// emails, and account IDs are never printed.
func Run(args []string, _ io.Reader, out, errOut io.Writer) int {
	return runWithConfig(args, out, errOut, defaultRunConfig())
}

func runWithConfig(args []string, out, errOut io.Writer, cfg runConfig) int {
	opts, err := parseUsageOptions(args)
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		fmt.Fprintln(errOut, "Usage: fluttairbar-cli usage [--json] [--with-text]")
		return 64
	}

	prefs := loadPreferences(cfg.env)
	claudePaused := prefs.claudeEnabled != nil && !*prefs.claudeEnabled
	cursorEnabled := prefs.cursorEnabled

	var (
		wg     sync.WaitGroup
		codex  *codexUsageResult
		claude *claudeUsageResult
		cursor *cursorUsageResult
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		codex = fetchCodexReport(cfg)
	}()

	if !claudePaused {
		wg.Add(1)
		go func() {
			defer wg.Done()
			claude = fetchClaudeReport(cfg)
		}()
	}

	if cursorEnabled {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cursor = fetchCursorReport(cfg)
		}()
	}

	wg.Wait()

	report := buildReport(codex, claude, cursor, cfg.now())
	text := formatReportLines(report)

	if err := cliutil.WriteOutput(out, opts, map[string]any{
		"schema":    report.Schema,
		"providers": report.Providers,
	}, text); err != nil {
		fmt.Fprintln(errOut, err.Error())
		return 1
	}
	return 0
}

func parseUsageOptions(args []string) (*cliutil.AgentOptions, error) {
	opts, err := cliutil.ParseAgentOptions(args)
	if err != nil {
		return nil, err
	}
	if len(opts.Words) > 0 {
		return nil, fmt.Errorf("Unknown option for usage: %s", strings.Join(opts.Words, " "))
	}
	if opts.Yes || opts.DryRun || opts.All || opts.Replace || opts.Agent != "" ||
		opts.Settings != "" || opts.BWLimit != nil || len(opts.RSH) > 0 ||
		len(opts.Hosts) > 0 || len(opts.Pack) > 0 || len(opts.Exclude) > 0 {
		return nil, fmt.Errorf("Unknown option for usage: %s", strings.Join(args, " "))
	}
	return opts, nil
}

func fetchCodexReport(cfg runConfig) *codexUsageResult {
	now := cfg.now()
	creds, err := loadCodexAuth(cfg.env, now)
	if err != nil {
		st, msg := classifyAuthError(err)
		return &codexUsageResult{state: st, errMsg: msg, fetchedAt: now}
	}
	ctx, cancel := context.WithTimeout(context.Background(), cfg.timeout)
	defer cancel()
	res, err := fetchCodexUsage(ctx, cfg.client, cfg.codexUsageURL, creds, now)
	if err != nil {
		if creds.stale {
			return &codexUsageResult{state: stateStale, errMsg: codexStaleMessage, fetchedAt: now}
		}
		st, msg := classifyAuthError(err)
		return &codexUsageResult{state: st, errMsg: msg, fetchedAt: now}
	}
	return res
}

func fetchClaudeReport(cfg runConfig) *claudeUsageResult {
	now := cfg.now()
	ctx, cancel := context.WithTimeout(context.Background(), cfg.timeout)
	defer cancel()
	creds, err := loadClaudeAuth(ctx, cfg.env)
	if err != nil {
		st, msg := classifyAuthError(err)
		return &claudeUsageResult{state: st, errMsg: msg, fetchedAt: now}
	}
	if creds == nil {
		return &claudeUsageResult{state: stateSignedOut, errMsg: claudeSignedOutMsg, fetchedAt: now}
	}
	if creds.isExpiredAt(now) {
		return &claudeUsageResult{
			state:     stateExpired,
			plan:      creds.subscriptionType,
			errMsg:    claudeExpiredMessage,
			fetchedAt: now,
		}
	}
	res, err := fetchClaudeUsage(ctx, cfg.client, cfg.claudeUsageURL, creds, now)
	if err != nil {
		st, msg := classifyAuthError(err)
		return &claudeUsageResult{state: st, errMsg: msg, fetchedAt: now}
	}
	return res
}

func fetchCursorReport(cfg runConfig) *cursorUsageResult {
	now := cfg.now()
	ctx, cancel := context.WithTimeout(context.Background(), cfg.timeout)
	defer cancel()
	creds, err := loadCursorAuth(ctx, cfg.env, now)
	if err != nil {
		st, msg := classifyAuthError(err)
		return &cursorUsageResult{state: st, errMsg: msg, fetchedAt: now}
	}
	res, err := fetchCursorUsage(ctx, cfg.client, cfg.cursorBaseURL, creds, now)
	if err != nil {
		st, msg := classifyAuthError(err)
		return &cursorUsageResult{state: st, errMsg: msg, fetchedAt: now}
	}
	return res
}

func classifyAuthError(err error) (usageState, string) {
	var ae *authError
	if errors.As(err, &ae) {
		switch ae.kind {
		case errSignedOut:
			return stateSignedOut, ae.message
		case errSessionExpired:
			return stateExpired, ae.message
		default:
			return stateError, ae.message
		}
	}
	return stateError, err.Error()
}

func buildReport(codex *codexUsageResult, claude *claudeUsageResult, cursor *cursorUsageResult, now time.Time) Report {
	providers := []ProviderReport{
		buildCodexProvider(codex, now),
	}
	if claude == nil {
		providers = append(providers, ProviderReport{
			ID:      "claude",
			State:   string(statePaused),
			Detail:  plainSentence("Claude usage is paused in fluttAIrbar Settings."),
			Plan:    "",
			Windows: []WindowReport{},
		})
	} else {
		providers = append(providers, buildClaudeProvider(claude, now))
	}
	if cursor == nil {
		providers = append(providers, ProviderReport{
			ID:      "cursor",
			State:   string(statePaused),
			Detail:  plainSentence("Cursor usage is paused in fluttAIrbar Settings."),
			Plan:    "",
			Windows: []WindowReport{},
		})
	} else {
		providers = append(providers, buildCursorProvider(cursor, now))
	}
	return Report{
		Schema:    Schema,
		Providers: providers,
	}
}

func buildCodexProvider(u *codexUsageResult, now time.Time) ProviderReport {
	detail := u.errMsg
	switch u.state {
	case stateOK:
		detail = "Read from the Codex CLI session."
	case stateStale:
		detail = codexStaleMessage
	default:
		if detail == "" {
			detail = "Codex usage could not be read."
		}
	}
	windows := []WindowReport{}
	plan := ""
	if u.errMsg == "" {
		plan = u.planType
		if u.primary != nil {
			label := durationLabel(u.primary.limitWindowSeconds)
			if label == "" {
				label = "5 hours"
			}
			windows = append(windows, toWindowReport(*u.primary, "session", label, u.fetchedAt, now))
		}
		if u.secondary != nil {
			label := durationLabel(u.secondary.limitWindowSeconds)
			if label == "" {
				label = "7 days"
			}
			windows = append(windows, toWindowReport(*u.secondary, "weekly", label, u.fetchedAt, now))
		}
	}
	return ProviderReport{
		ID:      "codex",
		State:   string(u.state),
		Detail:  plainSentence(detail),
		Plan:    plan,
		Windows: windows,
	}
}

func buildClaudeProvider(u *claudeUsageResult, now time.Time) ProviderReport {
	detail := u.errMsg
	if u.state == stateOK {
		detail = "Read from the Claude Code session."
	} else if detail == "" {
		detail = "Claude usage could not be read."
	}
	windows := []WindowReport{}
	if u.errMsg == "" {
		for _, w := range u.windows {
			id := w.id
			if id == "" {
				id = "window"
			}
			label := w.label
			if label == "" {
				label = "Window"
			}
			windows = append(windows, toWindowReport(w, id, label, u.fetchedAt, now))
		}
	}
	return ProviderReport{
		ID:      "claude",
		State:   string(u.state),
		Detail:  plainSentence(detail),
		Plan:    u.plan,
		Windows: windows,
	}
}

func buildCursorProvider(u *cursorUsageResult, now time.Time) ProviderReport {
	detail := u.errMsg
	if u.state == stateOK {
		detail = "Read from the Cursor session."
	} else if detail == "" {
		detail = "Cursor usage could not be read."
	}
	windows := []WindowReport{}
	plan := ""
	if u.errMsg == "" {
		plan = u.planName
		if u.usedPercent != nil {
			w := rateWindow{
				usedPercent: *u.usedPercent,
				resetAt:     u.billingCycleEnd,
			}
			windows = append(windows, toWindowReport(w, "plan", "Billing cycle", u.fetchedAt, now))
		}
	}
	return ProviderReport{
		ID:      "cursor",
		State:   string(u.state),
		Detail:  plainSentence(detail),
		Plan:    plan,
		Windows: windows,
	}
}

func toWindowReport(w rateWindow, id, label string, fetchedAt, now time.Time) WindowReport {
	resetsAt := w.resetAt
	if resetsAt == nil && w.resetAfterSeconds != nil && *w.resetAfterSeconds >= 0 {
		base := fetchedAt
		if base.IsZero() {
			base = now
		}
		t := base.Add(time.Duration(*w.resetAfterSeconds) * time.Second)
		resetsAt = &t
	}
	var resetsStr *string
	if resetsAt != nil {
		s := resetsAt.UTC().Format("2006-01-02T15:04:05.000Z")
		resetsStr = &s
	}
	return WindowReport{
		ID:               id,
		Label:            label,
		UsedPercent:      math.Round(w.usedPercent*100) / 100,
		ResetsAt:         resetsStr,
		resetDescription: formatResetDescription(w, now),
	}
}

func formatResetDescription(w rateWindow, now time.Time) string {
	at := w.resetAt
	var remaining time.Duration
	switch {
	case w.resetAfterSeconds != nil && *w.resetAfterSeconds >= 0:
		remaining = time.Duration(*w.resetAfterSeconds) * time.Second
		if at == nil {
			t := now.Add(remaining)
			at = &t
		}
	case w.resetAt != nil:
		remaining = w.resetAt.Sub(now)
		if remaining < 0 {
			return "soon"
		}
	default:
		return "?"
	}

	if int(remaining.Hours()) >= 48 && at != nil {
		return formatDate(*at, now)
	}
	return formatDuration(remaining)
}

func formatDate(d, now time.Time) string {
	local := d.Local()
	nowLocal := now.Local()
	today := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, nowLocal.Location())
	days := int(local.Sub(today).Hours() / 24)
	label := fmt.Sprintf("%s %d", local.Month().String()[:3], local.Day())
	if local.Year() != nowLocal.Year() {
		label = fmt.Sprintf("%s, %d", label, local.Year())
	}
	if days <= 0 {
		return fmt.Sprintf("today (%s)", label)
	}
	if days == 1 {
		return fmt.Sprintf("tomorrow (%s)", label)
	}
	return fmt.Sprintf("in %dd · %s", days, label)
}

func formatDuration(d time.Duration) string {
	totalSecs := int(d.Seconds())
	if totalSecs < 0 {
		totalSecs = 0
	}
	days := totalSecs / 86400
	h := (totalSecs % 86400) / 3600
	m := (totalSecs % 3600) / 60
	s := totalSecs % 60
	totalHours := totalSecs / 3600
	if days >= 2 {
		if h > 0 {
			return fmt.Sprintf("in %dd %dh", days, h)
		}
		return fmt.Sprintf("in %dd", days)
	}
	if totalHours > 0 {
		return fmt.Sprintf("in %dh %02dm", totalHours, m)
	}
	if m > 0 {
		return fmt.Sprintf("in %dm %02ds", m, s)
	}
	return fmt.Sprintf("in %ds", s)
}

func durationLabel(seconds *int) string {
	if seconds == nil || *seconds <= 0 {
		return ""
	}
	secs := *seconds
	if secs%86400 == 0 {
		days := secs / 86400
		if days == 1 {
			return "1 day"
		}
		return fmt.Sprintf("%d days", days)
	}
	if secs%3600 == 0 {
		hours := secs / 3600
		if hours == 1 {
			return "1 hour"
		}
		return fmt.Sprintf("%d hours", hours)
	}
	return ""
}

func formatReportLines(r Report) string {
	lines := make([]string, 0, len(r.Providers))
	for _, p := range r.Providers {
		parts := []string{p.State}
		if p.State != string(stateOK) {
			parts = append(parts, p.Detail)
		}
		if p.Plan != "" {
			parts = append(parts, p.Plan)
		}
		for _, w := range p.Windows {
			resetPart := ""
			if w.resetDescription != "" && w.resetDescription != "?" {
				resetPart = ", resets " + w.resetDescription
			}
			parts = append(parts, fmt.Sprintf("%s %d%% used%s", w.Label, int(math.Round(w.UsedPercent)), resetPart))
		}
		lines = append(lines, fmt.Sprintf("%-7s%s", p.ID, strings.Join(parts, " · ")))
	}
	return strings.Join(lines, "\n")
}

var (
	emailRe  = regexp.MustCompile(`[\w.+-]+@[\w-]+(\.[\w-]+)+`)
	bearerRe = regexp.MustCompile(`(?i)bearer\s+\S+`)
	longIDRe = regexp.MustCompile(`[A-Za-z0-9_\-]{32,}(\.[A-Za-z0-9_\-]+)*`)
)

// plainSentence collapses text to one line and removes emails, bearer tokens,
// and long opaque identifiers so upstream errors never leak secrets or PII.
func plainSentence(text string) string {
	rawLines := strings.Split(text, "\n")
	parts := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		if t := strings.TrimSpace(line); t != "" {
			parts = append(parts, t)
		}
	}
	line := strings.Join(parts, " ")
	line = emailRe.ReplaceAllString(line, "[email]")
	line = bearerRe.ReplaceAllString(line, "Bearer [redacted]")
	line = longIDRe.ReplaceAllString(line, "[id]")
	if len(line) > 240 {
		return line[:237] + "..."
	}
	return line
}
