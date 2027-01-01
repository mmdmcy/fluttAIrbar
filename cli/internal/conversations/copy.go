package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fluttairbar/cli/internal/cliutil"
)

const (
	DefaultRSH  = "ssh -o BatchMode=yes -o ConnectTimeout=10"
	longTimeout = 4 * time.Hour
)

// Reach describes how to reach a peer device over SSH/rsync.
type Reach struct {
	RSH  string
	Host string
	Pack string
}

func (r Reach) run(home, command string, timeout time.Duration) cliutil.ShellResult {
	if timeout <= 0 {
		timeout = longTimeout
	}
	script := r.RSH + " " + cliutil.ShellQuote(r.Host) + " " + cliutil.ShellQuote(command)
	return cliutil.RunShell(context.Background(), script, "", home, timeout)
}

func remoteCLI(args, otherwise string) string {
	if otherwise == "" {
		otherwise = `echo "error=fluttairbar-cli is not installed there"; exit 127`
	}
	return fmt.Sprintf(`for f in "$HOME/.local/bin/fluttairbar-cli" "$(command -v fluttairbar-cli 2>/dev/null)" /opt/homebrew/bin/fluttairbar-cli /usr/local/bin/fluttairbar-cli; do [ -n "$f" ] && [ -x "$f" ] && exec "$f" %s; done; %s`, args, otherwise)
}

func rsyncCopy(home string, via Reach, limit int, from, to string, leaveOut []string) (string, error) {
	var patterns []string
	for _, p := range leaveOut {
		if p != "" && !strings.Contains(p, "\n") && !strings.Contains(p, "\r") {
			patterns = append(patterns, "/"+p)
		}
	}
	var scratch string
	if len(patterns) > 0 {
		dir, err := os.MkdirTemp("", "fluttairbar-exclude-*")
		if err != nil {
			return "", err
		}
		scratch = dir
		defer func() { _ = os.RemoveAll(scratch) }()
		listPath := filepath.Join(scratch, "list")
		if err := os.WriteFile(listPath, []byte(strings.Join(patterns, "\n")+"\n"), 0o600); err != nil {
			return "", err
		}
	}
	words := []string{
		"rsync",
		"-a",
		"--partial",
		"--exclude=.*.part",
		"--exclude=" + agyExcludedName,
	}
	if scratch != "" {
		words = append(words, "--exclude-from="+filepath.Join(scratch, "list"))
	}
	words = append(words, "--stats")
	if limit > 0 {
		words = append(words, fmt.Sprintf("--bwlimit=%d", limit))
	}
	words = append(words, "-e", via.RSH, from, to)

	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = cliutil.ShellQuote(w)
	}
	res := cliutil.RunShell(context.Background(), strings.Join(quoted, " "), "", home, longTimeout)
	if res.ExitCode != 0 {
		lines := strings.Split(strings.TrimSpace(res.Stderr), "\n")
		last := lines[len(lines)-1]
		if last == "" {
			last = "failed"
		}
		return "", &ConversationsError{Message: "rsync: " + last}
	}
	for _, line := range strings.Split(res.Stdout, "\n") {
		if strings.HasPrefix(line, "Total transferred file size") || strings.HasPrefix(line, "Total bytes sent") {
			return strings.TrimSpace(line), nil
		}
	}
	return "", nil
}

// copyState persists the last run result of each copy direction.
type copyState struct {
	local cliutil.Local
}

func (c copyState) ownPath() string {
	return filepath.Join(c.local.StateHome, "fluttairbar", "conversations.json")
}

func (c copyState) read() []map[string]any {
	data, err := os.ReadFile(c.ownPath())
	if err != nil {
		return []map[string]any{}
	}
	var out []map[string]any
	if err := json.Unmarshal(data, &out); err != nil || out == nil {
		return []map[string]any{}
	}
	return out
}

func (c copyState) write(runs []map[string]any) error {
	data, err := json.MarshalIndent(runs, "", "  ")
	if err != nil {
		return err
	}
	return cliutil.WriteAtomically(c.ownPath(), string(data))
}

func newRun(from, to, result, detail string) map[string]any {
	return map[string]any{
		"from":                       from,
		"to":                         to,
		"result":                     result,
		"detail":                     detail,
		"at_unix_seconds":            time.Now().Unix(),
		"failing_since_unix_seconds": int64(0),
	}
}

func parseRemoteReport(text string) map[string]any {
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &m); err != nil || m == nil {
		return nil
	}
	if m["schema_version"] == nil {
		return nil
	}
	return m
}

func notAppliedExclude(exclude []string, report map[string]any) []string {
	appliedSet := map[string]bool{}
	if list, ok := report["exclude"].([]any); ok {
		for _, item := range list {
			if s, ok := item.(string); ok {
				appliedSet[s] = true
			}
		}
	}
	var missing []string
	for _, x := range exclude {
		if !appliedSet[x] {
			missing = append(missing, x)
		}
	}
	return missing
}

func reportExcludedPaths(report map[string]any) []string {
	if report == nil {
		return nil
	}
	switch list := report["excluded_paths"].(type) {
	case []string:
		return list
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func asInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	default:
		return 0
	}
}

func runCopy(local cliutil.Local, settings *ConversationSettings, execute bool, reach map[string]Reach, bwlimit *int) (map[string]any, error) {
	me := local.Device
	var pairs []Pair
	for _, p := range settings.Pairs {
		if p.First == me || p.Second == me {
			pairs = append(pairs, p)
		}
	}
	if len(pairs) == 0 {
		return nil, &ConversationsError{
			Message: fmt.Sprintf(`%s is in no pair; add [[pair]] devices = ["%s", "OTHER"] to the conversations settings`, me, me),
		}
	}
	limit := 0
	if settings.BWLimitKbps != nil {
		limit = *settings.BWLimitKbps
	} else if bwlimit != nil {
		limit = *bwlimit
	}
	exclude := settings.Exclude
	var withExclude strings.Builder
	for _, x := range exclude {
		withExclude.WriteString(" --exclude ")
		withExclude.WriteString(cliutil.ShellQuote(x))
	}

	runs := make([]map[string]any, 0, len(pairs)*2)
	for _, pair := range pairs {
		peer := pair.First
		if peer == me {
			peer = pair.Second
		}
		if !execute {
			runs = append(runs,
				newRun(peer, me, "planned", fmt.Sprintf("would pack %s and copy its history here", peer)),
				newRun(me, peer, "planned", fmt.Sprintf("would pack %s and copy its history to %s", me, peer)),
			)
			continue
		}
		via, ok := reach[peer]
		if !ok {
			via = Reach{RSH: DefaultRSH, Host: peer}
		}
		mine, localErr := pack(local, settings)

		// Pull peer -> me
		otherwise := ""
		if via.Pack != "" {
			otherwise = via.Pack + withExclude.String()
		}
		remote := via.run(local.Home, remoteCLI("conversations pack --format json"+withExclude.String(), otherwise), longTimeout)
		if err := handlePull(local, via, limit, peer, me, exclude, remote); err != nil {
			run := newRun(peer, me, "failed", err.Error())
			if remote.ExitCode == 255 {
				run["unreachable"] = true
			}
			runs = append(runs, run)
		} else {
			theirs := parseRemoteReport(remote.Stdout)
			target := filepath.Join(local.Home, filepath.FromSlash(BackupRoot), peer)
			if err := os.MkdirAll(target, 0o755); err != nil {
				runs = append(runs, newRun(peer, me, "failed", err.Error()))
			} else {
				detail, err := rsyncCopy(local.Home, via, limit, fmt.Sprintf("%s:%s/%s/", via.Host, BackupRoot, peer), target+"/", reportExcludedPaths(theirs))
				if err != nil {
					runs = append(runs, newRun(peer, me, "failed", err.Error()))
				} else {
					runs = append(runs, newRun(peer, me, "ok", detail))
				}
			}
		}

		// Push me -> peer
		if localErr != nil {
			runs = append(runs, newRun(me, peer, "failed", "packing here: "+localErr.Error()))
			continue
		}
		if failed, ok := mine["failed"].([]string); ok && len(failed) > 0 {
			runs = append(runs, newRun(me, peer, "failed", "packing here: "+strings.Join(failed, ", ")))
			continue
		}
		made := via.run(local.Home, `mkdir -p "$HOME"/`+cliutil.ShellQuote(BackupRoot+"/"+me), time.Minute)
		if made.ExitCode != 0 {
			detail := strings.TrimSpace(made.Stderr)
			if detail == "" {
				detail = peer + " did not answer over SSH"
			}
			run := newRun(me, peer, "failed", detail)
			if made.ExitCode == 255 {
				run["unreachable"] = true
			}
			runs = append(runs, run)
			continue
		}
		detail, err := rsyncCopy(local.Home, via, limit, filepath.Join(local.Home, filepath.FromSlash(BackupRoot), me)+"/", fmt.Sprintf("%s:%s/%s/", via.Host, BackupRoot, me), reportExcludedPaths(mine))
		if err != nil {
			runs = append(runs, newRun(me, peer, "failed", err.Error()))
		} else {
			runs = append(runs, newRun(me, peer, "ok", detail))
		}
	}

	if execute {
		state := copyState{local: local}
		previous := state.read()
		for _, run := range runs {
			if run["result"] != "failed" {
				continue
			}
			var before map[string]any
			for _, p := range previous {
				if p["from"] == run["from"] && p["to"] == run["to"] && p["result"] == "failed" {
					before = p
					break
				}
			}
			if before == nil {
				run["failing_since_unix_seconds"] = run["at_unix_seconds"]
			} else {
				fs := asInt64(before["failing_since_unix_seconds"])
				if fs > 0 {
					run["failing_since_unix_seconds"] = fs
				} else {
					run["failing_since_unix_seconds"] = before["at_unix_seconds"]
				}
			}
		}
		_ = state.write(runs)
	}

	return map[string]any{
		"schema_version": ConversationsSchema,
		"executed":       execute,
		"runs":           runs,
	}, nil
}

func handlePull(local cliutil.Local, via Reach, limit int, peer, me string, exclude []string, remote cliutil.ShellResult) error {
	_ = local
	_ = via
	_ = limit
	_ = me
	if remote.ExitCode == 255 {
		detail := strings.TrimSpace(remote.Stderr)
		if detail == "" {
			detail = peer + " did not answer over SSH"
		}
		return &ConversationsError{Message: detail}
	}
	if remote.ExitCode == 64 {
		extra := ""
		if len(exclude) > 0 {
			extra = " exclude"
		}
		return &ConversationsError{Message: fmt.Sprintf("packing on %s: the fluttairbar-cli there is older than conversations%s; update it", peer, extra)}
	}
	theirs := parseRemoteReport(remote.Stdout)
	if theirs == nil {
		combined := strings.TrimSpace(remote.Stdout + remote.Stderr)
		lines := strings.Split(combined, "\n")
		last := lines[len(lines)-1]
		if last == "" {
			last = "no answer"
		} else {
			last = strings.TrimPrefix(last, "error=")
		}
		return &ConversationsError{Message: fmt.Sprintf("packing on %s: %s", peer, last)}
	}
	if missing := notAppliedExclude(exclude, theirs); len(missing) > 0 {
		quoted := make([]string, len(missing))
		for i, m := range missing {
			quoted[i] = `"` + m + `"`
		}
		return &ConversationsError{
			Message: fmt.Sprintf("packing on %s did not apply exclude %s (its packer is older than exclude): nothing copied from %s; update it", peer, strings.Join(quoted, ", "), peer),
		}
	}
	if failed, ok := theirs["failed"].([]any); ok && len(failed) > 0 {
		parts := make([]string, len(failed))
		for i, f := range failed {
			parts[i] = fmt.Sprint(f)
		}
		return &ConversationsError{Message: fmt.Sprintf("packing on %s failed: %s", peer, strings.Join(parts, ", "))}
	}
	return nil
}

func statusReport(local cliutil.Local, settings *ConversationSettings) (map[string]any, error) {
	sessions := 0
	var originalBytes int64
	for _, hs := range historySources {
		root := filepath.Join(local.Home, filepath.FromSlash(hs.From))
		files, _ := filesBelow(root, false)
		for _, f := range files {
			rest := ""
			if f != root {
				rest = posixRelative(strings.TrimPrefix(f, root+string(filepath.Separator)))
			}
			if !includedHistoryFile(hs.To, rest) {
				continue
			}
			if strings.HasSuffix(f, ".jsonl") {
				sessions++
			}
			if st, ok := fileState(f); ok {
				originalBytes += st.size
			}
		}
	}

	copies := []map[string]any{}
	backupDir := filepath.Join(local.Home, filepath.FromSlash(BackupRoot))
	if entries, err := os.ReadDir(backupDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dirPath := filepath.Join(backupDir, e.Name())
			files, _ := filesBelow(dirPath, false)
			count := 0
			var total int64
			var newest int64
			for _, f := range files {
				if strings.HasPrefix(filepath.Base(f), ".") {
					continue
				}
				st, ok := fileState(f)
				if !ok {
					continue
				}
				count++
				total += st.size
				sec := st.mtimeMicros / 1_000_000
				if sec > newest {
					newest = sec
				}
			}
			copies = append(copies, map[string]any{
				"device":              e.Name(),
				"files":               count,
				"bytes":               total,
				"newest_unix_seconds": newest,
			})
		}
	}
	sort.Slice(copies, func(i, j int) bool {
		return fmt.Sprint(copies[i]["device"]) < fmt.Sprint(copies[j]["device"])
	})

	runs := copyState{local: local}.read()
	now := time.Now().Unix()
	behind := []map[string]any{}
	for _, run := range runs {
		if run["result"] != "failed" {
			continue
		}
		since := asInt64(run["failing_since_unix_seconds"])
		if since <= 0 {
			since = asInt64(run["at_unix_seconds"])
		}
		if since <= 0 {
			since = now
		}
		days := (now - since) / 86400
		for _, c := range copies {
			if c["device"] == run["from"] {
				newest := asInt64(c["newest_unix_seconds"])
				if newest > 0 && (now-newest)/86400 > days {
					days = (now - newest) / 86400
				}
				break
			}
		}
		behind = append(behind, map[string]any{
			"from":   run["from"],
			"to":     run["to"],
			"days":   days,
			"detail": run["detail"],
		})
	}

	pairsJSON := make([][]string, len(settings.Pairs))
	for i, p := range settings.Pairs {
		pairsJSON[i] = []string{p.First, p.Second}
	}
	left, err := findLeftOut(local, settings.Exclude, filepath.Join(backupDir, local.Device))
	if err != nil {
		return nil, err
	}
	excList := settings.Exclude
	if excList == nil {
		excList = []string{}
	}
	return map[string]any{
		"schema_version": ConversationsSchema,
		"device":         local.Device,
		"sessions":       sessions,
		"original_bytes": originalBytes,
		"copies":         copies,
		"pairs":          pairsJSON,
		"last_runs":      runs,
		"behind":         behind,
		"exclude":        excList,
		"excluded":       left.toJSON(),
	}, nil
}

// ---------------------------------------------------------------- text

func mb(bytes int64) string {
	return fmt.Sprintf("%.0f MB", float64(bytes)/1e6)
}

func pluralCount(n any, what string) string {
	i := asInt64(n)
	suffix := "s"
	if i == 1 {
		suffix = ""
	}
	return fmt.Sprintf("%d %s%s", i, what, suffix)
}

func excludedLines(report map[string]any) []string {
	entries, _ := report["excluded"].([]map[string]any)
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		lines = append(lines, fmt.Sprintf(`  left out: %s (%s) whose path contains "%v" (exclude)`,
			pluralCount(e["projects"], "project"),
			pluralCount(e["sessions"], "session"),
			e["match"],
		))
	}
	return lines
}

func textPack(report map[string]any) string {
	lines := []string{
		fmt.Sprintf("%v: %v sessions, %s → %s in %v (%v packed now, %v unchanged, %v screenshots left out now)",
			report["device"], report["sessions"],
			mb(asInt64(report["original_bytes"])), mb(asInt64(report["copy_bytes"])),
			report["folder"], report["packed"], report["unchanged"], report["images_left_out"],
		),
	}
	lines = append(lines, excludedLines(report)...)
	if dropped := asInt64(report["history_lines_left_out"]); dropped > 0 {
		lines = append(lines, "  left out: "+pluralCount(dropped, "history line")+" of those projects")
	}
	if failed, ok := report["failed"].([]string); ok {
		for _, f := range failed {
			lines = append(lines, "  failed: "+f)
		}
	}
	return strings.Join(lines, "\n")
}

func textCopy(report map[string]any) string {
	runs, _ := report["runs"].([]map[string]any)
	lines := make([]string, len(runs))
	for i, r := range runs {
		lines[i] = fmt.Sprintf("%v → %v: %v %v", r["from"], r["to"], r["result"], r["detail"])
	}
	return strings.Join(lines, "\n")
}

func textStatus(report map[string]any) string {
	now := time.Now().Unix()
	copies, _ := report["copies"].([]map[string]any)
	lines := []string{
		fmt.Sprintf("Conversation history on %v: %v sessions, %s (Claude, Codex and Antigravity)",
			report["device"], report["sessions"], mb(asInt64(report["original_bytes"])),
		),
	}
	lines = append(lines, excludedLines(report)...)
	if len(copies) == 0 {
		lines = append(lines, "  no slim copies here yet: fluttairbar-cli conversations copy")
	}
	for _, c := range copies {
		newest := asInt64(c["newest_unix_seconds"])
		age := "-"
		if newest > 0 {
			age = fmt.Sprintf("%d h ago", (now-newest)/3600)
		}
		lines = append(lines, fmt.Sprintf("  copy of %-14s %v files, %s, newest %s",
			fmt.Sprint(c["device"]), c["files"], mb(asInt64(c["bytes"])), age,
		))
	}
	runs, _ := report["last_runs"].([]map[string]any)
	for _, r := range runs {
		lines = append(lines, fmt.Sprintf("  last copy %v → %v: %v %v", r["from"], r["to"], r["result"], r["detail"]))
	}
	return strings.Join(lines, "\n")
}

func wantsJSON(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--json" || arg == "-ojson" || arg == "--format=json" {
			return true
		}
		if (arg == "--format" || arg == "-o") && i+1 < len(args) && args[i+1] == "json" {
			return true
		}
	}
	return false
}

// Run executes `fluttairbar-cli conversations [pack|copy|verify claude|verify codex|verify agy]`.
func Run(args []string, in io.Reader, out, errOut io.Writer) int {
	opts, err := cliutil.ParseAgentOptions(args)
	if err != nil {
		return cliutil.WriteError(out, errOut, wantsJSON(args), err)
	}
	for _, ex := range opts.Exclude {
		if !ExcludeText(ex) {
			return cliutil.WriteError(out, errOut, opts.JSON, &cliutil.CliError{Exit: 64, Message: ExcludeRefused(ex)})
		}
	}
	local := cliutil.SystemLocal()
	exitCode, err := runWith(local, opts, in, out, errOut, nil)
	if err != nil {
		var ce *cliutil.CliError
		if errors.As(err, &ce) && ce.Exit == 0 {
			return 0
		}
		return cliutil.WriteError(out, errOut, opts.JSON, err)
	}
	return exitCode
}

func runWith(local cliutil.Local, opts *cliutil.AgentOptions, in io.Reader, out, errOut io.Writer, customReach map[string]Reach) (int, error) {
	store := &settingsStore{local: local, given: opts.Settings, name: "conversations.toml"}
	settings, err := loadConversationSettings(store, in)
	if err != nil {
		return 1, err
	}
	settings = settings.Excluding(opts.Exclude)

	command := "status"
	if len(opts.Words) > 0 {
		command = opts.Words[0]
	}
	if command == "verify" && len(opts.Words) == 2 {
		provider := opts.Words[1]
		if provider == "claude" || provider == "codex" || provider == "agy" {
			report, err := verifyHistory(local, settings, provider)
			if err != nil {
				return 1, err
			}
			summary := fmt.Sprintf("%v session files, %v records, %v unparsed original lines preserved, %v excluded files, %v failed",
				report["session_files"], report["records"], report["unparsed_lines"], report["excluded_files"], report["failed"],
			)
			if report["ok"] != true {
				return 1, &cliutil.CliError{Exit: 1, Message: fmt.Sprintf("No complete verified history: %s %v", summary, report["errors"])}
			}
			return 0, cliutil.WriteOutput(out, opts, report, "Verified "+summary)
		}
	}
	if len(opts.Words) > 1 {
		return 64, &cliutil.CliError{Exit: 64, Message: "usage: fluttairbar-cli conversations [pack|copy|verify claude|verify codex|verify agy] [--exclude TEXT]..."}
	}
	switch command {
	case "status":
		report, err := statusReport(local, settings)
		if err != nil {
			return 1, err
		}
		sp := store.path()
		if store.fromStdin() {
			sp = "-"
		}
		report["settings"] = sp
		return 0, cliutil.WriteOutput(out, opts, report, textStatus(report))
	case "pack":
		if opts.DryRun {
			fmt.Fprintln(errOut, "dry run, would: pack this device's history")
			return 0, nil
		}
		report, err := pack(local, settings)
		if err != nil {
			return 1, err
		}
		if failed, ok := report["failed"].([]string); ok && len(failed) > 0 {
			return 1, &cliutil.CliError{Exit: 1, Message: fmt.Sprintf("Could not pack %d file(s)", len(failed))}
		}
		return 0, cliutil.WriteOutput(out, opts, report, textPack(report))
	case "copy":
		reach := map[string]Reach{}
		for k, v := range customReach {
			reach[k] = v
		}
		names := map[string]bool{}
		for k := range opts.RSH {
			names[k] = true
		}
		for k := range opts.Hosts {
			names[k] = true
		}
		for k := range opts.Pack {
			names[k] = true
		}
		for name := range names {
			rsh := opts.RSH[name]
			if rsh == "" {
				rsh = DefaultRSH
			}
			host := opts.Hosts[name]
			if host == "" {
				host = name
			}
			reach[name] = Reach{RSH: rsh, Host: host, Pack: opts.Pack[name]}
		}
		report, err := runCopy(local, settings, !opts.DryRun, reach, opts.BWLimit)
		if err != nil {
			return 1, err
		}
		if err := cliutil.WriteOutput(out, opts, report, textCopy(report)); err != nil {
			return 1, err
		}
		if !opts.DryRun {
			failedCount := 0
			if runs, ok := report["runs"].([]map[string]any); ok {
				for _, r := range runs {
					if r["result"] == "failed" && r["unreachable"] != true {
						failedCount++
					}
				}
			}
			if failedCount > 0 {
				if !opts.JSON {
					fmt.Fprintf(errOut, "error: %d copy direction(s) failed\n", failedCount)
				}
				return 1, nil
			}
		}
		return 0, nil
	default:
		return 64, &cliutil.CliError{Exit: 64, Message: fmt.Sprintf(`unknown conversations command "%s": status, pack, copy, verify claude, verify codex, verify agy`, command)}
	}
}
