package conversations

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"fluttairbar/cli/internal/cliutil"
)

const (
	ConversationsSchema = "fluttairbar.conversations.v1"
	BackupRoot          = "Backups/conversations"
	manifestName        = ".manifest.json"
	agyExcludedName     = ".excluded-agy.json"
)

type historySource struct {
	From string
	To   string
}

var historySources = []historySource{
	{".claude/projects", "claude/projects"},
	{".claude/history.jsonl", "claude/history.jsonl"},
	{".codex/sessions", "codex/sessions"},
	{".codex/archived_sessions", "codex/archived_sessions"},
	{".codex/history.jsonl", "codex/history.jsonl"},
	{".codex/session_index.jsonl", "codex/session_index.jsonl"},
	{".gemini/antigravity-cli/history.jsonl", "agy/history.jsonl"},
	{".gemini/antigravity-cli/brain", "agy/brain"},
}

var historyFiles = map[string]bool{
	"claude/history.jsonl":      true,
	"codex/history.jsonl":       true,
	"codex/session_index.jsonl": true,
	"agy/history.jsonl":         true,
}

var (
	agyTranscriptRelRe = regexp.MustCompile(`^[^/]+/\.system_generated/logs/transcript\.jsonl(\.gz)?$`)
	hasAlnumRe         = regexp.MustCompile(`[A-Za-z0-9]`)
	nonAlnumRe         = regexp.MustCompile(`[^A-Za-z0-9]`)
	winDriveRe         = regexp.MustCompile(`^[A-Za-z]:`)
	sessionIDRe        = regexp.MustCompile(`([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})\.jsonl(\.gz)?$`)
	safeDeviceRe       = regexp.MustCompile(`[^A-Za-z0-9._-]`)
	envCwdRe           = regexp.MustCompile(`<environment_context>\s*<cwd>([^<]+)</cwd>`)
	compressedExtRe    = regexp.MustCompile(`\.(gz|zst|xz|bz2|zip)$`)
	workspaceKeyBytes  = []byte(`"workspace"`)
	tempCounter        atomic.Uint64
)

// ConversationsError describes a conversations command error.
type ConversationsError struct {
	Message string
}

func (e *ConversationsError) Error() string { return e.Message }

// Pair connects two device names that keep copies of each other's history.
type Pair struct {
	First  string
	Second string
}

// Extra is an additional folder backed up alongside one device's history.
type Extra struct {
	Device string
	Path   string
}

// ConversationSettings holds parsed conversations.toml settings.
type ConversationSettings struct {
	Pairs       []Pair
	Extras      []Extra
	BWLimitKbps *int
	Exclude     []string
}

// Excluding returns a copy of settings with extra exclude entries added.
func (s *ConversationSettings) Excluding(more []string) *ConversationSettings {
	seen := map[string]bool{}
	exc := make([]string, 0, len(s.Exclude)+len(more))
	for _, x := range s.Exclude {
		if !seen[x] {
			seen[x] = true
			exc = append(exc, x)
		}
	}
	for _, x := range more {
		if !seen[x] {
			seen[x] = true
			exc = append(exc, x)
		}
	}
	return &ConversationSettings{
		Pairs:       s.Pairs,
		Extras:      s.Extras,
		BWLimitKbps: s.BWLimitKbps,
		Exclude:     exc,
	}
}

func parseConversationSettings(text string) (*ConversationSettings, error) {
	parsed, err := cliutil.ParseTOML(text)
	if err != nil {
		return nil, err
	}
	var pairs []Pair
	pairTables, err := asTables(parsed["pair"], "pair")
	if err != nil {
		return nil, err
	}
	for _, tbl := range pairTables {
		devices, err := cliutil.TomlStrings(tbl["devices"], "pair devices")
		if err != nil {
			return nil, err
		}
		if len(devices) != 2 || devices[0] == devices[1] {
			return nil, &cliutil.TomlError{Msg: "a [[pair]] names two different devices"}
		}
		pairs = append(pairs, Pair{First: devices[0], Second: devices[1]})
	}
	extraTables, err := asTables(parsed["extra"], "extra")
	if err != nil {
		return nil, err
	}
	extras := make([]Extra, 0, len(extraTables))
	for _, tbl := range extraTables {
		dev, err := cliutil.TomlText(tbl["device"], "extra device")
		if err != nil {
			return nil, err
		}
		p, err := cliutil.TomlText(tbl["path"], "extra path")
		if err != nil {
			return nil, err
		}
		extras = append(extras, Extra{Device: dev, Path: p})
	}
	var bwPtr *int
	if rawLimit, exists := parsed["bwlimit_kbps"]; exists && rawLimit != nil {
		n, ok := rawLimit.(int)
		if !ok || n < 0 {
			return nil, &cliutil.TomlError{Msg: "bwlimit_kbps should be a number of KB/s (0 = none)"}
		}
		bwPtr = &n
	}
	rawExclude, err := cliutil.TomlStrings(parsed["exclude"], "exclude")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	exclude := []string{}
	for _, item := range rawExclude {
		if !ExcludeText(item) {
			return nil, &cliutil.TomlError{Msg: ExcludeRefused(item)}
		}
		if !seen[item] {
			seen[item] = true
			exclude = append(exclude, item)
		}
	}
	return &ConversationSettings{
		Pairs:       pairs,
		Extras:      extras,
		BWLimitKbps: bwPtr,
		Exclude:     exclude,
	}, nil
}

func asTables(v any, name string) ([]map[string]any, error) {
	if v == nil {
		return nil, nil
	}
	t, ok := v.([]map[string]any)
	if !ok {
		return nil, &cliutil.TomlError{Msg: fmt.Sprintf("%s should be [[%s]] tables", name, name)}
	}
	return t, nil
}

// ExcludeText reports whether text can safely be used as an exclude entry.
func ExcludeText(text string) bool {
	return hasAlnumRe.MatchString(text)
}

// ExcludeRefused returns the standard error message for an invalid exclude entry.
func ExcludeRefused(text string) string {
	return fmt.Sprintf(`exclude "%s" names no project: give a part of its path with a letter or digit, such as "/Documents/acme"`, text)
}

func claudeName(p string) string {
	return nonAlnumRe.ReplaceAllString(p, "-")
}

func posixRelative(p string) string {
	if runtime.GOOS == "windows" {
		return strings.ReplaceAll(p, `\`, "/")
	}
	return p
}

func isSafeRelative(relative string) bool {
	norm := posixRelative(relative)
	if norm == "" {
		return true
	}
	if strings.HasPrefix(norm, "/") {
		return false
	}
	if runtime.GOOS == "windows" && winDriveRe.MatchString(norm) {
		return false
	}
	for _, part := range strings.Split(norm, "/") {
		if part == ".." || part == "." {
			return false
		}
	}
	return true
}

func includedHistoryFile(to, relative string) bool {
	if to != "agy/brain" {
		return true
	}
	norm := posixRelative(relative)
	if !isSafeRelative(norm) {
		return false
	}
	return agyTranscriptRelRe.MatchString(norm)
}

func uniqueTempPath(target string) (string, error) {
	parent := filepath.Dir(target)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	nonce := tempCounter.Add(1)
	var rb [4]byte
	_, _ = rand.Read(rb[:])
	randNum := binary.LittleEndian.Uint32(rb[:]) & ((1 << 30) - 1)
	name := fmt.Sprintf(".tmp.%d.%d.%x.part", os.Getpid(), nonce, randNum)
	return filepath.Join(parent, name), nil
}

func writeTempAtomically(target, content string) error {
	tmp, err := uniqueTempPath(target)
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

type spelledEntry struct {
	text string
	part string
}

// LeftOut tracks projects, sessions, and history lines excluded from packing/copying.
type LeftOut struct {
	Exclude       []string
	Paths         map[string]bool
	CodexIDs      map[string]bool
	AgyIDs        map[string]bool
	AgyWorkspaces map[string]map[string]bool

	projects map[string]map[string]bool
	sessions map[string]map[string]bool
	spelled  []spelledEntry
}

func newLeftOut(exclude []string) *LeftOut {
	spelled := make([]spelledEntry, len(exclude))
	for i, text := range exclude {
		spelled[i] = spelledEntry{text: text, part: strings.ToLower(claudeName(text))}
	}
	return &LeftOut{
		Exclude:       exclude,
		Paths:         map[string]bool{},
		CodexIDs:      map[string]bool{},
		AgyIDs:        map[string]bool{},
		AgyWorkspaces: map[string]map[string]bool{},
		projects:      map[string]map[string]bool{},
		sessions:      map[string]map[string]bool{},
		spelled:       spelled,
	}
}

func (l *LeftOut) matchOf(p string) string {
	sp := strings.ToLower(claudeName(p))
	for _, entry := range l.spelled {
		if strings.Contains(sp, entry.part) {
			return entry.text
		}
	}
	return ""
}

func (l *LeftOut) leavesOut(relative string) bool {
	norm := posixRelative(relative)
	if l.Paths[norm] {
		return true
	}
	parts := strings.Split(norm, "/")
	return len(parts) > 3 && parts[0] == "claude" && parts[1] == "projects" && l.Paths["claude/projects/"+parts[2]+"/"]
}

func (l *LeftOut) dropsLine(record any) bool {
	m, ok := record.(map[string]any)
	if !ok {
		return false
	}
	if project, ok := m["project"].(string); ok && l.matchOf(project) != "" {
		return true
	}
	if ws, ok := m["workspace"].(string); ok && l.matchOf(ws) != "" {
		return true
	}
	if id, ok := m["session_id"].(string); ok && l.CodexIDs[strings.ToLower(id)] {
		return true
	}
	if id, ok := m["id"].(string); ok && l.CodexIDs[strings.ToLower(id)] {
		return true
	}
	if id, ok := m["conversationId"].(string); ok && l.AgyIDs[strings.ToLower(id)] {
		return true
	}
	return false
}

func (l *LeftOut) addProject(match, project string) {
	if l.projects[match] == nil {
		l.projects[match] = map[string]bool{}
	}
	l.projects[match][project] = true
}

func (l *LeftOut) addSession(match, rel string) {
	if l.sessions[match] == nil {
		l.sessions[match] = map[string]bool{}
	}
	l.sessions[match][rel] = true
}

func (l *LeftOut) sortedPaths() []string {
	out := make([]string, 0, len(l.Paths))
	for p := range l.Paths {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func (l *LeftOut) toJSON() []map[string]any {
	out := make([]map[string]any, len(l.Exclude))
	for i, text := range l.Exclude {
		out[i] = map[string]any{
			"match":    text,
			"projects": len(l.projects[text]),
			"sessions": len(l.sessions[text]),
		}
	}
	return out
}

func shortHash(text string) string {
	var h1 uint32 = 0x811c9dc5
	var h2 uint32 = 0x01000193
	for i := 0; i < len(text); i++ {
		b := uint32(text[i])
		h1 = (h1 ^ b) * 0x01000193
		h2 = (h2 ^ (b + 31)) * 0x85ebca6b
	}
	return fmt.Sprintf("%08x%08x", h1, h2)
}

func agyExcludedCachePath(local cliutil.Local, folder string) string {
	abs, err := filepath.Abs(folder)
	if err != nil {
		abs = folder
	}
	norm := abs
	if runtime.GOOS == "windows" {
		norm = strings.ToLower(strings.ReplaceAll(norm, `\`, "/"))
	}
	norm = strings.TrimRight(norm, "/")
	safeDevice := safeDeviceRe.ReplaceAllString(local.Device, "_")
	if len(safeDevice) > 48 {
		safeDevice = safeDevice[:48]
	}
	return filepath.Join(local.StateHome, "fluttairbar", "excluded-agy", fmt.Sprintf("%s-%s.json", safeDevice, shortHash(norm)))
}

func readAgyWorkspacesCache(cachePath string) (map[string][]string, error) {
	data, err := os.ReadFile(cachePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string][]string{}, nil
		}
		return nil, &ConversationsError{Message: fmt.Sprintf("cannot read Antigravity exclusion cache %s: %s", cachePath, err.Error())}
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, &ConversationsError{Message: fmt.Sprintf("corrupt Antigravity exclusion cache %s: %s", cachePath, err.Error())}
	}
	obj, ok := decoded.(map[string]any)
	if !ok {
		return nil, &ConversationsError{Message: fmt.Sprintf("corrupt Antigravity exclusion cache %s: expected JSON object", cachePath)}
	}
	res := make(map[string][]string, len(obj))
	for k, v := range obj {
		list, ok := v.([]any)
		if !ok {
			return nil, &ConversationsError{Message: fmt.Sprintf("corrupt Antigravity exclusion cache %s: expected string -> list of strings", cachePath)}
		}
		ws := make([]string, 0, len(list))
		for _, item := range list {
			s, ok := item.(string)
			if !ok || s == "" {
				return nil, &ConversationsError{Message: fmt.Sprintf(`corrupt Antigravity exclusion cache %s: invalid workspace entry for "%s"`, cachePath, k)}
			}
			ws = append(ws, s)
		}
		res[k] = ws
	}
	return res, nil
}

var agyCacheMutexes sync.Map

func cacheMutex(cachePath string) *sync.Mutex {
	mu, _ := agyCacheMutexes.LoadOrStore(cachePath, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

func updateAgyWorkspaces(cachePath string, discovered map[string]map[string]bool) error {
	if len(discovered) == 0 {
		return nil
	}
	mu := cacheMutex(cachePath)
	mu.Lock()
	defer mu.Unlock()
	return withFileLock(cachePath+".lock", func() error {
		existing, err := readAgyWorkspacesCache(cachePath)
		if err != nil {
			return err
		}
		merged := map[string]map[string]bool{}
		for k, list := range existing {
			set := map[string]bool{}
			for _, w := range list {
				set[w] = true
			}
			merged[k] = set
		}
		changed := false
		for k, set := range discovered {
			target := merged[k]
			if target == nil {
				target = map[string]bool{}
				merged[k] = target
			}
			for w := range set {
				if !target[w] {
					target[w] = true
					changed = true
				}
			}
		}
		if !changed {
			return nil
		}
		keys := make([]string, 0, len(merged))
		for k := range merged {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make(map[string][]string, len(keys))
		for _, k := range keys {
			list := make([]string, 0, len(merged[k]))
			for w := range merged[k] {
				list = append(list, w)
			}
			sort.Strings(list)
			out[k] = list
		}
		encoded, err := json.Marshal(out)
		if err != nil {
			return err
		}
		return writeTempAtomically(cachePath, string(encoded))
	})
}

func foldersIn(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		// Do not follow symlinks: match Dart's listSync(followLinks: false).
		if e.Type().IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

func openMaybeGzip(p string) (io.Reader, func(), error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, func() {}, err
	}
	if strings.HasSuffix(p, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			_ = f.Close()
			return nil, func() {}, err
		}
		return gz, func() {
			_ = gz.Close()
			_ = f.Close()
		}, nil
	}
	return f, func() { _ = f.Close() }, nil
}

func stripLineEnding(line []byte) []byte {
	line = bytes.TrimSuffix(line, []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	return line
}

func scanJSONLRecords(p string, fn func(map[string]any)) {
	r, closeFn, err := openMaybeGzip(p)
	if err != nil {
		return
	}
	defer closeFn()
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(stripLineEnding(line))
			if len(trimmed) > 0 {
				var obj map[string]any
				if jerr := json.Unmarshal(trimmed, &obj); jerr == nil && obj != nil {
					fn(obj)
				}
			}
		}
		if err != nil {
			return
		}
	}
}

func agyWorkspacesInFile(p string) []string {
	r, closeFn, err := openMaybeGzip(p)
	if err != nil {
		return nil
	}
	defer closeFn()
	seen := map[string]bool{}
	var out []string
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 && bytes.Contains(line, workspaceKeyBytes) {
			trimmed := stripLineEnding(line)
			var obj map[string]any
			if jerr := json.Unmarshal(trimmed, &obj); jerr == nil && obj != nil {
				if ws, ok := obj["workspace"].(string); ok && ws != "" && !seen[ws] {
					seen[ws] = true
					out = append(out, ws)
				}
			}
		}
		if err != nil {
			return out
		}
	}
}

func sessionCwd(p string) string {
	r, closeFn, err := openMaybeGzip(p)
	if err != nil {
		return ""
	}
	defer closeFn()
	var envCwd string
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := stripLineEnding(line)
			var obj map[string]any
			if jerr := json.Unmarshal(trimmed, &obj); jerr == nil && obj != nil {
				typ, hasType := obj["type"]
				if payload, ok := obj["payload"].(map[string]any); ok {
					if !hasType || typ == nil || typ == "session_meta" || typ == "turn_context" {
						if cwd, ok := payload["cwd"].(string); ok && cwd != "" {
							return cwd
						}
					}
				}
				if typ == "message" && envCwd == "" {
					if content, ok := obj["content"].([]any); ok {
						for _, item := range content {
							m, ok := item.(map[string]any)
							if !ok {
								continue
							}
							text, ok := m["text"].(string)
							if !ok {
								continue
							}
							if match := envCwdRe.FindStringSubmatch(text); len(match) > 1 {
								envCwd = match[1]
								break
							}
						}
					}
				}
			}
		}
		if err != nil {
			return envCwd
		}
	}
}

func findLeftOut(local cliutil.Local, exclude []string, folder string) (*LeftOut, error) {
	left := newLeftOut(exclude)
	if len(exclude) == 0 {
		return left, nil
	}
	// Claude: project folder name encodes the path.
	nameSet := map[string]bool{}
	for _, n := range foldersIn(filepath.Join(local.Home, ".claude", "projects")) {
		nameSet[n] = true
	}
	for _, n := range foldersIn(filepath.Join(folder, "claude", "projects")) {
		nameSet[n] = true
	}
	for name := range nameSet {
		match := left.matchOf(name)
		if match == "" {
			continue
		}
		left.Paths["claude/projects/"+name+"/"] = true
		left.addProject(match, name)
		for _, base := range []string{
			filepath.Join(local.Home, ".claude", "projects", name),
			filepath.Join(folder, "claude", "projects", name),
		} {
			files, _ := filesBelow(base, false)
			for _, f := range files {
				if !strings.HasSuffix(f, ".jsonl") && !strings.HasSuffix(f, ".jsonl.gz") {
					continue
				}
				rest := posixRelative(strings.TrimPrefix(f, base+string(filepath.Separator)))
				left.addSession(match, name+"/"+strings.TrimSuffix(rest, ".gz"))
			}
		}
	}
	// Codex: each session records cwd in metadata (or env context).
	scanCodex := func(relative, p string) {
		cwd := sessionCwd(p)
		if cwd == "" {
			return
		}
		match := left.matchOf(cwd)
		if match == "" {
			return
		}
		left.Paths[relative+".gz"] = true
		left.addProject(match, claudeName(cwd))
		left.addSession(match, relative)
		if m := sessionIDRe.FindStringSubmatch(p); len(m) > 1 {
			left.CodexIDs[strings.ToLower(m[1])] = true
		}
	}
	for _, from := range []string{"sessions", "archived_sessions"} {
		base := filepath.Join(local.Home, ".codex", from)
		files, _ := filesBelow(base, false)
		for _, src := range files {
			if !strings.HasSuffix(src, ".jsonl") {
				continue
			}
			rel := "codex/" + from + "/" + posixRelative(strings.TrimPrefix(src, base+string(filepath.Separator)))
			scanCodex(rel, src)
		}
		copies := filepath.Join(folder, "codex", from)
		cfiles, _ := filesBelow(copies, false)
		for _, cp := range cfiles {
			if !strings.HasSuffix(cp, ".jsonl.gz") {
				continue
			}
			rest := strings.TrimPrefix(cp, copies+string(filepath.Separator))
			rest = strings.TrimSuffix(rest, ".gz")
			rel := "codex/" + from + "/" + posixRelative(rest)
			scanCodex(rel, cp)
		}
	}
	// Antigravity: history.jsonl + persisted exclusion cache + structured transcript workspace fields.
	type agyMatch struct {
		match     string
		workspace string
	}
	agyMatches := map[string]agyMatch{}
	recordAgy := func(id, workspace string) {
		match := left.matchOf(workspace)
		if match == "" {
			return
		}
		key := strings.ToLower(id)
		left.AgyIDs[key] = true
		if left.AgyWorkspaces[key] == nil {
			left.AgyWorkspaces[key] = map[string]bool{}
		}
		left.AgyWorkspaces[key][workspace] = true
		if _, exists := agyMatches[key]; !exists {
			agyMatches[key] = agyMatch{match: match, workspace: workspace}
		}
	}
	scanAgyHistory := func(p string) {
		scanJSONLRecords(p, func(rec map[string]any) {
			ws, okW := rec["workspace"].(string)
			id, okI := rec["conversationId"].(string)
			if !okW || !okI || id == "" {
				return
			}
			recordAgy(id, ws)
		})
	}
	scanAgyHistory(filepath.Join(local.Home, ".gemini", "antigravity-cli", "history.jsonl"))
	scanAgyHistory(filepath.Join(folder, "agy", "history.jsonl.gz"))
	cached, err := readAgyWorkspacesCache(agyExcludedCachePath(local, folder))
	if err != nil {
		return nil, err
	}
	for id, workspaces := range cached {
		for _, ws := range workspaces {
			recordAgy(id, ws)
		}
	}
	for _, base := range []string{
		filepath.Join(local.Home, ".gemini", "antigravity-cli", "brain"),
		filepath.Join(folder, "agy", "brain"),
	} {
		files, _ := filesBelow(base, false)
		for _, f := range files {
			rest := posixRelative(strings.TrimPrefix(f, base+string(filepath.Separator)))
			if !includedHistoryFile("agy/brain", rest) {
				continue
			}
			id := strings.ToLower(strings.SplitN(rest, "/", 2)[0])
			for _, ws := range agyWorkspacesInFile(f) {
				recordAgy(id, ws)
			}
			found, ok := agyMatches[id]
			if !ok {
				continue
			}
			clean := strings.TrimSuffix(rest, ".gz")
			left.Paths["agy/brain/"+clean+".gz"] = true
			left.addProject(found.match, claudeName(found.workspace))
			left.addSession(found.match, "agy/brain/"+clean)
		}
	}
	return left, nil
}

// filesBelow returns all regular files at or below root (not following symlinks), sorted.
func filesBelow(root string, strict bool) ([]string, error) {
	var out []string
	stack := []string{root}
	for len(stack) > 0 {
		next := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		info, err := os.Lstat(next)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if strict {
				return nil, err
			}
			continue
		}
		if info.Mode().IsRegular() {
			out = append(out, next)
			continue
		}
		if info.IsDir() {
			entries, err := os.ReadDir(next)
			if err != nil {
				if strict {
					return nil, err
				}
				continue
			}
			for _, e := range entries {
				stack = append(stack, filepath.Join(next, e.Name()))
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

type fileStat struct {
	size        int64
	mtimeMicros int64
}

func fileState(p string) (fileStat, bool) {
	info, err := os.Stat(p)
	if err != nil {
		return fileStat{}, false
	}
	return fileStat{
		size:        info.Size(),
		mtimeMicros: info.ModTime().UnixMicro(),
	}, true
}

type settingsStore struct {
	local cliutil.Local
	given string
	name  string
	stdin *string
}

func (s *settingsStore) ownPath() string {
	return filepath.Join(s.local.ConfigHome, "fluttairbar", s.name)
}

func (s *settingsStore) fromStdin() bool { return s.given == "-" }

func (s *settingsStore) path() string {
	if s.given != "" {
		return s.given
	}
	return s.ownPath()
}

func (s *settingsStore) read(in io.Reader) (string, error) {
	if s.fromStdin() {
		if s.stdin == nil {
			b, err := io.ReadAll(in)
			if err != nil {
				return "", err
			}
			str := strings.ReplaceAll(string(b), "\r\n", "\n")
			s.stdin = &str
		}
		return *s.stdin, nil
	}
	data, err := os.ReadFile(s.path())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return string(data), nil
}

func loadConversationSettings(store *settingsStore, in io.Reader) (*ConversationSettings, error) {
	raw, err := store.read(in)
	if err != nil {
		return nil, &ConversationsError{Message: fmt.Sprintf("%s: %s", store.path(), err.Error())}
	}
	s, err := parseConversationSettings(raw)
	if err != nil {
		return nil, &ConversationsError{Message: fmt.Sprintf("%s: %s", store.path(), err.Error())}
	}
	return s, nil
}
