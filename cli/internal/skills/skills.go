package skills

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"fluttairbar/cli/internal/cliutil"
)

const (
	SkillsSchema = "fluttairbar.skills.v1"
	UsageDays    = 30
	RetiredDir   = "~/.local/share/fluttairbar/retired"
)

// FoundSkill is one skill folder discovered inside a registered collection.
type FoundSkill struct {
	Collection  string
	Name        string
	Description string
	HeaderName  *string
	FirstLine   *string
}

// Probe holds the raw filesystem and usage snapshot for a device.
type Probe struct {
	Home          string
	SharedPresent *bool
	Commits       map[string]string
	Skills        []FoundSkill
	Present       []string
	Instructions  map[string]string
	Dirs          map[string]map[string]string
	Used          map[[2]string]int
}

// ProbeDevice inspects collections, skills, agent folders, instructions, and usage history.
func ProbeDevice(local cliutil.Local, collections []string, agents []AgentDef, shared string) *Probe {
	probe := &Probe{
		Home:         local.Home,
		Commits:      map[string]string{},
		Instructions: map[string]string{},
		Dirs:         map[string]map[string]string{},
		Used:         map[[2]string]int{},
	}
	if shared != "" {
		present := fileExists(local.Expand(shared))
		probe.SharedPresent = &present
	}
	for _, collection := range collections {
		folder := local.Expand(collection)
		info, err := os.Stat(folder)
		if err != nil || !info.IsDir() {
			continue
		}
		probe.Commits[collection] = gitShortCommit(folder)
		entries, err := os.ReadDir(folder)
		if err != nil {
			continue
		}
		var names []string
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasPrefix(name, ".") {
				names = append(names, name)
			}
		}
		slices.Sort(names)
		for _, name := range names {
			skillFile := filepath.Join(folder, name, "SKILL.md")
			if !fileExists(skillFile) {
				continue
			}
			data, err := os.ReadFile(skillFile)
			if err != nil {
				continue
			}
			lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
			field := func(key string) string {
				prefix := key + ":"
				for _, line := range lines {
					if strings.HasPrefix(line, prefix) {
						rest := line[len(prefix):]
						return strings.TrimLeft(rest, " ")
					}
				}
				return ""
			}
			desc := field("description")
			if runes := []rune(desc); len(runes) > 200 {
				desc = string(runes[:200])
			}
			hdrName := strings.ReplaceAll(field("name"), "\r", "")
			firstLine := ""
			if len(lines) > 0 {
				firstLine = strings.ReplaceAll(lines[0], "\r", "")
			}
			probe.Skills = append(probe.Skills, FoundSkill{
				Collection:  collection,
				Name:        name,
				Description: desc,
				HeaderName:  &hdrName,
				FirstLine:   &firstLine,
			})
		}
	}

	var folders []string
	for _, agent := range agents {
		agentDir := local.Expand(agent.Dir)
		parent := filepath.Dir(agentDir)
		if dirExists(parent) {
			probe.Present = append(probe.Present, agent.ID)
		}
		if agent.Instructions != "" {
			instPath := local.Expand(agent.Instructions)
			if _, resolved, isLink := cliutil.ReadLinkTarget(instPath); isLink {
				probe.Instructions[agent.ID] = "link:" + resolved
			} else if fileExists(instPath) {
				probe.Instructions[agent.ID] = "file"
			} else {
				probe.Instructions[agent.ID] = "missing"
			}
		}
		for _, dir := range append([]string{agent.Dir}, agent.Reads...) {
			if !slices.Contains(folders, dir) {
				folders = append(folders, dir)
			}
		}
	}

	for _, dir := range folders {
		expanded := local.Expand(dir)
		entries, err := os.ReadDir(expanded)
		if err != nil {
			continue
		}
		found := map[string]string{}
		for _, entry := range entries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			entryPath := filepath.Join(expanded, name)
			if _, resolved, isLink := cliutil.ReadLinkTarget(entryPath); isLink {
				found[name] = "link:" + resolved
			} else if fileExists(filepath.Join(entryPath, "SKILL.md")) {
				found[name] = "copy"
			}
		}
		probe.Dirs[dir] = found
	}

	probeUsage(local, agents, probe.Used, time.Now())
	return probe
}

func probeUsage(local cliutil.Local, agents []AgentDef, out map[[2]string]int, now time.Time) {
	cutoff := now.Add(-time.Duration(UsageDays) * 24 * time.Hour)
	for _, agent := range agents {
		if agent.History == "" || agent.Loaded == "" {
			continue
		}
		histDir := local.Expand(agent.History)
		if !dirExists(histDir) {
			continue
		}
		re, err := regexp.Compile(agent.Loaded)
		if err != nil {
			continue
		}
		var needle []byte
		if strings.Contains(agent.Loaded, "SKILL.md") || strings.Contains(agent.Loaded, `SKILL\.md`) {
			needle = []byte("SKILL.md")
		}
		var files []string
		_ = filepath.WalkDir(histDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil || info.ModTime().Before(cutoff) {
				return nil
			}
			files = append(files, path)
			return nil
		})
		if len(files) == 0 {
			continue
		}
		workers := runtime.GOMAXPROCS(0)
		if workers < 1 {
			workers = 1
		}
		if workers > len(files) {
			workers = len(files)
		}
		jobs := make(chan string, len(files))
		for _, f := range files {
			jobs <- f
		}
		close(jobs)

		var mu sync.Mutex
		counts := map[string]int{}
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				localCounts := map[string]int{}
				for path := range jobs {
					seen := scanSessionForSkills(path, re, needle)
					for skill := range seen {
						localCounts[skill]++
					}
				}
				if len(localCounts) > 0 {
					mu.Lock()
					for skill, count := range localCounts {
						counts[skill] += count
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		for skill, count := range counts {
			out[[2]string{agent.ID, skill}] = count
		}
	}
}

func scanSessionForSkills(path string, re *regexp.Regexp, needle []byte) map[string]struct{} {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	seen := map[string]struct{}{}
	if len(needle) > 0 {
		const chunkSize = 256 * 1024
		const overlap = 512
		buf := make([]byte, overlap+chunkSize)
		carry := 0
		for {
			n, rerr := f.Read(buf[carry:])
			total := carry + n
			if total > 0 {
				data := buf[:total]
				pos := 0
				for {
					idx := bytes.Index(data[pos:], needle)
					if idx < 0 {
						break
					}
					hit := pos + idx
					start := hit - 256
					if start < 0 {
						start = 0
					}
					end := hit + len(needle) + 16
					if end > len(data) {
						end = len(data)
					}
					for _, match := range re.FindAll(data[start:end], -1) {
						if skill := extractSkillName(string(match)); skill != "" {
							seen[skill] = struct{}{}
						}
					}
					pos = hit + len(needle)
				}
				if total > overlap {
					carry = copy(buf[:overlap], data[total-overlap:total])
				} else {
					carry = copy(buf[:total], data)
				}
			}
			if rerr != nil {
				if rerr != io.EOF {
					return seen
				}
				break
			}
		}
		return seen
	}
	reader := bufio.NewReaderSize(f, 64*1024)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			for _, match := range re.FindAllString(line, -1) {
				if skill := extractSkillName(match); skill != "" {
					seen[skill] = struct{}{}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return seen
}

func extractSkillName(match string) string {
	s := strings.TrimSpace(match)
	s = strings.TrimSuffix(s, "/SKILL.md")
	s = strings.TrimSuffix(s, `\SKILL.md`)
	s = strings.ReplaceAll(s, `\`, "/")
	s = strings.TrimRight(s, "/")
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	if !cliutil.PlainName(s) {
		return ""
	}
	return s
}

func gitShortCommit(folder string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", folder, "rev-parse", "--short", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return "-"
	}
	commit := strings.TrimSpace(string(out))
	if commit == "" {
		return "-"
	}
	return commit
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// SkillProblems checks a SKILL.md header for issues that hide or break the skill.
func SkillProblems(folder, description, name, first string) []string {
	found := []string{}
	if strings.TrimSpace(first) != "---" {
		found = append(found, "SKILL.md does not start with a --- header, so agents do not list it")
	}
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		found = append(found, "no name in the header")
	} else if trimmedName != folder {
		found = append(found, fmt.Sprintf("its name %q differs from its folder %q", trimmedName, folder))
	}
	if strings.TrimSpace(description) == "" {
		found = append(found, "no description: an agent cannot tell when to use it")
	}
	return found
}

// BuildReport produces the fluttairbar.skills.v1 report map from a Probe snapshot.
func BuildReport(
	device string,
	collections []string,
	off map[string][]string,
	shared string,
	table []AgentDef,
	probe *Probe,
	settings string,
) map[string]any {
	local := cliutil.Local{Home: probe.Home}
	sortedCols := append([]string(nil), collections...)
	slices.Sort(sortedCols)

	found := make(map[string]map[string]any, len(sortedCols))
	for _, path := range sortedCols {
		state := "missing"
		commit := ""
		if c, ok := probe.Commits[path]; ok {
			state = "ok"
			commit = c
		}
		found[path] = map[string]any{
			"path":   path,
			"state":  state,
			"commit": commit,
			"skills": []map[string]any{},
		}
	}

	for _, skill := range probe.Skills {
		col, ok := found[skill.Collection]
		if !ok || !cliutil.PlainName(skill.Name) {
			continue
		}
		problems := []string{}
		if skill.HeaderName != nil && skill.FirstLine != nil {
			problems = SkillProblems(skill.Name, skill.Description, *skill.HeaderName, *skill.FirstLine)
		}
		list := col["skills"].([]map[string]any)
		col["skills"] = append(list, map[string]any{
			"name":        skill.Name,
			"collection":  skill.Collection,
			"description": strings.TrimSpace(skill.Description),
			"problems":    problems,
		})
	}
	for _, col := range found {
		if col["state"] == "ok" && len(col["skills"].([]map[string]any)) == 0 {
			col["state"] = "empty"
		}
	}

	collectionRoots := make(map[string]string, len(found))
	for _, path := range sortedCols {
		collectionRoots[path] = canonicalPath(local.Expand(path))
	}

	collectionOf := func(name, target string) string {
		resolved := canonicalPath(target)
		for _, path := range sortedCols {
			skillsList := found[path]["skills"].([]map[string]any)
			hasName := false
			for _, sk := range skillsList {
				if sk["name"] == name {
					hasName = true
					break
				}
			}
			if !hasName {
				continue
			}
			if resolved == canonicalPath(filepath.Join(collectionRoots[path], name)) {
				return path
			}
		}
		return ""
	}

	linkedInto := map[string]map[string]string{}
	dirs := map[string]map[string]string{}
	for dir, entries := range probe.Dirs {
		li := map[string]string{}
		dm := map[string]string{}
		for name, kind := range entries {
			if strings.HasPrefix(kind, "link:") {
				target := kind[5:]
				if col := collectionOf(name, target); col != "" {
					li[name] = col
					dm[name] = "linked"
				} else {
					dm[name] = "link -> " + local.Tilde(target)
				}
			} else {
				dm[name] = kind
			}
		}
		linkedInto[dir] = li
		dirs[dir] = dm
	}

	stateIn := func(dir, name, collection string) string {
		state, ok := dirs[dir][name]
		if !ok {
			return ""
		}
		if state != "linked" || linkedInto[dir][name] == collection {
			return state
		}
		target := probe.Dirs[dir][name][5:]
		return "link -> " + local.Tilde(target)
	}

	resolvedShared := ""
	if shared != "" {
		resolvedShared = canonicalPath(local.Expand(shared))
	}

	agents := []map[string]any{}
	for _, agent := range table {
		if !slices.Contains(probe.Present, agent.ID) {
			continue
		}
		reads := agent.Reads
		if reads == nil {
			reads = []string{}
		}
		installed := map[string]string{}
		for k, v := range dirs[agent.Dir] {
			installed[k] = v
		}
		instState := ""
		if raw, ok := probe.Instructions[agent.ID]; ok {
			if strings.HasPrefix(raw, "link:") {
				target := raw[5:]
				if resolvedShared != "" && canonicalPath(target) == resolvedShared {
					instState = "linked"
				} else {
					instState = "link -> " + local.Tilde(target)
				}
			} else {
				instState = raw
			}
		}
		entry := map[string]any{
			"agent":        agent.ID,
			"name":         agent.Name,
			"dir":          agent.Dir,
			"reads":        reads,
			"installed":    installed,
			"instructions": instState,
		}
		if len(agent.Ask) > 0 {
			entry["ask"] = agent.Ask
		}
		agents = append(agents, entry)
	}

	isOff := func(agentID, name string) bool {
		return slices.Contains(off[agentID], name)
	}

	via := func(entry map[string]any, name, collection string) string {
		for _, dir := range entry["reads"].([]string) {
			if stateIn(dir, name, collection) == "linked" {
				return dir
			}
		}
		return ""
	}

	elsewhere := func(entry map[string]any, name, collection string) bool {
		check := append([]string{entry["dir"].(string)}, entry["reads"].([]string)...)
		for _, dir := range check {
			if into, ok := linkedInto[dir][name]; ok && into != collection {
				return true
			}
		}
		return false
	}

	rows := []map[string]any{}
	for _, path := range sortedCols {
		for _, skill := range found[path]["skills"].([]map[string]any) {
			name := skill["name"].(string)
			states := make(map[string]string, len(agents))
			counts := make(map[string]int, len(agents))
			for _, entry := range agents {
				id := entry["agent"].(string)
				offHere := isOff(id, name)
				installed := stateIn(entry["dir"].(string), name, path)
				through := via(entry, name, path)
				switch {
				case installed != "" && offHere:
					states[id] = installed + ", but off in skills.toml"
				case installed != "" && through != "":
					states[id] = installed + " (also via " + through + ")"
				case installed != "":
					states[id] = installed
				case through != "" && offHere:
					states[id] = "via " + through + ", off in skills.toml but visible through that folder"
				case through != "":
					states[id] = "via " + through
				case offHere:
					states[id] = "off"
				default:
					states[id] = "missing"
				}
				linkedHere := installed == "linked" || through != ""
				if !linkedHere && elsewhere(entry, name, path) {
					counts[id] = 0
				} else {
					counts[id] = probe.Used[[2]string{id, name}]
				}
			}
			rows = append(rows, map[string]any{
				"name":        name,
				"collection":  skill["collection"],
				"description": skill["description"],
				"agents":      states,
				"used":        counts,
				"problems":    skill["problems"],
			})
		}
	}

	ownDirs := make([]string, 0, len(agents))
	for _, entry := range agents {
		ownDirs = append(ownDirs, entry["dir"].(string))
	}
	rowNames := make(map[string]bool, len(rows))
	for _, row := range rows {
		rowNames[row["name"].(string)] = true
	}

	others := []map[string]any{}
	type folderPair struct {
		dir     string
		through bool
	}
	for _, entry := range agents {
		id := entry["agent"].(string)
		folders := []folderPair{{dir: entry["dir"].(string), through: false}}
		for _, dir := range entry["reads"].([]string) {
			if !slices.Contains(ownDirs, dir) {
				folders = append(folders, folderPair{dir: dir, through: true})
			}
		}
		for _, fp := range folders {
			dm := dirs[fp.dir]
			names := make([]string, 0, len(dm))
			for n := range dm {
				names = append(names, n)
			}
			slices.Sort(names)
			for _, name := range names {
				if rowNames[name] {
					continue
				}
				kind := dm[name]
				if fp.through {
					kind = kind + " in " + fp.dir
				}
				others = append(others, map[string]any{
					"agent": id,
					"name":  name,
					"kind":  kind,
					"used":  probe.Used[[2]string{id, name}],
				})
			}
		}
	}

	placed := func(state string) bool {
		return strings.HasPrefix(state, "linked") || strings.HasPrefix(state, "via ")
	}
	inPlace := 0
	for name := range rowNames {
		for _, entry := range agents {
			id := entry["agent"].(string)
			for _, row := range rows {
				if row["name"] == name && placed(row["agents"].(map[string]string)[id]) {
					inPlace++
					break
				}
			}
		}
	}
	wanted := len(rowNames) * len(agents)

	colsList := make([]map[string]any, 0, len(sortedCols))
	presentCols := 0
	for _, path := range sortedCols {
		col := found[path]
		if col["state"] != "missing" {
			presentCols++
		}
		colsList = append(colsList, col)
	}
	agentNames := make([]string, 0, len(agents))
	for _, a := range agents {
		agentNames = append(agentNames, a["name"].(string))
	}
	detail := fmt.Sprintf(
		"%d collection(s), %d skill(s); %d agent(s) here (%s); %d of %d in place",
		presentCols, len(rows), len(agents), strings.Join(agentNames, ", "), inPlace, wanted,
	)
	if len(others) > 0 {
		detail += fmt.Sprintf("; %d skill(s) from elsewhere", len(others))
	}

	report := map[string]any{
		"schema_version": SkillsSchema,
		"device":         device,
		"status":         "ok",
		"detail":         detail,
		"collections":    colsList,
		"agents":         agents,
		"skills":         rows,
		"others":         others,
		"usage_days":     UsageDays,
	}
	if shared != "" {
		report["instructions_file"] = shared
	}
	if probe.SharedPresent != nil && !*probe.SharedPresent {
		report["instructions_file_missing"] = true
	}
	if settings != "" {
		report["settings"] = settings
	}
	return report
}

func canonicalPath(p string) string {
	trimmed := strings.TrimSuffix(filepath.Clean(p), string(filepath.Separator))
	if trimmed == "" {
		return filepath.ToSlash(p)
	}
	if eval, err := filepath.EvalSymlinks(trimmed); err == nil {
		return filepath.ToSlash(filepath.Clean(eval))
	}
	parent := filepath.Dir(trimmed)
	if parent != trimmed {
		if evalParent, err := filepath.EvalSymlinks(parent); err == nil {
			return filepath.ToSlash(filepath.Join(evalParent, filepath.Base(trimmed)))
		}
	}
	return filepath.ToSlash(trimmed)
}

// Step represents one link, replace, or unlink action in an install plan.
type Step struct {
	Agent   string
	Skill   string
	Action  string // "link", "replace", or "unlink"
	Target  string
	Command string

	linkPath    string
	targetPath  string
	retiredPath string
	isDir       bool
}

// ToJSON converts the step to its JSON object representation.
func (s Step) ToJSON() map[string]any {
	return map[string]any{
		"agent":   s.Agent,
		"skill":   s.Skill,
		"action":  s.Action,
		"target":  s.Target,
		"command": s.Command,
	}
}

// Plan holds the planned actions for `skills install`.
type Plan struct {
	Device  string
	Skills  int
	Agents  int
	Steps   []Step
	InPlace []string
	Refused []string
}

// Replaced returns the number of replace steps in the plan.
func (p *Plan) Replaced() int {
	n := 0
	for _, s := range p.Steps {
		if s.Action == "replace" {
			n++
		}
	}
	return n
}

// Unlinked returns the number of unlink steps in the plan.
func (p *Plan) Unlinked() int {
	n := 0
	for _, s := range p.Steps {
		if s.Action == "unlink" {
			n++
		}
	}
	return n
}

// Script renders the POSIX shell representation of the plan for JSON parity.
func (p *Plan) Script() string {
	if len(p.Steps) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("set -eu\n")
	for _, s := range p.Steps {
		fmt.Fprintf(&b, "{ %s; } || exit $?\n", s.Command)
	}
	b.WriteString("echo done\n")
	return b.String()
}

// Question returns the approval prompt for this plan.
func (p *Plan) Question() string {
	unlinked := p.Unlinked()
	replaced := p.Replaced()
	made := len(p.Steps) - unlinked
	if made == 0 && unlinked > 0 {
		return fmt.Sprintf("Remove %d retired or switched-off skill link(s) on %s?", unlinked, p.Device)
	}
	var parts []string
	if replaced > 0 {
		parts = append(parts, fmt.Sprintf("%d of them in place of a copy (moved to %s)", replaced, RetiredDir))
	}
	if unlinked > 0 {
		parts = append(parts, fmt.Sprintf("and remove %d retired or switched-off link(s)", unlinked))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("Make %d link(s) on %s?", made, p.Device)
	}
	return fmt.Sprintf("Make %d link(s) on %s, %s?", made, p.Device, strings.Join(parts, " "))
}

// ToJSON converts the plan to its JSON object representation.
func (p *Plan) ToJSON() map[string]any {
	steps := make([]map[string]any, 0, len(p.Steps))
	for _, s := range p.Steps {
		steps = append(steps, s.ToJSON())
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
		"schema_version": SkillsSchema,
		"device":         p.Device,
		"skills":         p.Skills,
		"agents":         p.Agents,
		"steps":          steps,
		"in_place":       inPlace,
		"refused":        refused,
		"script":         p.Script(),
		"question":       p.Question(),
	}
}

func missingCollectionsMsg(hint string) string {
	return "no collection registered: " + hint
}

func checkAgent(table []AgentDef, agent string) error {
	for _, known := range table {
		if known.ID == agent {
			return nil
		}
	}
	ids := make([]string, len(table))
	for i, k := range table {
		ids[i] = k.ID
	}
	return fmt.Errorf("unknown agent %q; these read skills: %s (add one with [[agent]] in the settings)", agent, strings.Join(ids, ", "))
}

func rowFor(rows []map[string]any, name string) map[string]any {
	var first map[string]any
	for _, row := range rows {
		if row["name"] != name {
			continue
		}
		if first == nil {
			first = row
		}
		for _, state := range row["agents"].(map[string]string) {
			if strings.HasPrefix(state, "linked") || strings.HasPrefix(state, "via ") {
				return row
			}
		}
	}
	return first
}

// InstallPlan computes the link, replace, and unlink steps for `skills install`.
func InstallPlan(
	local cliutil.Local,
	report map[string]any,
	settings *SkillSettings,
	table []AgentDef,
	names []string,
	all bool,
	agent string,
	replace bool,
	today string,
) (*Plan, error) {
	if !all && len(names) == 0 {
		return nil, errors.New("name the skills to link, or --all for every skill in every collection")
	}
	if agent != "" {
		if err := checkAgent(table, agent); err != nil {
			return nil, err
		}
	}
	if len(settings.Collections) == 0 {
		return nil, errors.New(missingCollectionsMsg("fluttairbar-cli skills add ~/PATH (or a git URL)"))
	}
	rows := report["skills"].([]map[string]any)
	var chosen []map[string]any
	seen := map[string]bool{}
	for _, row := range rows {
		name := row["name"].(string)
		if seen[name] {
			continue
		}
		if all || slices.Contains(names, name) {
			seen[name] = true
			if r := rowFor(rows, name); r != nil {
				chosen = append(chosen, r)
			}
		}
	}
	for _, name := range names {
		found := false
		for _, row := range rows {
			if row["name"] == name {
				found = true
				break
			}
		}
		if !found {
			allNames := make([]string, 0, len(rows))
			for _, row := range rows {
				allNames = append(allNames, row["name"].(string))
			}
			return nil, fmt.Errorf("no skill %q in the collections on %s; there: %s", name, local.Device, strings.Join(allNames, ", "))
		}
	}
	allAgents := report["agents"].([]map[string]any)
	var agents []map[string]any
	for _, entry := range allAgents {
		if agent == "" || entry["agent"] == agent {
			agents = append(agents, entry)
		}
	}
	if len(agents) == 0 {
		extra := ""
		if agent != "" {
			extra = " (asked for " + agent + ")"
		}
		return nil, fmt.Errorf("no agent that reads skills is on %s%s", local.Device, extra)
	}

	if today == "" {
		today = cliutil.CivilDate(time.Time{})
	}
	replaceCmd := func(source, retired, ln string) string {
		slash := strings.LastIndexByte(retired, '/')
		folder := retired[:slash]
		base := retired[slash+1:]
		return fmt.Sprintf(
			`d=%s && b=%s && dst="$d/$b" && n=2 && while [ -e "$dst" ] || [ -L "$dst" ]; do dst="$d/$b-$n"; n=$((n + 1)); done && mkdir -p "$d" && mv %s "$dst" && %s`,
			cliutil.ShellPath(folder),
			cliutil.ShellQuote(base),
			cliutil.ShellPath(source),
			ln,
		)
	}

	steps := []Step{}
	inPlace := []string{}
	refused := []string{}
	planned := map[[2]string]bool{}

	for _, row := range chosen {
		name := row["name"].(string)
		col := row["collection"].(string)
		states := row["agents"].(map[string]string)
		for _, entry := range agents {
			id := entry["agent"].(string)
			dir := entry["dir"].(string)
			state := states[id]
			if state == "" {
				state = "missing"
			}
			viaPlanned := ""
			for _, folder := range entry["reads"].([]string) {
				if planned[[2]string{folder, name}] {
					viaPlanned = folder
					break
				}
			}
			if state == "missing" && viaPlanned != "" {
				inPlace = append(inPlace, fmt.Sprintf("%s: %s via %s", id, name, viaPlanned))
				continue
			}
			target := col + "/" + name
			link := dir + "/" + name
			ln := fmt.Sprintf("mkdir -p %s && ln -s %s %s", cliutil.ShellPath(dir), cliutil.ShellPath(target), cliutil.ShellPath(link))
			switch {
			case all && strings.HasPrefix(state, "linked, but off"):
				steps = append(steps, Step{
					Agent:    id,
					Skill:    name,
					Action:   "unlink",
					Target:   target,
					Command:  "rm -f " + cliutil.ShellPath(link),
					linkPath: local.Expand(link),
					isDir:    true,
				})
			case strings.HasPrefix(state, "linked"):
				inPlace = append(inPlace, id+": "+name)
			case strings.HasPrefix(state, "via "):
				inPlace = append(inPlace, id+": "+name+" "+state)
			case state == "off":
				if !all {
					refused = append(refused, fmt.Sprintf("%s: %s is switched off; fluttairbar-cli skills on %s --agent %s", id, name, name, id))
				}
			case state == "missing":
				planned[[2]string{dir, name}] = true
				steps = append(steps, Step{
					Agent:      id,
					Skill:      name,
					Action:     "link",
					Target:     target,
					Command:    ln,
					linkPath:   local.Expand(link),
					targetPath: local.Expand(target),
					isDir:      true,
				})
			case replace:
				retired := fmt.Sprintf("%s/skills-%s/%s-%s", RetiredDir, today, id, name)
				steps = append(steps, Step{
					Agent:       id,
					Skill:       name,
					Action:      "replace",
					Target:      target,
					Command:     replaceCmd(link, retired, ln),
					linkPath:    local.Expand(link),
					targetPath:  local.Expand(target),
					retiredPath: local.Expand(retired),
					isDir:       true,
				})
			default:
				refused = append(refused, fmt.Sprintf("%s: %s is already there as a %s; add --replace to move it to %s and link the collection's", id, name, state, RetiredDir))
			}
		}
	}

	// Retired or dangling symlinks pointing into a registered collection are
	// pruned on `install --all`; real copies and external symlinks stay untouched.
	if all {
		var colPrefixes []string
		for _, col := range settings.Collections {
			p := strings.TrimSuffix(col, "/") + "/"
			colPrefixes = append(colPrefixes, p)
			cp := strings.TrimSuffix(canonicalPath(local.Expand(col)), "/") + "/"
			if cp != p {
				colPrefixes = append(colPrefixes, cp)
			}
		}
		agentDirs := make(map[string]string, len(agents))
		for _, entry := range agents {
			agentDirs[entry["agent"].(string)] = entry["dir"].(string)
		}
		for _, other := range report["others"].([]map[string]any) {
			id := other["agent"].(string)
			dir, ok := agentDirs[id]
			if !ok {
				continue
			}
			kind := other["kind"].(string)
			if !strings.HasPrefix(kind, "link -> ") || strings.Contains(kind, " in ") {
				continue
			}
			otherTarget := strings.TrimPrefix(kind, "link -> ")
			inCollection := false
			for _, prefix := range colPrefixes {
				if strings.HasPrefix(otherTarget, prefix) {
					inCollection = true
					break
				}
			}
			if !inCollection {
				continue
			}
			otherName := other["name"].(string)
			link := dir + "/" + otherName
			steps = append(steps, Step{
				Agent:    id,
				Skill:    otherName,
				Action:   "unlink",
				Target:   otherTarget,
				Command:  "rm -f " + cliutil.ShellPath(link),
				linkPath: local.Expand(link),
				isDir:    true,
			})
		}
	}

	// Shared instructions file linked as each agent's own on `install --all`.
	shared := settings.Instructions
	if shared != "" && all && report["instructions_file_missing"] == true {
		refused = append(refused, fmt.Sprintf("the shared instructions %s are not on %s: put that repository there first (git clone), then install again", shared, local.Device))
	} else if shared != "" && all {
		for _, entry := range agents {
			id := entry["agent"].(string)
			var def *AgentDef
			for i := range table {
				if table[i].ID == id {
					def = &table[i]
					break
				}
			}
			if def == nil || def.Instructions == "" {
				continue
			}
			slash := strings.LastIndexByte(def.Instructions, '/')
			folder := "~"
			if slash > 0 {
				folder = def.Instructions[:slash]
			}
			ln := fmt.Sprintf("mkdir -p %s && ln -s %s %s", cliutil.ShellPath(folder), cliutil.ShellPath(shared), cliutil.ShellPath(def.Instructions))
			state := entry["instructions"].(string)
			switch {
			case state == "linked":
				inPlace = append(inPlace, id+": instructions")
			case state == "missing":
				steps = append(steps, Step{
					Agent:      id,
					Skill:      "(instructions)",
					Action:     "link",
					Target:     shared,
					Command:    ln,
					linkPath:   local.Expand(def.Instructions),
					targetPath: local.Expand(shared),
					isDir:      false,
				})
			case replace:
				base := def.Instructions[slash+1:]
				retired := fmt.Sprintf("%s/instructions-%s/%s-%s", RetiredDir, today, id, base)
				steps = append(steps, Step{
					Agent:       id,
					Skill:       "(instructions)",
					Action:      "replace",
					Target:      shared,
					Command:     replaceCmd(def.Instructions, retired, ln),
					linkPath:    local.Expand(def.Instructions),
					targetPath:  local.Expand(shared),
					retiredPath: local.Expand(retired),
					isDir:       false,
				})
			default:
				refused = append(refused, fmt.Sprintf("%s: its instructions %s are a %s; add --replace to move them to %s and link %s", id, def.Instructions, state, RetiredDir, shared))
			}
		}
	}

	return &Plan{
		Device:  local.Device,
		Skills:  len(chosen),
		Agents:  len(agents),
		Steps:   steps,
		InPlace: inPlace,
		Refused: refused,
	}, nil
}

// RunPlan executes every step in plan natively in Go (no shell subprocesses).
func RunPlan(local cliutil.Local, plan *Plan) (map[string]any, error) {
	linked := 0
	for _, step := range plan.Steps {
		switch step.Action {
		case "link":
			if err := cliutil.CreateLink(step.linkPath, step.targetPath, step.isDir); err != nil {
				return nil, fmt.Errorf("%s: linking failed: %s -> %s: %w", plan.Device, step.linkPath, step.targetPath, err)
			}
			linked++
		case "replace":
			dst := cliutil.UniqueBackupPath(step.retiredPath)
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return nil, fmt.Errorf("%s: linking failed: mkdir %s: %w", plan.Device, filepath.Dir(dst), err)
			}
			if err := os.Rename(step.linkPath, dst); err != nil {
				return nil, fmt.Errorf("%s: linking failed: move %s -> %s: %w", plan.Device, step.linkPath, dst, err)
			}
			if err := cliutil.CreateLink(step.linkPath, step.targetPath, step.isDir); err != nil {
				return nil, fmt.Errorf("%s: linking failed: %s -> %s: %w", plan.Device, step.linkPath, step.targetPath, err)
			}
		case "unlink":
			if _, _, isLink := cliutil.ReadLinkTarget(step.linkPath); !isLink {
				if _, err := os.Lstat(step.linkPath); errors.Is(err, os.ErrNotExist) {
					continue
				}
				return nil, fmt.Errorf("%s: refusing to remove non-symlink %s", plan.Device, step.linkPath)
			}
			if err := os.Remove(step.linkPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("%s: unlinking failed: %s: %w", plan.Device, step.linkPath, err)
			}
		default:
			return nil, fmt.Errorf("%s: unknown plan action %q", plan.Device, step.Action)
		}
	}
	return map[string]any{
		"schema_version": SkillsSchema,
		"device":         plan.Device,
		"linked":         linked,
		"replaced":       plan.Replaced(),
		"unlinked":       plan.Unlinked(),
		"output":         "done",
	}, nil
}

// SwitchSkill turns a skill on or off for one agent or every present agent.
func SwitchSkill(
	local cliutil.Local,
	store *SettingsStore,
	settings *SkillSettings,
	report map[string]any,
	name string,
	agent string,
	on bool,
	freshReport func() map[string]any,
) (map[string]any, error) {
	if !cliutil.PlainName(name) {
		return nil, fmt.Errorf("%q is not a skill name", name)
	}
	table, err := settings.AgentTable()
	if err != nil {
		return nil, err
	}
	if agent != "" {
		if err := checkAgent(table, agent); err != nil {
			return nil, err
		}
	}
	rows := report["skills"].([]map[string]any)
	row := rowFor(rows, name)
	if row == nil {
		return nil, fmt.Errorf("no skill %q in the registered collections (%s); fluttairbar-cli skills lists them", name, strings.Join(settings.Collections, ", "))
	}
	present := report["agents"].([]map[string]any)
	var agents []string
	if agent != "" {
		agents = []string{agent}
	} else {
		for _, entry := range present {
			agents = append(agents, entry["agent"].(string))
		}
	}
	if settings.Off == nil {
		settings.Off = map[string][]string{}
	}
	for _, id := range agents {
		list := slices.DeleteFunc(append([]string(nil), settings.Off[id]...), func(s string) bool { return s == name })
		if !on {
			list = append(list, name)
			slices.Sort(list)
		}
		if len(list) == 0 {
			delete(settings.Off, id)
		} else {
			settings.Off[id] = list
		}
	}
	if err := store.Write(settings.ToTOML()); err != nil {
		return nil, err
	}

	lines := []string{}
	if on {
		plan, err := InstallPlan(local, freshReport(), settings, table, []string{name}, false, agent, false, "")
		if err != nil {
			return nil, err
		}
		lines = append(lines, plan.Refused...)
		if len(plan.Steps) == 0 {
			lines = append(lines, fmt.Sprintf("%s: on, already in place for %s", name, strings.Join(agents, ", ")))
		} else {
			done, err := RunPlan(local, plan)
			if err != nil {
				return nil, err
			}
			lines = append(lines, fmt.Sprintf("%s: switched on and linked (%d link(s))", name, done["linked"]))
		}
	} else {
		states := row["agents"].(map[string]string)
		for _, id := range agents {
			var def *AgentDef
			for i := range table {
				if table[i].ID == id {
					def = &table[i]
					break
				}
			}
			if def == nil {
				continue
			}
			link := local.Expand(def.Dir + "/" + name)
			state := states[id]
			if state == "" {
				state = "missing"
			}
			if _, _, isLink := cliutil.ReadLinkTarget(link); strings.HasPrefix(state, "linked") && isLink {
				if err := os.Remove(link); err != nil {
					return nil, err
				}
				lines = append(lines, fmt.Sprintf("%s: %s off, link removed (the skill stays in %s)", id, name, local.Tilde(row["collection"].(string))))
			} else if strings.HasPrefix(state, "copy") {
				lines = append(lines, fmt.Sprintf("%s: %s off in skills.toml; a copy (not a link) is in %s, left alone", id, name, local.Tilde(link)))
			} else {
				lines = append(lines, fmt.Sprintf("%s: %s off", id, name))
			}
			for _, dir := range def.Reads {
				held := false
				for _, other := range present {
					otherID := other["agent"].(string)
					if other["dir"] == dir && other["installed"].(map[string]string)[name] == "linked" && !slices.Contains(agents, otherID) {
						held = true
						break
					}
				}
				if !held {
					continue
				}
				owner := "another agent"
				for _, other := range table {
					if other.Dir == dir {
						owner = other.ID
						break
					}
				}
				lines = append(lines, fmt.Sprintf("%s: %s also reads %s, where %s is linked for %s; it stays visible until it is off there too (fluttairbar-cli skills off %s --agent %s)", id, def.Name, dir, name, owner, name, owner))
				break
			}
		}
	}

	return map[string]any{
		"schema_version": SkillsSchema,
		"device":         local.Device,
		"skill":          name,
		"on":             on,
		"agents":         agents,
		"lines":          lines,
	}, nil
}

// AddTarget describes where `skills add` will register (and optionally clone) a collection.
type AddTarget struct {
	Path string
	URL  string
}

var urlBadCharsRe = regexp.MustCompile(`[\s'"]`)
var urlSplitRe = regexp.MustCompile(`[/:]`)

// IsURL reports whether source looks like a git URL.
func IsURL(source string) bool {
	return strings.Contains(source, "://") || strings.HasPrefix(source, "git@")
}

// ResolveAddTarget validates a `skills add` argument and resolves its home-relative folder.
func ResolveAddTarget(local cliutil.Local, source string) (AddTarget, error) {
	if IsURL(source) {
		if urlBadCharsRe.MatchString(source) {
			return AddTarget{}, errors.New("a git URL has no spaces or quotes")
		}
		trimmed := strings.TrimRight(source, "/")
		parts := urlSplitRe.Split(trimmed, -1)
		name := parts[len(parts)-1]
		name = strings.TrimSuffix(name, ".git")
		if !cliutil.PlainName(name) {
			return AddTarget{}, fmt.Errorf("cannot name a folder after %q; clone it yourself and add the folder", source)
		}
		return AddTarget{Path: "~/Documents/github/" + name, URL: source}, nil
	}
	path := local.Tilde(source)
	if !strings.HasPrefix(path, "~/") || strings.Contains(path, "/../") || strings.HasSuffix(path, "/..") {
		return AddTarget{}, errors.New("a collection is a folder under your home, given as ~/PATH, the same on every device")
	}
	return AddTarget{Path: path}, nil
}

// AddQuestion returns the approval prompt for `skills add`.
func AddQuestion(device string, target AddTarget) string {
	if target.URL != "" {
		return fmt.Sprintf("Clone %s into %s on %s?", target.URL, target.Path, device)
	}
	return fmt.Sprintf("Register %s as a skill collection on %s?", target.Path, device)
}

// AddCollection clones (when URL) and registers a skill collection.
func AddCollection(local cliutil.Local, store *SettingsStore, settings *SkillSettings, target AddTarget) (map[string]any, error) {
	var notes []string
	folder := local.Expand(target.Path)
	if target.URL != "" {
		if dirExists(folder) {
			notes = append(notes, "already there: "+target.Path)
		} else {
			if err := os.MkdirAll(filepath.Dir(folder), 0o755); err != nil {
				return nil, err
			}
			cmd := exec.Command("git", "clone", "--quiet", target.URL, folder)
			out, err := cmd.CombinedOutput()
			if err != nil {
				return nil, fmt.Errorf("clone failed:\n%s", strings.TrimSpace(string(out)))
			}
			notes = append(notes, "cloned "+target.Path)
		}
	} else if dirExists(folder) {
		entries, err := os.ReadDir(folder)
		if err != nil {
			return nil, err
		}
		hasSkill := false
		for _, entry := range entries {
			if fileExists(filepath.Join(folder, entry.Name(), "SKILL.md")) {
				hasSkill = true
				break
			}
		}
		if !hasSkill {
			return nil, fmt.Errorf("%s holds no skill (a folder with a SKILL.md inside)", folder)
		}
	} else {
		notes = append(notes, fmt.Sprintf("%s is not on %s (yet)", target.Path, local.Device))
	}

	already := slices.Contains(settings.Collections, target.Path)
	if !already {
		settings.Collections = append(settings.Collections, target.Path)
		if err := store.Write(settings.ToTOML()); err != nil {
			return nil, err
		}
	}
	if already {
		notes = append(notes, target.Path+" was already registered")
	} else {
		where := store.Path()
		if store.FromStdin() {
			where = "the settings"
		}
		notes = append(notes, fmt.Sprintf("%s registered in %s; link its skills with fluttairbar-cli skills install --all", target.Path, where))
	}
	var urlVal any
	if target.URL != "" {
		urlVal = target.URL
	}
	return map[string]any{
		"schema_version": SkillsSchema,
		"device":         local.Device,
		"path":           target.Path,
		"url":            urlVal,
		"registered":     !already,
		"detail":         strings.Join(notes, "; "),
	}, nil
}

// RemoveCollection unregisters a collection without touching its folder or links.
func RemoveCollection(local cliutil.Local, store *SettingsStore, settings *SkillSettings, source string) (map[string]any, error) {
	path := local.Tilde(source)
	idx := slices.Index(settings.Collections, path)
	if idx < 0 {
		have := "none"
		if len(settings.Collections) > 0 {
			have = strings.Join(settings.Collections, ", ")
		}
		return nil, fmt.Errorf("%s is not a registered collection; these are: %s", path, have)
	}
	settings.Collections = slices.Delete(settings.Collections, idx, idx+1)
	if err := store.Write(settings.ToTOML()); err != nil {
		return nil, err
	}
	return map[string]any{
		"schema_version": SkillsSchema,
		"device":         local.Device,
		"path":           path,
		"detail":         path + " unregistered; its folder and the agents' links are untouched",
	}, nil
}

// ---------------------------------------------------------------- text

func padRight(s string, width int) string {
	n := len([]rune(s))
	if n >= width {
		return s
	}
	return s + strings.Repeat(" ", width-n)
}

// TextReport formats a skills report for human reading.
func TextReport(report map[string]any) string {
	device := report["device"]
	if report["status"] != "ok" {
		return fmt.Sprintf("%v: %v - %v", device, report["status"], report["detail"])
	}
	lines := []string{fmt.Sprintf("%v: %v", device, report["detail"])}
	rows := report["skills"].([]map[string]any)
	cols := report["collections"].([]map[string]any)
	for _, col := range cols {
		label := col["state"]
		if label == "ok" {
			label = col["commit"]
		}
		lines = append(lines, fmt.Sprintf("  %s (%v)", col["path"], label))
		for _, skill := range col["skills"].([]map[string]any) {
			var row map[string]any
			for _, r := range rows {
				if r["name"] == skill["name"] && r["collection"] == skill["collection"] {
					row = r
					break
				}
			}
			statesStr := ""
			if row != nil {
				am := row["agents"].(map[string]string)
				um := row["used"].(map[string]int)
				keys := make([]string, 0, len(am))
				for k := range am {
					keys = append(keys, k)
				}
				slices.Sort(keys)
				parts := make([]string, len(keys))
				for i, k := range keys {
					parts[i] = fmt.Sprintf("%s %s (used %d)", k, am[k], um[k])
				}
				statesStr = strings.Join(parts, ", ")
			}
			desc := skill["description"].(string)
			if runes := []rune(desc); len(runes) > 60 {
				desc = string(runes[:60])
			}
			lines = append(lines, fmt.Sprintf("    %s %s %s", padRight(skill["name"].(string), 20), padRight(statesStr, 52), desc))
			for _, prob := range skill["problems"].([]string) {
				lines = append(lines, fmt.Sprintf("    %s ! %s", strings.Repeat(" ", 20), prob))
			}
		}
	}
	var inst []string
	for _, entry := range report["agents"].([]map[string]any) {
		s := entry["instructions"].(string)
		if s != "" {
			inst = append(inst, fmt.Sprintf("%s %s", entry["agent"], s))
		}
	}
	if len(inst) > 0 {
		lines = append(lines, "  instructions (read in every session): "+strings.Join(inst, ", "))
	}
	others := report["others"].([]map[string]any)
	if len(others) > 0 {
		lines = append(lines, "  from elsewhere:")
		for _, other := range others {
			lines = append(lines, fmt.Sprintf("    %s %s %s (used %d)", padRight(other["agent"].(string), 8), padRight(other["name"].(string), 20), other["kind"], other["used"]))
		}
	}
	lines = append(lines, fmt.Sprintf("  via = linked in another folder that agent reads. used = sessions of the last %v days that loaded the skill (from each agent's history on this device, where it keeps one). Off for one agent: fluttairbar-cli skills off NAME --agent ID", report["usage_days"]))
	if len(cols) == 0 {
		lines = append(lines, "  "+missingCollectionsMsg("fluttairbar-cli skills add ~/PATH (or a git URL)"))
	}
	return strings.Join(lines, "\n")
}

// TextPlan formats an install plan for human reading.
func TextPlan(plan *Plan) string {
	unlinked := plan.Unlinked()
	made := len(plan.Steps) - unlinked
	var summary string
	switch {
	case len(plan.Steps) == 0:
		summary = fmt.Sprintf("%s: nothing to link (%d skill(s), %d agent(s))", plan.Device, plan.Skills, plan.Agents)
	case unlinked == 0:
		summary = fmt.Sprintf("%s: %d link(s) to make for %d skill(s) and %d agent(s)", plan.Device, len(plan.Steps), plan.Skills, plan.Agents)
	default:
		summary = fmt.Sprintf("%s: %d link(s) to make, %d retired/off link(s) to remove for %d skill(s) and %d agent(s)", plan.Device, made, unlinked, plan.Skills, plan.Agents)
	}
	lines := []string{summary}
	for _, s := range plan.Steps {
		lines = append(lines, fmt.Sprintf("  %s %s %s -> %s", padRight(s.Action, 7), padRight(s.Agent, 8), padRight(s.Skill, 20), s.Target))
	}
	if len(plan.InPlace) > 0 {
		lines = append(lines, "  already linked: "+strings.Join(plan.InPlace, ", "))
	}
	for _, r := range plan.Refused {
		lines = append(lines, "  not done: "+r)
	}
	return strings.Join(lines, "\n")
}

// TextDone formats the completed result of RunPlan.
func TextDone(done map[string]any) string {
	replaced := done["replaced"].(int)
	unlinked := done["unlinked"].(int)
	made := done["linked"].(int) + replaced
	if made == 0 && unlinked > 0 {
		return fmt.Sprintf("%v: %d retired/off skill link(s) removed", done["device"], unlinked)
	}
	msg := fmt.Sprintf("%v: %d skill link(s) made", done["device"], made)
	if replaced > 0 {
		msg += fmt.Sprintf(", %d folder(s) moved to %s", replaced, RetiredDir)
	}
	if unlinked > 0 {
		msg += fmt.Sprintf(", %d retired/off link(s) removed", unlinked)
	}
	return msg
}
