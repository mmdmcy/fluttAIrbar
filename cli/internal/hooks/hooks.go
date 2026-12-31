package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"fluttairbar/cli/internal/cliutil"
)

const (
	HooksSchema = "fluttairbar.hooks.v1"
	HooksFile   = "hooks.toml"
)

var (
	eventNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	dirTokenRe  = regexp.MustCompile(`^~/[A-Za-z0-9._/-]+$`)
)

// HooksError describes a hooks command error.
type HooksError struct {
	Message string
}

func (e *HooksError) Error() string { return e.Message }

// HookDef is one hook declared by a collection's hooks.toml.
type HookDef struct {
	Collection  string
	Name        string
	Agent       string
	Event       string
	Command     string
	Matcher     string
	Timeout     *int
	Description string
}

func (h HookDef) toJSON() map[string]any {
	var timeout any
	if h.Timeout != nil {
		timeout = *h.Timeout
	}
	return map[string]any{
		"name":        h.Name,
		"collection":  h.Collection,
		"agent":       h.Agent,
		"event":       h.Event,
		"matcher":     h.Matcher,
		"command":     h.Command,
		"timeout":     timeout,
		"description": h.Description,
	}
}

func normMatcher(v any) string {
	if v == nil {
		return ""
	}
	s := fmt.Sprint(v)
	if s == "*" {
		return ""
	}
	return s
}

func normTimeout(v any) any {
	if v == nil {
		return nil
	}
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		if n == math.Trunc(n) && !math.IsInf(n, 0) && !math.IsNaN(n) {
			return int(n)
		}
		return n
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
		if f, err := n.Float64(); err == nil {
			return f
		}
		return n.String()
	default:
		return v
	}
}

func timeoutEqual(def *int, found any) bool {
	if def == nil {
		return found == nil
	}
	nf := normTimeout(found)
	n, ok := nf.(int)
	return ok && n == *def
}

func sortStrings(ss []string) { sort.Strings(ss) }

// parseHooks parses one collection's hooks.toml text, substituting {dir} with dir.
func parseHooks(text, dir string) ([]HookDef, error) {
	parsed, err := cliutil.ParseTOML(text)
	if err != nil {
		return nil, err
	}
	var unknown []string
	for k := range parsed {
		if k != "hook" {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sortStrings(unknown)
		return nil, &cliutil.TomlError{Msg: fmt.Sprintf("unknown setting %s; hooks are [[hook]] tables", strings.Join(unknown, ", "))}
	}
	rawTables, ok := parsed["hook"]
	if !ok || rawTables == nil {
		return []HookDef{}, nil
	}
	tables, ok := rawTables.([]map[string]any)
	if !ok {
		return nil, &cliutil.TomlError{Msg: "hook should be [[hook]] tables"}
	}
	known := map[string]bool{
		"name": true, "agent": true, "event": true,
		"matcher": true, "command": true, "timeout": true, "description": true,
	}
	hooks := make([]HookDef, 0, len(tables))
	for _, tbl := range tables {
		name, err := cliutil.TomlText(tbl["name"], "hook name")
		if err != nil {
			return nil, err
		}
		if !cliutil.PlainName(name) {
			return nil, &cliutil.TomlError{Msg: fmt.Sprintf(`hook "%s" needs a plain name (letters, digits, -_.)`, name)}
		}
		var odd []string
		for k := range tbl {
			if !known[k] {
				odd = append(odd, k)
			}
		}
		if len(odd) > 0 {
			sortStrings(odd)
			return nil, &cliutil.TomlError{Msg: fmt.Sprintf("hook %s: unknown setting %s", name, strings.Join(odd, ", "))}
		}
		agent, err := cliutil.TomlText(tbl["agent"], "hook "+name+" agent")
		if err != nil {
			return nil, err
		}
		if !cliutil.PlainName(agent) {
			return nil, &cliutil.TomlError{Msg: fmt.Sprintf("hook %s needs the id of the agent that runs it", name)}
		}
		event, err := cliutil.TomlText(tbl["event"], "hook "+name+" event")
		if err != nil {
			return nil, err
		}
		if !eventNameRe.MatchString(event) {
			return nil, &cliutil.TomlError{Msg: fmt.Sprintf("hook %s needs an event name such as Stop", name)}
		}
		command, err := cliutil.TomlText(tbl["command"], "hook "+name+" command")
		if err != nil {
			return nil, err
		}
		command = strings.TrimSpace(command)
		if command == "" || strings.Contains(command, "\n") {
			return nil, &cliutil.TomlError{Msg: fmt.Sprintf("hook %s needs a command on one line", name)}
		}
		if strings.Contains(command, "{dir}") {
			if !dirTokenRe.MatchString(dir) || containsSegment(dir, "..") {
				return nil, &cliutil.TomlError{Msg: fmt.Sprintf("hook %s: {dir} needs a folder path without spaces or quotes; write the command in full", name)}
			}
			command = strings.ReplaceAll(command, "{dir}", dir)
		}
		var timeoutPtr *int
		if rawTimeout, exists := tbl["timeout"]; exists && rawTimeout != nil {
			n, ok := rawTimeout.(int)
			if !ok || n <= 0 {
				return nil, &cliutil.TomlError{Msg: fmt.Sprintf("hook %s: timeout is a number of seconds", name)}
			}
			timeoutPtr = &n
		}
		matcher, err := cliutil.TomlText(tbl["matcher"], "hook "+name+" matcher")
		if err != nil {
			return nil, err
		}
		if strings.Contains(matcher, "\n") {
			return nil, &cliutil.TomlError{Msg: fmt.Sprintf("hook %s: a matcher on one line", name)}
		}
		description, err := cliutil.TomlText(tbl["description"], "hook "+name+" description")
		if err != nil {
			return nil, err
		}
		hooks = append(hooks, HookDef{
			Collection:  dir,
			Name:        name,
			Agent:       agent,
			Event:       event,
			Command:     command,
			Matcher:     normMatcher(matcher),
			Timeout:     timeoutPtr,
			Description: description,
		})
	}
	return hooks, nil
}

func containsSegment(p, seg string) bool {
	for _, s := range strings.Split(p, "/") {
		if s == seg {
			return true
		}
	}
	return false
}

// HookSettings stores the list of registered hook collection directories.
type HookSettings struct {
	Collections []string
}

func parseHookSettings(text string) (*HookSettings, error) {
	parsed, err := cliutil.ParseTOML(text)
	if err != nil {
		return nil, err
	}
	var unknown []string
	for k := range parsed {
		if k != "collections" {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sortStrings(unknown)
		return nil, &cliutil.TomlError{Msg: "unknown setting " + strings.Join(unknown, ", ")}
	}
	cols, err := cliutil.TomlStrings(parsed["collections"], "collections")
	if err != nil {
		return nil, err
	}
	if cols == nil {
		cols = []string{}
	}
	return &HookSettings{Collections: cols}, nil
}

func (s *HookSettings) toTOML() string {
	return strings.Join([]string{
		"# Collections of agent hooks (folders with a hooks.toml), home-relative so",
		"# the same list holds on every device. `fluttairbar-cli hooks`.",
		"collections = " + cliutil.TomlStringList(s.Collections),
		"",
	}, "\n")
}

// SettingsStore reads and writes hooks.toml (or stdin when given "-").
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
		if isNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return string(data), nil
}

func (s *settingsStore) write(text string) error {
	if s.fromStdin() {
		return errors.New("these settings came from standard input; change them on the device they belong to")
	}
	return cliutil.WriteAtomically(s.path(), text)
}

// HookCollection represents one registered collection as probed on this device.
type HookCollection struct {
	Path  string
	State string
	Error string
	Hooks []HookDef
}

func (c HookCollection) toJSON() map[string]any {
	names := make([]string, len(c.Hooks))
	for i, h := range c.Hooks {
		names[i] = h.Name
	}
	m := map[string]any{
		"path":  c.Path,
		"state": c.State,
		"hooks": names,
	}
	if c.Error != "" {
		m["error"] = c.Error
	}
	return m
}

func readCollections(local cliutil.Local, paths []string) []HookCollection {
	found := make([]HookCollection, 0, len(paths))
	seen := map[string]string{}
	for _, p := range paths {
		folder := local.Expand(p)
		info, err := os.Stat(folder)
		if err != nil || !info.IsDir() {
			found = append(found, HookCollection{Path: p, State: "missing"})
			continue
		}
		filePath := filepath.Join(folder, HooksFile)
		data, err := os.ReadFile(filePath)
		if err != nil {
			if isNotExist(err) {
				found = append(found, HookCollection{Path: p, State: "empty", Error: "no " + HooksFile})
			} else {
				found = append(found, HookCollection{Path: p, State: "error", Error: HooksFile + ": " + err.Error()})
			}
			continue
		}
		hooks, err := parseHooks(string(data), local.Tilde(p))
		if err != nil {
			found = append(found, HookCollection{Path: p, State: "error", Error: HooksFile + ": " + err.Error()})
			continue
		}
		mine := map[string]string{}
		dupErr := ""
		for _, h := range hooks {
			for _, key := range []string{"name " + h.Name, "command " + h.Command} {
				other := seen[key]
				if other == "" {
					other = mine[key]
				}
				if other != "" {
					where := other
					if other == p {
						where = "this file"
					}
					kind := strings.SplitN(key, " ", 2)[0]
					dupErr = fmt.Sprintf("hook %s: its %s is also in %s", h.Name, kind, where)
					break
				}
				mine[key] = p
			}
			if dupErr != "" {
				break
			}
		}
		if dupErr != "" {
			found = append(found, HookCollection{Path: p, State: "error", Error: HooksFile + ": " + dupErr})
			continue
		}
		for k, v := range mine {
			seen[k] = v
		}
		state := "ok"
		if len(hooks) == 0 {
			state = "empty"
		}
		found = append(found, HookCollection{Path: p, State: state, Hooks: hooks})
	}
	return found
}

// FoundHook is one hook entry extracted from an agent's JSON settings file.
type FoundHook struct {
	Event   string
	Matcher string
	Type    string
	Command string
	Timeout any
}

func hooksShapeProblem(raw any) string {
	if raw == nil {
		return ""
	}
	hooksMap, ok := raw.(map[string]any)
	if !ok {
		return "its hooks are not an object"
	}
	for event, groupsRaw := range hooksMap {
		groups, ok := groupsRaw.([]any)
		if !ok {
			return fmt.Sprintf("hooks.%s is not a list", event)
		}
		for _, gRaw := range groups {
			group, ok := gRaw.(map[string]any)
			if !ok {
				return fmt.Sprintf("hooks.%s has an entry without a hooks list", event)
			}
			entries, ok := group["hooks"].([]any)
			if !ok {
				return fmt.Sprintf("hooks.%s has an entry without a hooks list", event)
			}
			for _, h := range entries {
				if _, ok := h.(map[string]any); !ok {
					return fmt.Sprintf("hooks.%s has a hook that is not an object", event)
				}
			}
		}
	}
	return ""
}

func hooksShapeProblemFor(settings map[string]any, format string) string {
	if format == "antigravity" {
		for blockName, blockRaw := range settings {
			block, ok := blockRaw.(map[string]any)
			if !ok {
				return blockName + " is not an object"
			}
			for field, val := range block {
				if field == "enabled" {
					if _, ok := val.(bool); !ok {
						return blockName + ".enabled is not a boolean"
					}
					continue
				}
				items, ok := val.([]any)
				if !ok {
					return blockName + "." + field + " is not a list"
				}
				for _, itemRaw := range items {
					item, ok := itemRaw.(map[string]any)
					if !ok {
						return blockName + "." + field + " has an entry that is not an object"
					}
					if nestedRaw, hasHooks := item["hooks"]; hasHooks {
						nested, ok := nestedRaw.([]any)
						if !ok {
							return blockName + "." + field + " has a malformed hooks list"
						}
						for _, h := range nested {
							if _, ok := h.(map[string]any); !ok {
								return blockName + "." + field + " has a malformed hooks list"
							}
						}
					} else {
						_, cmdOK := item["command"].(string)
						_, typeOK := item["type"].(string)
						if !cmdOK && !typeOK {
							return blockName + "." + field + " has an entry without a command or hooks list"
						}
					}
				}
			}
		}
		return ""
	}
	return hooksShapeProblem(settings["hooks"])
}

func isAgyToolEvent(event string) bool {
	return event == "PreToolUse" || event == "PostToolUse"
}

func foundHooks(settings map[string]any, format string) []FoundHook {
	if hooksShapeProblemFor(settings, format) != "" {
		return nil
	}
	var out []FoundHook
	if format == "antigravity" {
		blockNames := sortedKeys(settings)
		for _, blockName := range blockNames {
			block := settings[blockName].(map[string]any)
			if enabled, ok := block["enabled"].(bool); ok && !enabled {
				continue
			}
			events := sortedKeys(block)
			for _, event := range events {
				if event == "enabled" {
					continue
				}
				items := block[event].([]any)
				for _, itemRaw := range items {
					m := itemRaw.(map[string]any)
					if nestedRaw, hasHooks := m["hooks"]; hasHooks {
						matcher := normMatcher(m["matcher"])
						for _, hRaw := range nestedRaw.([]any) {
							hm := hRaw.(map[string]any)
							t := "command"
							if ts, ok := hm["type"].(string); ok {
								t = ts
							}
							cmd, _ := hm["command"].(string)
							out = append(out, FoundHook{
								Event:   event,
								Matcher: matcher,
								Type:    t,
								Command: cmd,
								Timeout: normTimeout(hm["timeout"]),
							})
						}
					} else {
						t := "command"
						if ts, ok := m["type"].(string); ok {
							t = ts
						}
						cmd, _ := m["command"].(string)
						out = append(out, FoundHook{
							Event:   event,
							Matcher: "",
							Type:    t,
							Command: cmd,
							Timeout: normTimeout(m["timeout"]),
						})
					}
				}
			}
		}
		return out
	}
	hooksMap, ok := settings["hooks"].(map[string]any)
	if !ok {
		return nil
	}
	for _, event := range sortedKeys(hooksMap) {
		groups := hooksMap[event].([]any)
		for _, gRaw := range groups {
			group := gRaw.(map[string]any)
			matcher := normMatcher(group["matcher"])
			for _, hRaw := range group["hooks"].([]any) {
				hm := hRaw.(map[string]any)
				t := ""
				if ts, ok := hm["type"]; ok && ts != nil {
					t = fmt.Sprint(ts)
				}
				cmd, _ := hm["command"].(string)
				out = append(out, FoundHook{
					Event:   event,
					Matcher: matcher,
					Type:    t,
					Command: cmd,
					Timeout: normTimeout(hm["timeout"]),
				})
			}
		}
	}
	return out
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sortStrings(keys)
	return keys
}

func hookState(hook HookDef, found []FoundHook) string {
	hasSame := false
	for _, entry := range found {
		if entry.Type == "command" && entry.Command == hook.Command {
			hasSame = true
			if entry.Event == hook.Event && entry.Matcher == hook.Matcher && timeoutEqual(hook.Timeout, entry.Timeout) {
				return "installed"
			}
		}
	}
	if !hasSame {
		return "missing"
	}
	return "different"
}

func cloneMap(src map[string]any) map[string]any {
	b, _ := json.Marshal(src)
	var dst map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	_ = dec.Decode(&dst)
	if dst == nil {
		dst = map[string]any{}
	}
	return dst
}

func withoutHook(settings map[string]any, command, format string) map[string]any {
	cp := cloneMap(settings)
	matchesCmd := func(raw any) bool {
		m, ok := raw.(map[string]any)
		if !ok {
			return false
		}
		t := "command"
		if tv, exists := m["type"]; exists && tv != nil {
			t = fmt.Sprint(tv)
		}
		cmd, _ := m["command"].(string)
		return t == "command" && cmd == command
	}
	if format == "antigravity" {
		for _, blockName := range sortedKeys(cp) {
			block := cp[blockName].(map[string]any)
			if enabled, ok := block["enabled"].(bool); ok && !enabled {
				continue
			}
			blockChanged := false
			for _, event := range sortedKeys(block) {
				if event == "enabled" {
					continue
				}
				items := block[event].([]any)
				var kept []any
				eventChanged := false
				for _, itemRaw := range items {
					m := itemRaw.(map[string]any)
					if nestedRaw, hasHooks := m["hooks"]; hasHooks {
						entries := nestedRaw.([]any)
						var left []any
						for _, h := range entries {
							if !matchesCmd(h) {
								left = append(left, h)
							}
						}
						if len(left) == len(entries) {
							kept = append(kept, m)
							continue
						}
						eventChanged = true
						if len(left) > 0 {
							nm := make(map[string]any, len(m))
							for k, v := range m {
								nm[k] = v
							}
							nm["hooks"] = left
							kept = append(kept, nm)
						}
					} else if matchesCmd(m) {
						eventChanged = true
					} else {
						kept = append(kept, m)
					}
				}
				if !eventChanged {
					continue
				}
				blockChanged = true
				if len(kept) == 0 {
					delete(block, event)
				} else {
					block[event] = kept
				}
			}
			if blockChanged {
				hasEvent := false
				for k := range block {
					if k != "enabled" {
						hasEvent = true
						break
					}
				}
				if !hasEvent {
					delete(cp, blockName)
				}
			}
		}
		return cp
	}
	hooksMap, ok := cp["hooks"].(map[string]any)
	if !ok {
		return cp
	}
	for _, event := range sortedKeys(hooksMap) {
		groups := hooksMap[event].([]any)
		var kept []any
		removed := false
		for _, gRaw := range groups {
			group := gRaw.(map[string]any)
			entries := group["hooks"].([]any)
			var left []any
			for _, hRaw := range entries {
				hm, ok := hRaw.(map[string]any)
				isMatch := ok && hm["type"] == "command" && hm["command"] == command
				if !isMatch {
					left = append(left, hRaw)
				}
			}
			if len(left) == len(entries) {
				kept = append(kept, group)
				continue
			}
			removed = true
			if len(left) > 0 {
				ng := make(map[string]any, len(group))
				for k, v := range group {
					ng[k] = v
				}
				ng["hooks"] = left
				kept = append(kept, ng)
			}
		}
		if !removed {
			continue
		}
		if len(kept) == 0 {
			delete(hooksMap, event)
		} else {
			hooksMap[event] = kept
		}
	}
	return cp
}

func withHook(settings map[string]any, hook HookDef, format string) map[string]any {
	cp := cloneMap(settings)
	handler := map[string]any{
		"type":    "command",
		"command": hook.Command,
	}
	if hook.Timeout != nil {
		handler["timeout"] = *hook.Timeout
	}
	if format == "antigravity" {
		block, ok := cp[hook.Name].(map[string]any)
		if !ok || block == nil {
			block = map[string]any{}
			cp[hook.Name] = block
		}
		list, _ := block[hook.Event].([]any)
		if isAgyToolEvent(hook.Event) || hook.Matcher != "" {
			group := map[string]any{"hooks": []any{handler}}
			if hook.Matcher != "" {
				group["matcher"] = hook.Matcher
			}
			list = append(list, group)
		} else {
			list = append(list, handler)
		}
		block[hook.Event] = list
		return cp
	}
	hooksMap, ok := cp["hooks"].(map[string]any)
	if !ok || hooksMap == nil {
		hooksMap = map[string]any{}
		cp["hooks"] = hooksMap
	}
	groups, _ := hooksMap[hook.Event].([]any)
	group := map[string]any{"hooks": []any{handler}}
	if hook.Matcher != "" {
		group["matcher"] = hook.Matcher
	}
	hooksMap[hook.Event] = append(groups, group)
	return cp
}

// AgentHooks represents one agent's hook settings as read from disk.
type AgentHooks struct {
	Agent      AgentDef
	Present    bool
	Text       string
	Exists     bool
	Settings   map[string]any
	Error      string
	Trust      map[string]bool
	TrustError string
}

func (a *AgentHooks) hasHooks() bool { return a.Agent.Hooks != "" }

func (a *AgentHooks) state() string {
	if !a.hasHooks() {
		return "none"
	}
	if a.Error != "" {
		return "error"
	}
	return "ok"
}

func isUnresolvedLink(p string) bool {
	info, err := os.Lstat(p)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false
	}
	_, err = os.Stat(p)
	return err != nil
}

func decodeJSONObject(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, err
	}
	// Ensure no trailing garbage.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("unexpected trailing content")
	}
	m, ok := parsed.(map[string]any)
	if !ok || m == nil {
		return nil, errors.New("not a JSON object")
	}
	return m, nil
}

func readAgents(local cliutil.Local, table []AgentDef) []*AgentHooks {
	agents := make([]*AgentHooks, 0, len(table))
	for _, def := range table {
		parent := filepath.Dir(local.Expand(def.Dir))
		info, err := os.Stat(parent)
		present := err == nil && info.IsDir()
		entry := &AgentHooks{Agent: def, Present: present, Settings: map[string]any{}}
		agents = append(agents, entry)
		if !present || !entry.hasHooks() {
			continue
		}
		p := local.Expand(def.Hooks)
		if isUnresolvedLink(p) {
			entry.Error = def.Hooks + " is a dangling symlink"
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			if isNotExist(err) {
				continue
			}
			entry.Error = def.Hooks + ": " + err.Error()
			continue
		}
		entry.Exists = true
		entry.Text = string(data)
		parsed, err := decodeJSONObject(data)
		if err != nil {
			if err.Error() == "not a JSON object" {
				entry.Error = def.Hooks + " is not a JSON object"
			} else {
				entry.Error = fmt.Sprintf("%s is not valid JSON (%s)", def.Hooks, err.Error())
			}
			continue
		}
		entry.Settings = parsed
		if problem := hooksShapeProblemFor(parsed, def.HooksFormat); problem != "" {
			entry.Error = def.Hooks + ": " + problem
		}
	}
	return agents
}

// HooksProbe holds the probed collections and agents on a device.
type HooksProbe struct {
	Device      string
	Collections []HookCollection
	Agents      []*AgentHooks
}

func (p *HooksProbe) hooks() []HookDef {
	var out []HookDef
	for _, c := range p.Collections {
		out = append(out, c.Hooks...)
	}
	return out
}

func (p *HooksProbe) agentOf(hook HookDef) *AgentHooks {
	for _, a := range p.Agents {
		if a.Agent.ID == hook.Agent {
			return a
		}
	}
	return nil
}

func (p *HooksProbe) stateOf(hook HookDef) string {
	entry := p.agentOf(hook)
	if entry == nil {
		return "unknown agent"
	}
	if !entry.hasHooks() {
		return "no hooks"
	}
	if !entry.Present {
		return "not here"
	}
	if entry.Error != "" {
		return "unreadable"
	}
	state := hookState(hook, foundHooks(entry.Settings, entry.Agent.HooksFormat))
	if state == "installed" && entry.Trust != nil && !entry.Trust[hook.Command] {
		return "untrusted"
	}
	return state
}

func readHookTrust(local cliutil.Local, probe *HooksProbe) {
	commands := map[string]bool{}
	for _, h := range probe.hooks() {
		commands[h.Command] = true
	}
	for _, entry := range probe.Agents {
		if !entry.Present || !entry.hasHooks() || len(entry.Agent.HookTrust) == 0 || entry.Error != "" {
			continue
		}
		hasKnown := false
		for _, f := range foundHooks(entry.Settings, entry.Agent.HooksFormat) {
			if commands[f.Command] {
				hasKnown = true
				break
			}
		}
		if !hasKnown {
			continue
		}
		listed, err := listHookTrust(entry.Agent.HookTrust, local, local.Expand(entry.Agent.Hooks))
		if err != nil {
			entry.TrustError = fmt.Sprintf("trust not read (%s)", err.Error())
			continue
		}
		trust := map[string]bool{}
		for _, h := range listed {
			prev, seen := trust[h.Command]
			if !seen {
				prev = true
			}
			trust[h.Command] = prev && h.Trusted()
		}
		entry.Trust = trust
	}
}

func probeHooks(local cliutil.Local, settings *HookSettings, table []AgentDef) *HooksProbe {
	return &HooksProbe{
		Device:      local.Device,
		Collections: readCollections(local, settings.Collections),
		Agents:      readAgents(local, table),
	}
}

func hooksReport(probe *HooksProbe, settingsPath string) map[string]any {
	allHooks := probe.hooks()
	known := map[string]bool{}
	for _, h := range allHooks {
		known[h.Command] = true
	}
	var here []*AgentHooks
	for _, a := range probe.Agents {
		if a.Present {
			here = append(here, a)
		}
	}
	rows := make([]map[string]any, 0, len(allHooks))
	installed := 0
	for _, h := range allHooks {
		st := probe.stateOf(h)
		if st == "installed" {
			installed++
		}
		row := h.toJSON()
		row["state"] = st
		foundList := []map[string]any{}
		if entry := probe.agentOf(h); entry != nil {
			for _, f := range foundHooks(entry.Settings, entry.Agent.HooksFormat) {
				if f.Type == "command" && f.Command == h.Command {
					foundList = append(foundList, map[string]any{
						"event":   f.Event,
						"matcher": f.Matcher,
						"timeout": f.Timeout,
					})
				}
			}
		}
		row["found"] = foundList
		rows = append(rows, row)
	}
	others := []map[string]any{}
	for _, entry := range here {
		for _, f := range foundHooks(entry.Settings, entry.Agent.HooksFormat) {
			if !known[f.Command] {
				others = append(others, map[string]any{
					"agent":   entry.Agent.ID,
					"event":   f.Event,
					"matcher": f.Matcher,
					"type":    f.Type,
					"command": f.Command,
				})
			}
		}
	}
	okCollections := 0
	colsJSON := make([]map[string]any, len(probe.Collections))
	for i, c := range probe.Collections {
		if c.State == "ok" {
			okCollections++
		}
		colsJSON[i] = c.toJSON()
	}
	var none []string
	agentsJSON := make([]map[string]any, 0, len(here))
	for _, entry := range here {
		if !entry.hasHooks() {
			none = append(none, entry.Agent.Name)
		}
		m := map[string]any{
			"agent":      entry.Agent.ID,
			"name":       entry.Agent.Name,
			"hooks_file": entry.Agent.Hooks,
			"state":      entry.state(),
		}
		if entry.hasHooks() {
			m["exists"] = entry.Exists
		}
		if entry.Error != "" {
			m["error"] = entry.Error
		}
		if entry.TrustError != "" {
			m["trust_error"] = entry.TrustError
		}
		agentsJSON = append(agentsJSON, m)
	}
	detail := fmt.Sprintf("%d collection(s), %d hook(s); %d of %d installed", okCollections, len(allHooks), installed, len(allHooks))
	if len(others) > 0 {
		detail += fmt.Sprintf("; %d hook(s) from elsewhere", len(others))
	}
	if len(none) > 0 {
		detail += "; no hooks: " + strings.Join(none, ", ")
	}
	rep := map[string]any{
		"schema_version": HooksSchema,
		"device":         probe.Device,
		"status":         "ok",
		"detail":         detail,
		"collections":    colsJSON,
		"agents":         agentsJSON,
		"hooks":          rows,
		"others":         others,
	}
	if settingsPath != "" {
		rep["settings"] = settingsPath
	}
	return rep
}

// HookStep describes one planned change to an agent's hook settings.
type HookStep struct {
	Hook   HookDef
	Action string
}

func (s HookStep) toJSON(file string) map[string]any {
	var timeout any
	if s.Hook.Timeout != nil {
		timeout = *s.Hook.Timeout
	}
	return map[string]any{
		"hook":    s.Hook.Name,
		"agent":   s.Hook.Agent,
		"file":    file,
		"action":  s.Action,
		"event":   s.Hook.Event,
		"matcher": s.Hook.Matcher,
		"command": s.Hook.Command,
		"timeout": timeout,
	}
}

// HookPlan holds the computed plan for install or remove.
type HookPlan struct {
	Device  string
	Remove  bool
	Steps   []HookStep
	InPlace []string
	Refused []string
	Files   map[string]string
	Order   []string // deterministic order of agent IDs in Files
}

func (p *HookPlan) question() string {
	seen := map[string]bool{}
	var touched []string
	for _, step := range p.Steps {
		f := p.Files[step.Hook.Agent]
		if !seen[f] {
			seen[f] = true
			touched = append(touched, f)
		}
	}
	verb := fmt.Sprintf("Add or trust %d hook(s) in", len(p.Steps))
	if p.Remove {
		verb = fmt.Sprintf("Take %d hook(s) out of", len(p.Steps))
	}
	return fmt.Sprintf("%s %s on %s (a dated copy is kept of each file that changes)?", verb, strings.Join(touched, ", "), p.Device)
}

func (p *HookPlan) toJSON() map[string]any {
	steps := make([]map[string]any, len(p.Steps))
	for i, s := range p.Steps {
		steps[i] = s.toJSON(p.Files[s.Hook.Agent])
	}
	action := "install"
	if p.Remove {
		action = "remove"
	}
	inPlace := p.InPlace
	if inPlace == nil {
		inPlace = []string{}
	}
	refused := p.Refused
	if refused == nil {
		refused = []string{}
	}
	return map[string]any{
		"schema_version": HooksSchema,
		"device":         p.Device,
		"action":         action,
		"steps":          steps,
		"in_place":       inPlace,
		"refused":        refused,
		"question":       p.question(),
	}
}

func hooksPlan(probe *HooksProbe, settings *HookSettings, names []string, all, remove, replace bool) (*HookPlan, error) {
	if !all && len(names) == 0 {
		if remove {
			return nil, &HooksError{Message: "name the hook to take out"}
		}
		return nil, &HooksError{Message: "name the hooks to install, or --all for every hook in every collection"}
	}
	if len(settings.Collections) == 0 {
		return nil, &HooksError{Message: "no hook collection registered: fluttairbar-cli hooks add ~/PATH (a folder with a " + HooksFile + ")"}
	}
	var broken []HookCollection
	for _, c := range probe.Collections {
		if c.State == "error" {
			broken = append(broken, c)
		}
	}
	allHooks := probe.hooks()
	for _, name := range names {
		found := false
		for _, h := range allHooks {
			if h.Name == name {
				found = true
				break
			}
		}
		if !cliutil.PlainName(name) || !found {
			have := "none"
			if len(allHooks) > 0 {
				ns := make([]string, len(allHooks))
				for i, h := range allHooks {
					ns[i] = h.Name
				}
				have = strings.Join(ns, ", ")
			}
			extra := ""
			if len(broken) > 0 {
				parts := make([]string, len(broken))
				for i, c := range broken {
					parts[i] = c.Path + ": " + c.Error
				}
				extra = " (unreadable: " + strings.Join(parts, "; ") + ")"
			}
			return nil, &HooksError{Message: fmt.Sprintf(`no hook "%s" in the collections on %s; there: %s%s`, name, probe.Device, have, extra)}
		}
	}
	nameSet := map[string]bool{}
	for _, n := range names {
		nameSet[n] = true
	}
	refused := make([]string, 0, len(broken))
	for _, c := range broken {
		refused = append(refused, c.Path+": "+c.Error)
	}
	inPlace := []string{}
	steps := []HookStep{}
	files := map[string]string{}
	var order []string
	for _, h := range allHooks {
		if !all && !nameSet[h.Name] {
			continue
		}
		state := probe.stateOf(h)
		entry := probe.agentOf(h)
		who := h.Agent + ": " + h.Name
		switch state {
		case "unknown agent":
			refused = append(refused, who+" names an agent this tool does not know (add it with [[agent]] in skills.toml)")
			continue
		case "no hooks":
			refused = append(refused, who+": "+entry.Agent.Name+" has no hooks")
			continue
		case "not here":
			refused = append(refused, who+": "+entry.Agent.Name+" is not on "+probe.Device)
			continue
		case "unreadable":
			refused = append(refused, who+": "+entry.Error+"; nothing changed in it")
			continue
		}
		if _, seen := files[h.Agent]; !seen {
			order = append(order, h.Agent)
		}
		files[h.Agent] = entry.Agent.Hooks
		if remove {
			if state == "missing" {
				inPlace = append(inPlace, who+" is not in "+entry.Agent.Hooks)
			} else {
				steps = append(steps, HookStep{Hook: h, Action: "remove"})
			}
		} else if state == "installed" {
			inPlace = append(inPlace, who)
		} else if state == "untrusted" {
			steps = append(steps, HookStep{Hook: h, Action: "trust"})
		} else if state == "missing" {
			steps = append(steps, HookStep{Hook: h, Action: "add"})
		} else if replace {
			steps = append(steps, HookStep{Hook: h, Action: "replace"})
		} else {
			refused = append(refused, fmt.Sprintf("%s: its command is in %s with another event, matcher or timeout; add --replace to put it as %s says", who, entry.Agent.Hooks, HooksFile))
		}
	}
	return &HookPlan{
		Device:  probe.Device,
		Remove:  remove,
		Steps:   steps,
		InPlace: inPlace,
		Refused: refused,
		Files:   files,
		Order:   order,
	}, nil
}

func formatPrettyJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func formatCompactJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSuffix(buf.String(), "\n")
}

func checkResult(before map[string]any, text string, steps []HookStep, format string) string {
	after, err := decodeJSONObject([]byte(text))
	if err != nil {
		if err.Error() == "not a JSON object" {
			return "not a JSON object"
		}
		return "not valid JSON"
	}
	if format != "antigravity" {
		rest := func(m map[string]any) string {
			cp := make(map[string]any, len(m))
			for k, v := range m {
				if k != "hooks" {
					cp[k] = v
				}
			}
			return formatCompactJSON(cp)
		}
		if rest(after) != rest(before) {
			return "a setting other than hooks changed"
		}
	}
	if problem := hooksShapeProblemFor(after, format); problem != "" {
		return problem
	}
	found := foundHooks(after, format)
	for _, step := range steps {
		st := hookState(step.Hook, found)
		if step.Action == "remove" {
			if st != "missing" {
				return step.Hook.Name + " would be " + st
			}
		} else {
			if st != "installed" {
				return step.Hook.Name + " would be " + st
			}
		}
	}
	mine := map[string]bool{}
	for _, step := range steps {
		mine[step.Hook.Command] = true
	}
	othersSig := func(m map[string]any) string {
		var parts []string
		for _, h := range foundHooks(m, format) {
			if !mine[h.Command] {
				parts = append(parts, fmt.Sprintf("%s|%s|%s|%s|%v", h.Event, h.Matcher, h.Type, h.Command, h.Timeout))
			}
		}
		return strings.Join(parts, "\n")
	}
	if othersSig(after) != othersSig(before) {
		return "another hook changed"
	}
	return ""
}

func writeInPlaceOf(p, text string, hasMode bool, mode os.FileMode) error {
	if isUnresolvedLink(p) {
		return &HooksError{Message: p + " is a dangling symlink; nothing changed"}
	}
	target := p
	if info, err := os.Lstat(p); err == nil && info.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil {
			return &HooksError{Message: fmt.Sprintf("%s: %s", p, err.Error())}
		}
		target = resolved
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp-%d", target, os.Getpid())
	writeMode := os.FileMode(0o644)
	if hasMode {
		writeMode = mode
	}
	if err := os.WriteFile(tmp, []byte(text), writeMode); err != nil {
		return err
	}
	if hasMode && runtime.GOOS != "windows" {
		if err := os.Chmod(tmp, mode); err != nil {
			_ = os.Remove(tmp)
			return &HooksError{Message: fmt.Sprintf("chmod %s: %s", tmp, err.Error())}
		}
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func runHooksPlan(local cliutil.Local, probe *HooksProbe, plan *HookPlan, today string) (map[string]any, error) {
	date := today
	if date == "" {
		date = cliutil.CivilDate(time.Now())
	}
	changed := []map[string]any{}
	for _, agentID := range plan.Order {
		var steps []HookStep
		for _, s := range plan.Steps {
			if s.Hook.Agent == agentID && s.Action != "trust" {
				steps = append(steps, s)
			}
		}
		if len(steps) == 0 {
			continue
		}
		var entry *AgentHooks
		for _, a := range probe.Agents {
			if a.Agent.ID == agentID {
				entry = a
				break
			}
		}
		if entry == nil {
			continue
		}
		shown := entry.Agent.Hooks
		p := local.Expand(shown)
		if isUnresolvedLink(p) {
			return nil, &HooksError{Message: shown + " is a dangling symlink; nothing changed"}
		}
		nowBytes, readErr := os.ReadFile(p)
		nowExists := readErr == nil
		if readErr != nil && !isNotExist(readErr) {
			return nil, &HooksError{Message: fmt.Sprintf("%s: %s", shown, readErr.Error())}
		}
		nowText := ""
		if nowExists {
			nowText = string(nowBytes)
		}
		if nowExists != entry.Exists || nowText != entry.Text {
			return nil, &HooksError{Message: shown + " changed while this ran; nothing changed, run it again"}
		}
		next := entry.Settings
		format := entry.Agent.HooksFormat
		for _, step := range steps {
			switch step.Action {
			case "add":
				next = withHook(next, step.Hook, format)
			case "replace":
				next = withHook(withoutHook(next, step.Hook.Command, format), step.Hook, format)
			default:
				next = withoutHook(next, step.Hook.Command, format)
			}
		}
		text, err := formatPrettyJSON(next)
		if err != nil {
			return nil, &HooksError{Message: err.Error()}
		}
		if problem := checkResult(entry.Settings, text, steps, format); problem != "" {
			return nil, &HooksError{Message: fmt.Sprintf("%s: refused, the result would be wrong (%s); nothing changed", shown, problem)}
		}
		var backupVal any
		var backupAbs string
		var mode os.FileMode
		hasMode := false
		if entry.Exists {
			info, err := os.Stat(p)
			if err != nil {
				return nil, &HooksError{Message: err.Error()}
			}
			mode = info.Mode().Perm()
			hasMode = true
			backupAbs = cliutil.UniqueBackupPath(p + ".bak-" + date)
			if err := copyFile(p, backupAbs, mode); err != nil {
				return nil, &HooksError{Message: err.Error()}
			}
			if runtime.GOOS != "windows" {
				if err := os.Chmod(backupAbs, mode); err != nil {
					return nil, &HooksError{Message: fmt.Sprintf("chmod %s: %s", backupAbs, err.Error())}
				}
			}
			backupVal = local.Tilde(backupAbs)
		}
		if err := writeInPlaceOf(p, text, hasMode, mode); err != nil {
			return nil, err
		}
		readBack, err := os.ReadFile(p)
		if err != nil || string(readBack) != text {
			beforeNote := "none (it was new)"
			if backupAbs != "" {
				beforeNote = local.Tilde(backupAbs)
			}
			return nil, &HooksError{Message: fmt.Sprintf("%s does not read back as written; the copy before is %s", shown, beforeNote)}
		}
		stepsJSON := make([]map[string]any, len(steps))
		for i, s := range steps {
			stepsJSON[i] = s.toJSON(shown)
		}
		changed = append(changed, map[string]any{
			"agent":  agentID,
			"file":   shown,
			"backup": backupVal,
			"steps":  stepsJSON,
		})
	}
	count := func(action string) int {
		n := 0
		for _, s := range plan.Steps {
			if s.Action == action {
				n++
			}
		}
		return n
	}
	return map[string]any{
		"schema_version": HooksSchema,
		"device":         plan.Device,
		"added":          count("add"),
		"replaced":       count("replace"),
		"removed":        count("remove"),
		"files":          changed,
	}, nil
}

func trustAfterPlan(local cliutil.Local, probe *HooksProbe, plan *HookPlan, done map[string]any, today string) map[string]any {
	date := today
	if date == "" {
		date = cliutil.CivilDate(time.Now())
	}
	trusted := 0
	per := []map[string]any{}
	errs := []string{}
	for _, entry := range probe.Agents {
		if plan.Remove || len(entry.Agent.HookTrust) == 0 {
			continue
		}
		commands := map[string]bool{}
		for _, step := range plan.Steps {
			if step.Hook.Agent == entry.Agent.ID {
				commands[step.Hook.Command] = true
			}
		}
		if len(commands) == 0 {
			continue
		}
		list, backupAbs, err := trustHooks(
			entry.Agent.HookTrust,
			local,
			local.Expand(entry.Agent.Hooks),
			commands,
			func(p string) string { return cliutil.UniqueBackupPath(p + ".bak-" + date) },
		)
		if err != nil {
			errs = append(errs, entry.Agent.ID+": "+err.Error())
			continue
		}
		trusted += len(list)
		keys := make([]string, len(list))
		for i, h := range list {
			keys[i] = h.Key
		}
		var backupVal any
		if backupAbs != "" {
			backupVal = local.Tilde(backupAbs)
		}
		per = append(per, map[string]any{
			"agent":  entry.Agent.ID,
			"hooks":  keys,
			"backup": backupVal,
		})
	}
	out := make(map[string]any, len(done)+3)
	for k, v := range done {
		out[k] = v
	}
	out["trusted"] = trusted
	out["trust"] = per
	out["trust_errors"] = errs
	return out
}

func isRepoURL(target string) bool {
	return strings.Contains(target, "://") || strings.HasPrefix(target, "git@")
}

func addHookCollection(local cliutil.Local, store *settingsStore, settings *HookSettings, path string) (map[string]any, error) {
	folder := local.Expand(path)
	var notes []string
	if info, err := os.Stat(folder); err == nil && info.IsDir() {
		filePath := filepath.Join(folder, HooksFile)
		data, err := os.ReadFile(filePath)
		if err != nil {
			if isNotExist(err) {
				return nil, &HooksError{Message: folder + " has no " + HooksFile}
			}
			return nil, &HooksError{Message: fmt.Sprintf("%s/%s: %s", path, HooksFile, err.Error())}
		}
		hooks, err := parseHooks(string(data), path)
		if err != nil {
			return nil, &HooksError{Message: fmt.Sprintf("%s/%s: %s", path, HooksFile, err.Error())}
		}
		names := make([]string, len(hooks))
		for i, h := range hooks {
			names[i] = h.Name
		}
		notes = append(notes, fmt.Sprintf("%d hook(s): %s", len(hooks), strings.Join(names, ", ")))
	} else {
		notes = append(notes, fmt.Sprintf("%s is not on %s (yet)", path, local.Device))
	}
	already := false
	for _, c := range settings.Collections {
		if c == path {
			already = true
			break
		}
	}
	if !already {
		settings.Collections = append(settings.Collections, path)
		if err := store.write(settings.toTOML()); err != nil {
			return nil, err
		}
	}
	if already {
		notes = append(notes, path+" was already registered")
	} else {
		notes = append(notes, fmt.Sprintf("%s registered in %s; install its hooks with fluttairbar-cli hooks install --all", path, store.path()))
	}
	return map[string]any{
		"schema_version": HooksSchema,
		"device":         local.Device,
		"path":           path,
		"registered":     !already,
		"detail":         strings.Join(notes, "; "),
	}, nil
}

// ---------------------------------------------------------------- text

func textHooksReport(report map[string]any) string {
	lines := []string{fmt.Sprintf("%v: %v", report["device"], report["detail"])}
	rows, _ := report["hooks"].([]map[string]any)
	cols, _ := report["collections"].([]map[string]any)
	for _, col := range cols {
		errSuffix := ""
		if e, ok := col["error"].(string); ok && e != "" {
			errSuffix = ": " + e
		}
		lines = append(lines, fmt.Sprintf("  %v (%v%s)", col["path"], col["state"], errSuffix))
		colPath := fmt.Sprint(col["path"])
		for _, row := range rows {
			if fmt.Sprint(row["collection"]) != colPath {
				continue
			}
			whereParts := []string{fmt.Sprint(row["agent"]), fmt.Sprint(row["event"])}
			if m, _ := row["matcher"].(string); m != "" {
				whereParts = append(whereParts, "["+m+"]")
			}
			where := strings.Join(whereParts, " ")
			desc, _ := row["description"].(string)
			if len(desc) > 60 {
				desc = desc[:60]
			}
			lines = append(lines, fmt.Sprintf("    %-20s %-22s %-10s %s", fmt.Sprint(row["name"]), where, fmt.Sprint(row["state"]), desc))
		}
	}
	agents, _ := report["agents"].([]map[string]any)
	for _, a := range agents {
		if a["state"] == "none" {
			continue
		}
		existsNote := ""
		if ex, _ := a["exists"].(bool); !ex {
			existsNote = " (not there yet)"
		}
		errNote := ""
		if e, ok := a["error"].(string); ok && e != "" {
			errNote = " - " + e
		}
		trustNote := ""
		if te, ok := a["trust_error"].(string); ok && te != "" {
			trustNote = " - " + te
		}
		lines = append(lines, fmt.Sprintf("  %v: %v%s%s%s", a["agent"], a["hooks_file"], existsNote, errNote, trustNote))
	}
	others, _ := report["others"].([]map[string]any)
	if len(others) > 0 {
		lines = append(lines, "  from elsewhere:")
		for _, o := range others {
			lines = append(lines, fmt.Sprintf("    %-8s %-18s %v", fmt.Sprint(o["agent"]), fmt.Sprint(o["event"]), o["command"]))
		}
	}
	if len(cols) == 0 {
		lines = append(lines, "  no hook collection registered: fluttairbar-cli hooks add ~/PATH (a folder with a "+HooksFile+")")
	}
	return strings.Join(lines, "\n")
}

func textHooksPlan(plan *HookPlan) string {
	verb := "add"
	if plan.Remove {
		verb = "take out"
	}
	var lines []string
	if len(plan.Steps) == 0 {
		lines = append(lines, fmt.Sprintf("%s: nothing to %s", plan.Device, verb))
	} else {
		lines = append(lines, fmt.Sprintf("%s: %d hook(s) to %s", plan.Device, len(plan.Steps), verb))
	}
	for _, s := range plan.Steps {
		lines = append(lines, fmt.Sprintf("  %-7s %-8s %-20s %s in %s", s.Action, s.Hook.Agent, s.Hook.Name, s.Hook.Event, plan.Files[s.Hook.Agent]))
	}
	if len(plan.InPlace) > 0 {
		lines = append(lines, "  already so: "+strings.Join(plan.InPlace, ", "))
	}
	for _, r := range plan.Refused {
		lines = append(lines, "  not done: "+r)
	}
	return strings.Join(lines, "\n")
}

func textHooksDone(done map[string]any) string {
	head := fmt.Sprintf("%v: %v added, %v replaced, %v taken out", done["device"], done["added"], done["replaced"], done["removed"])
	if t, ok := done["trusted"]; ok {
		head += fmt.Sprintf(", %v trusted", t)
	}
	lines := []string{head}
	files, _ := done["files"].([]map[string]any)
	for _, f := range files {
		if f["backup"] == nil {
			lines = append(lines, fmt.Sprintf("  %v (new)", f["file"]))
		} else {
			lines = append(lines, fmt.Sprintf("  %v, copy before: %v", f["file"], f["backup"]))
		}
	}
	trustList, _ := done["trust"].([]map[string]any)
	for _, t := range trustList {
		if t["backup"] != nil {
			lines = append(lines, fmt.Sprintf("  %v trust: copy before: %v", t["agent"], t["backup"]))
		}
	}
	trustErrs, _ := done["trust_errors"].([]string)
	for _, e := range trustErrs {
		lines = append(lines, "  not trusted: "+e)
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

// Run executes `fluttairbar-cli hooks ...`.
func Run(args []string, in io.Reader, out, errOut io.Writer) int {
	opts, err := cliutil.ParseAgentOptions(args)
	if err != nil {
		return cliutil.WriteError(out, errOut, wantsJSON(args), err)
	}
	local := cliutil.SystemLocal()
	if err := runWith(local, opts, in, out, errOut); err != nil {
		var ce *cliutil.CliError
		if errors.As(err, &ce) && ce.Exit == 0 {
			return 0
		}
		return cliutil.WriteError(out, errOut, opts.JSON, err)
	}
	return 0
}

func runWith(local cliutil.Local, opts *cliutil.AgentOptions, in io.Reader, out, errOut io.Writer) error {
	if opts.Agent != "" {
		return &cliutil.CliError{Exit: 64, Message: "each hook names its agent in its " + HooksFile + "; hooks take no --agent"}
	}
	store := &settingsStore{local: local, given: opts.Settings, name: "hooks.toml"}
	rawSettings, err := store.read(in)
	if err != nil {
		return &cliutil.CliError{Exit: 1, Message: fmt.Sprintf("%s: %s", store.path(), err.Error())}
	}
	settings, err := parseHookSettings(rawSettings)
	if err != nil {
		return &cliutil.CliError{Exit: 1, Message: fmt.Sprintf("%s: %s", store.path(), err.Error())}
	}
	table, err := loadAgentTable(local)
	if err != nil {
		return &cliutil.CliError{Exit: 1, Message: err.Error()}
	}
	probe := probeHooks(local, settings, table)
	command := "status"
	var rest []string
	if len(opts.Words) > 0 {
		command = opts.Words[0]
		rest = opts.Words[1:]
	}
	if command == "status" || command == "install" {
		readHookTrust(local, probe)
	}
	expectWords := func(n int, usage string) error {
		if len(rest) != n {
			return &cliutil.CliError{Exit: 64, Message: "usage: " + usage}
		}
		return nil
	}
	switch command {
	case "status":
		if err := expectWords(0, "fluttairbar-cli hooks [--format json]"); err != nil {
			return err
		}
		sp := store.path()
		if store.fromStdin() {
			sp = "-"
		}
		shown := hooksReport(probe, sp)
		return cliutil.WriteOutput(out, opts, shown, textHooksReport(shown))
	case "install", "remove":
		plan, err := hooksPlan(probe, settings, rest, opts.All, command == "remove", opts.Replace)
		if err != nil {
			return err
		}
		if len(plan.Steps) == 0 {
			return cliutil.WriteOutput(out, opts, plan.toJSON(), textHooksPlan(plan))
		}
		if !opts.JSON {
			fmt.Fprintln(out, textHooksPlan(plan))
		}
		question := plan.question()
		if opts.DryRun {
			planText := strings.TrimSpace(strings.SplitN(question, "?", 2)[0])
			fmt.Fprintf(errOut, "dry run, would: %s\n", planText)
			if opts.JSON {
				_ = cliutil.WriteOutput(out, opts, plan.toJSON(), textHooksPlan(plan))
			}
			return &cliutil.CliError{Exit: 0}
		}
		if err := cliutil.Approve(opts, question, nil, in, errOut); err != nil {
			return err
		}
		done, err := runHooksPlan(local, probe, plan, "")
		if err != nil {
			return err
		}
		done = trustAfterPlan(local, probe, plan, done, "")
		if trustErrs, _ := done["trust_errors"].([]string); len(trustErrs) > 0 {
			return &HooksError{
				Message: strings.ReplaceAll(textHooksDone(done), "\n", "; ") + "; the agent skips a hook it does not trust: run the install again once it can be asked",
			}
		}
		return cliutil.WriteOutput(out, opts, done, textHooksDone(done))
	case "add":
		if err := expectWords(1, "fluttairbar-cli hooks add ~/PATH"); err != nil {
			return err
		}
		target := rest[0]
		if isRepoURL(target) {
			return &cliutil.CliError{Exit: 1, Message: "clone the repository first, then add its folder"}
		}
		tildePath := local.Tilde(target)
		question := fmt.Sprintf("Register %s as a hook collection on %s?", tildePath, local.Device)
		if opts.DryRun {
			fmt.Fprintf(errOut, "dry run, would: %s\n", strings.TrimSuffix(question, "?"))
			return &cliutil.CliError{Exit: 0}
		}
		if err := cliutil.Approve(opts, question, nil, in, errOut); err != nil {
			return err
		}
		added, err := addHookCollection(local, store, settings, tildePath)
		if err != nil {
			return err
		}
		return cliutil.WriteOutput(out, opts, added, fmt.Sprint(added["detail"]))
	default:
		return &cliutil.CliError{Exit: 64, Message: fmt.Sprintf(`unknown hooks command "%s": status, install, remove, add`, command)}
	}
}
