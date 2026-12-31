package harnesses

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

type cliOptions struct {
	jsonOut    bool
	withText   bool
	update     bool
	syncDaemon bool
	only       []string
}

func parseCLIOptions(args []string) (cliOptions, error) {
	var opts cliOptions
	for i := 0; i < len(args); i++ {
		arg := args[i]
		needVal := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", arg)
			}
			i++
			return args[i], nil
		}
		switch {
		case arg == "--json" || arg == "-ojson" || arg == "--format=json":
			opts.jsonOut = true
		case arg == "--format=text":
			opts.jsonOut = false
		case arg == "--format" || arg == "-o":
			v, err := needVal()
			if err != nil {
				return opts, err
			}
			if v != "json" && v != "text" {
				return opts, fmt.Errorf("%s takes json or text", arg)
			}
			opts.jsonOut = v == "json"
		case arg == "--with-text":
			opts.withText = true
		case arg == "--update":
			opts.update = true
		case arg == "--sync-codex-daemon":
			opts.syncDaemon = true
		case arg == "--only":
			v, err := needVal()
			if err != nil {
				return opts, err
			}
			opts.only = splitIDs(v)
		case strings.HasPrefix(arg, "--only="):
			opts.only = splitIDs(strings.TrimPrefix(arg, "--only="))
		default:
			return opts, fmt.Errorf("unknown option %s", arg)
		}
	}
	return opts, nil
}

func splitIDs(raw string) []string {
	var ids []string
	for _, part := range strings.Split(raw, ",") {
		if id := strings.TrimSpace(part); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// Run executes `fluttairbar-cli harnesses`.
// Read-only unless --update or --sync-codex-daemon is passed.
// Exit codes: 0 done, 1 update or sync failed, 64 usage or unknown harness id.
func Run(args []string, _ io.Reader, out, errOut io.Writer) int {
	return runWithFactory(args, out, errOut, newDefaultManager)
}

func runWithFactory(args []string, out, errOut io.Writer, factory func([]Definition) *Manager) int {
	opts, err := parseCLIOptions(args)
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return 64
	}

	catalog := Catalog()
	knownIDs := CatalogIDs()
	var unknown []string
	for _, id := range opts.only {
		if !slices.Contains(knownIDs, id) {
			unknown = append(unknown, id)
		}
	}
	if len(unknown) > 0 {
		fmt.Fprintf(errOut, "Unknown harness id(s): %s\n", strings.Join(unknown, ", "))
		fmt.Fprintf(errOut, "Known ids: %s\n", strings.Join(knownIDs, ", "))
		return 64
	}

	var defs []Definition
	if len(opts.only) > 0 {
		for _, d := range catalog {
			if slices.Contains(opts.only, d.ID) {
				defs = append(defs, d)
			}
		}
	} else {
		defs = catalog
	}

	mgr := factory(defs)
	statuses := mgr.Discover(nil)
	now := mgr.now()

	if opts.syncDaemon && !opts.update {
		results := make([]UpdateResult, 0)
		failed := false
		var textLines []string
		for _, s := range statuses {
			if !s.DaemonSyncCandidate() {
				continue
			}
			res := mgr.SyncToDaemon(s)
			results = append(results, res)
			if res.Outcome == OutcomeFailed {
				failed = true
			}
			line := fmt.Sprintf("%s: %s · %s", s.Definition.ID, res.Outcome, res.Message)
			textLines = append(textLines, line)
		}
		if opts.jsonOut {
			if opts.withText {
				text := strings.Join(textLines, "\n")
				if len(results) == 0 {
					text = "No harness has a background daemon ahead of its installed CLI."
				}
				items := make([]resultJSON, len(results))
				for i, r := range results {
					items[i] = toResultJSON(r)
				}
				writeJSON(out, map[string]any{"results": items, "text": text})
			} else {
				for _, r := range results {
					writeJSON(out, toResultJSON(r))
				}
			}
		} else {
			if len(results) == 0 {
				fmt.Fprintln(out, "No harness has a background daemon ahead of its installed CLI.")
			} else {
				for _, line := range textLines {
					fmt.Fprintln(out, line)
				}
			}
		}
		if failed {
			return 1
		}
		return 0
	}

	if !opts.update {
		text := formatStatuses(statuses) + "\n\nCheck only. Add --update after reviewing the list, or --sync-codex-daemon to sync a CLI that its background daemon has outrun."
		if opts.jsonOut {
			items := make([]statusJSON, len(statuses))
			for i, s := range statuses {
				items[i] = toStatusJSON(s, now)
			}
			if opts.withText {
				writeJSON(out, map[string]any{"items": items, "text": text})
			} else {
				writeJSON(out, items)
			}
		} else {
			fmt.Fprintln(out, text)
		}
		return 0
	}

	report := mgr.UpdateAll(statuses, false, len(opts.only) > 0)
	var textLines []string
	for _, res := range report.Results {
		textLines = append(textLines, fmt.Sprintf("%s: %s · %s", res.Status.Definition.ID, res.Outcome, res.Message))
	}
	summary := fmt.Sprintf("\n%d updated · %d skipped · %d failed", report.UpdatedCount(), report.SkippedCount(), report.FailedCount())
	text := strings.Join(append(textLines, summary), "\n")
	if opts.jsonOut {
		items := make([]resultJSON, len(report.Results))
		for i, r := range report.Results {
			items[i] = toResultJSON(r)
		}
		if opts.withText {
			writeJSON(out, map[string]any{"results": items, "text": text})
		} else {
			writeJSON(out, items)
		}
	} else {
		for _, line := range textLines {
			fmt.Fprintln(out, line)
		}
		fmt.Fprintln(out, summary)
	}
	if report.FailedCount() > 0 {
		return 1
	}
	return 0
}

func formatStatuses(statuses []Status) string {
	lines := make([]string, 0, len(statuses))
	for _, s := range statuses {
		if s.Health != nil {
			lines = append(lines, *s.Health)
			continue
		}
		version := s.CurrentVersion
		if version == "" {
			version = "not installed"
		}
		release := ""
		eligibleText := ""
		if s.Release != nil && s.Release.LatestVersion != "" {
			release = " · latest " + s.Release.LatestVersion
			if s.RequiresReleaseAge() && s.Release.EligibleVersion != "" && s.Release.EligibleVersion != s.Release.LatestVersion {
				eligibleText = " · eligible " + s.Release.EligibleVersion + " (14 days old)"
			}
		}
		daemon := ""
		if s.DaemonAhead() {
			daemon = " · daemon " + s.DaemonVersion + " ahead"
		}
		errText := ""
		if s.CheckError != "" {
			errText = " · " + s.CheckError
		}
		lines = append(lines, s.Definition.ID+": "+version+release+eligibleText+daemon+errText)
		for _, copy := range s.OtherCopies {
			ver := "version unknown"
			if copy.Version != nil {
				ver = *copy.Version
			}
			lines = append(lines, fmt.Sprintf("  note: npm's global prefix holds another copy, not the one that runs: %s (%s)", copy.Path, ver))
		}
	}
	return strings.Join(lines, "\n")
}

type copyJSON struct {
	Path    string  `json:"path"`
	Version *string `json:"version"`
}

type configJSON struct {
	Label     string  `json:"label"`
	Path      string  `json:"path"`
	Exists    bool    `json:"exists"`
	Sensitive bool    `json:"sensitive"`
	Summary   *string `json:"summary"`
}

type statusJSON struct {
	ID                  string       `json:"id"`
	Name                string       `json:"name"`
	Installed           bool         `json:"installed"`
	Path                *string      `json:"path"`
	CurrentVersion      *string      `json:"currentVersion"`
	LatestVersion       *string      `json:"latestVersion"`
	DaemonVersion       *string      `json:"daemonVersion"`
	DaemonAhead         bool         `json:"daemonAhead"`
	PublishedAt         *string      `json:"publishedAt"`
	EligibleVersion     *string      `json:"eligibleVersion"`
	EligiblePublishedAt *string      `json:"eligiblePublishedAt"`
	UpdateTarget        *string      `json:"updateTarget"`
	UpdateAvailable     bool         `json:"updateAvailable"`
	AgeGateSatisfied    bool         `json:"ageGateSatisfied"`
	UpdateSource        string       `json:"updateSource"`
	CheckError          *string      `json:"checkError"`
	Health              *string      `json:"health,omitempty"`
	OtherCopies         []copyJSON   `json:"otherCopies"`
	Configs             []configJSON `json:"configs"`
}

type resultJSON struct {
	ID       string `json:"id"`
	Outcome  string `json:"outcome"`
	Message  string `json:"message"`
	ExitCode *int   `json:"exitCode"`
}

func nullableString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func nullableTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format("2006-01-02T15:04:05.000Z")
	return &s
}

func toStatusJSON(s Status, now time.Time) statusJSON {
	var latest, pub, eligVer, eligPub *string
	if s.Release != nil {
		latest = nullableString(s.Release.LatestVersion)
		pub = nullableTime(s.Release.PublishedAt)
		eligVer = nullableString(s.Release.EligibleVersion)
		eligPub = nullableTime(s.Release.EligiblePublishedAt)
	}
	copies := make([]copyJSON, len(s.OtherCopies))
	for i, c := range s.OtherCopies {
		copies[i] = copyJSON{Path: c.Path, Version: c.Version}
	}
	configs := make([]configJSON, len(s.Configs))
	for i, c := range s.Configs {
		configs[i] = configJSON{
			Label:     c.Label,
			Path:      c.Path,
			Exists:    c.Exists,
			Sensitive: c.Sensitive,
			Summary:   c.Summary,
		}
	}
	return statusJSON{
		ID:                  s.Definition.ID,
		Name:                s.Definition.DisplayName,
		Installed:           s.Installed(),
		Path:                nullableString(s.ExecutablePath),
		CurrentVersion:      nullableString(s.CurrentVersion),
		LatestVersion:       latest,
		DaemonVersion:       nullableString(s.DaemonVersion),
		DaemonAhead:         s.DaemonAhead(),
		PublishedAt:         pub,
		EligibleVersion:     eligVer,
		EligiblePublishedAt: eligPub,
		UpdateTarget:        nullableString(s.UpdateTargetVersion(false)),
		UpdateAvailable:     s.UpdateAvailable(),
		AgeGateSatisfied:    s.AgeGateSatisfied(now),
		UpdateSource:        string(s.EffectiveUpdateSource()),
		CheckError:          nullableString(s.CheckError),
		Health:              s.Health,
		OtherCopies:         copies,
		Configs:             configs,
	}
}

func toResultJSON(r UpdateResult) resultJSON {
	return resultJSON{
		ID:       r.Status.Definition.ID,
		Outcome:  string(r.Outcome),
		Message:  r.Message,
		ExitCode: r.ExitCode,
	}
}

func writeJSON(out io.Writer, v any) {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
