package harnesses

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const userAgent = "fluttAIrbar/1.0"

// CommandResult is the outcome of running an external command.
type CommandResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

func (r CommandResult) Succeeded() bool { return r.ExitCode == 0 }

// CommandRunner abstracts subprocess execution for testing.
type CommandRunner interface {
	Run(executable string, args []string, timeout time.Duration, extraEnv map[string]string) CommandResult
}

// LocalCommandRunner executes commands on the local machine with per-user PATH roots.
type LocalCommandRunner struct{}

func (LocalCommandRunner) Run(executable string, args []string, timeout time.Duration, extraEnv map[string]string) CommandResult {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Env = buildChildEnv(extraEnv)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return CommandResult{ExitCode: -2, Stdout: stdout.String(), Stderr: stderr.String()}
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return CommandResult{ExitCode: exitErr.ExitCode(), Stdout: stdout.String(), Stderr: stderr.String()}
		}
		return CommandResult{ExitCode: -1, Stdout: stdout.String(), Stderr: err.Error()}
	}
	return CommandResult{ExitCode: 0, Stdout: stdout.String(), Stderr: stderr.String()}
}

func buildChildEnv(extra map[string]string) []string {
	envMap := map[string]string{}
	for _, entry := range os.Environ() {
		if k, v, ok := strings.Cut(entry, "="); ok {
			envMap[k] = v
		}
	}
	if home := envMap["HOME"]; home != "" && (runtime.GOOS == "linux" || runtime.GOOS == "darwin") {
		var entries []string
		seen := map[string]bool{}
		addDir := func(dir string) {
			if info, err := os.Stat(dir); err == nil && info.IsDir() && !seen[dir] {
				seen[dir] = true
				entries = append(entries, dir)
			}
		}
		addVersionedBins := func(root string) {
			dirEntries, err := os.ReadDir(root)
			if err != nil {
				return
			}
			var children []string
			for _, e := range dirEntries {
				if e.IsDir() {
					children = append(children, filepath.Join(root, e.Name()))
				}
			}
			sort.Sort(sort.Reverse(sort.StringSlice(children)))
			for _, child := range children {
				addDir(filepath.Join(child, "bin"))
			}
		}

		addDir(filepath.Join(home, ".local", "bin"))
		addDir(filepath.Join(home, ".bun", "bin"))
		addDir(filepath.Join(home, ".volta", "bin"))
		addDir(filepath.Join(home, ".asdf", "shims"))
		addDir(filepath.Join(home, ".local", "share", "mise", "shims"))
		addDir(filepath.Join(home, ".local", "share", "mise", "bin"))
		addDir(filepath.Join(home, ".nvm", "current", "bin"))
		addVersionedBins(filepath.Join(home, ".local", "share", "mise", "installs", "node"))
		addVersionedBins(filepath.Join(home, ".nvm", "versions", "node"))

		if cur := envMap["PATH"]; cur != "" {
			for _, part := range strings.Split(cur, ":") {
				if part != "" && !seen[part] {
					seen[part] = true
					entries = append(entries, part)
				}
			}
		}
		envMap["PATH"] = strings.Join(entries, ":")
	}
	for k, v := range extra {
		envMap[k] = v
	}
	out := make([]string, 0, len(envMap))
	for k, v := range envMap {
		out = append(out, k+"="+v)
	}
	return out
}

type npmInstallation struct {
	executable string
	prefix     string
}

type releaseLookup struct {
	release *Release
	errMsg  string
}

// Manager discovers, inspects, updates, and daemon-syncs harnesses.
type Manager struct {
	Runner        CommandRunner
	Client        *http.Client
	Env           Environment
	Definitions   []Definition
	Now           func() time.Time
	GitHubBaseURL string
}

func newDefaultManager(definitions []Definition) *Manager {
	if definitions == nil {
		definitions = Catalog()
	}
	return &Manager{
		Runner:        LocalCommandRunner{},
		Client:        &http.Client{},
		Env:           SystemEnvironment(),
		Definitions:   definitions,
		Now:           time.Now,
		GitHubBaseURL: "https://api.github.com",
	}
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) runner() CommandRunner {
	if m.Runner != nil {
		return m.Runner
	}
	return LocalCommandRunner{}
}

func (m *Manager) client() *http.Client {
	if m.Client != nil {
		return m.Client
	}
	return &http.Client{}
}

// Discover inspects all configured definitions concurrently.
func (m *Manager) Discover(excluded map[string]bool) []Status {
	var defs []Definition
	for _, d := range m.Definitions {
		if !excluded[d.ID] {
			defs = append(defs, d)
		}
	}
	statuses := make([]Status, len(defs))
	var wg sync.WaitGroup
	for i, def := range defs {
		wg.Add(1)
		go func(idx int, d Definition) {
			defer wg.Done()
			statuses[idx] = m.inspectDefinition(d)
		}(i, def)
	}
	wg.Wait()

	priority := func(s Status) int {
		switch {
		case s.UpdateCandidate():
			return 0
		case s.UpdateAvailable():
			return 1
		case s.Installed():
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(statuses, func(i, j int) bool {
		pi, pj := priority(statuses[i]), priority(statuses[j])
		if pi != pj {
			return pi < pj
		}
		return statuses[i].Definition.DisplayName < statuses[j].Definition.DisplayName
	})
	return statuses
}

// UpdateAll updates or daemon-syncs every actionable harness in statuses.
func (m *Manager) UpdateAll(statuses []Status, allowEarlyRelease, includeStatusOnly bool) UpdateReport {
	results := make([]UpdateResult, 0)
	for _, s := range statuses {
		if !s.HasUpdateAction() && !(includeStatusOnly && s.Definition.StatusOutput) {
			continue
		}
		var res UpdateResult
		if s.UpdateCandidate() || !s.Definition.SupportsUpdate {
			res = m.Update(s, allowEarlyRelease)
		} else {
			res = m.SyncToDaemon(s)
		}
		results = append(results, res)
	}
	return UpdateReport{Results: results}
}

// Update installs the eligible update for one harness and verifies the version.
func (m *Manager) Update(status Status, allowEarlyRelease bool) UpdateResult {
	if !status.Installed() {
		return UpdateResult{Status: status, Outcome: OutcomeSkipped, Message: "Not installed"}
	}
	if !status.Definition.SupportsUpdate {
		return UpdateResult{Status: status, Outcome: OutcomeSkipped, Message: "Skipped: no safe updater is configured"}
	}
	if len(status.Definition.CheckArgs) > 0 && status.CheckError != "" {
		return UpdateResult{Status: status, Outcome: OutcomeSkipped, Message: "Skipped: update check failed"}
	}
	if status.Release == nil || status.CurrentVersion == "" {
		return UpdateResult{Status: status, Outcome: OutcomeSkipped, Message: "Skipped: update availability could not be verified"}
	}
	if !status.UpdateAvailable() {
		return UpdateResult{Status: status, Outcome: OutcomeUpToDate, Message: "Already up to date"}
	}
	if status.RequiresReleaseAge() && status.Release.PublishedAt == nil {
		return UpdateResult{Status: status, Outcome: OutcomeSkipped, Message: "Skipped: release age could not be verified"}
	}

	targetVersion := status.UpdateTargetVersion(allowEarlyRelease)
	if targetVersion == "" {
		return UpdateResult{
			Status:  status,
			Outcome: OutcomeSkipped,
			Message: fmt.Sprintf(
				"Skipped: no release newer than %s has passed the 14-day age gate (latest %s, %s)",
				status.CurrentVersion, status.Release.LatestVersion, status.Release.AgeLabelAt(m.now()),
			),
		}
	}

	executable := status.ExecutablePath
	executables := []string{executable}
	for _, path := range status.AdditionalExecutablePaths {
		ver := status.AdditionalExecutableVersions[path]
		if ver == "" || CompareVersions(ver, targetVersion) < 0 {
			executables = append(executables, path)
		}
	}

	pinnedTargetRequired := status.RequiresReleaseAge() && !allowEarlyRelease && targetVersion != status.Release.LatestVersion
	if pinnedTargetRequired {
		for _, path := range executables {
			if !m.canPinUpdate(status, path) {
				return UpdateResult{
					Status:  status,
					Outcome: OutcomeSkipped,
					Message: fmt.Sprintf(
						"Skipped: cannot pin %s to eligible version %s (latest %s has not passed the 14-day age gate)",
						status.Definition.DisplayName, targetVersion, status.Release.LatestVersion,
					),
				}
			}
		}
	}

	priorPrimary := m.findExecutable(status.Definition.Executable)
	priorPrimaryVersion := ""
	if pinnedTargetRequired && priorPrimary != "" && !slices.Contains(executables, priorPrimary) {
		priorCheck := m.runner().Run(priorPrimary, status.Definition.VersionArgs, 10*time.Second, nil)
		if priorCheck.Succeeded() {
			priorPrimaryVersion = versionFrom(priorCheck.Stdout, false)
		}
	}

	var result CommandResult
	for _, path := range executables {
		result = m.runUpdate(status, path, targetVersion)
		if !result.Succeeded() {
			break
		}
		verification := m.runner().Run(path, status.Definition.VersionArgs, 10*time.Second, nil)
		ver := ""
		if verification.Succeeded() {
			ver = versionFrom(verification.Stdout, false)
		}
		mismatch := ver == "" || (pinnedTargetRequired && CompareVersions(ver, targetVersion) != 0) || (!pinnedTargetRequired && CompareVersions(ver, targetVersion) < 0)
		if mismatch {
			shown := ver
			if shown == "" {
				shown = "an unknown version"
			}
			code := result.ExitCode
			return UpdateResult{
				Status:   status,
				Outcome:  OutcomeFailed,
				Message:  fmt.Sprintf("Update command finished, but %s still reports %s (expected %s)", path, shown, targetVersion),
				ExitCode: &code,
			}
		}
	}

	if result.Succeeded() {
		verifyExec := m.findExecutable(status.Definition.Executable)
		if verifyExec == "" {
			verifyExec = executable
		}
		verification := m.runner().Run(verifyExec, status.Definition.VersionArgs, 10*time.Second, nil)
		verifiedVer := ""
		if verification.Succeeded() {
			verifiedVer = versionFrom(verification.Stdout, false)
		}
		untouchedNewerPrimary := pinnedTargetRequired &&
			!slices.Contains(executables, verifyExec) &&
			verifyExec == priorPrimary &&
			priorPrimaryVersion != "" &&
			verifiedVer == priorPrimaryVersion &&
			CompareVersions(priorPrimaryVersion, targetVersion) > 0
		mismatch := !untouchedNewerPrimary && (verifiedVer == "" ||
			(pinnedTargetRequired && CompareVersions(verifiedVer, targetVersion) != 0) ||
			(!pinnedTargetRequired && CompareVersions(verifiedVer, targetVersion) < 0))
		if mismatch {
			var detail string
			switch {
			case !verification.Succeeded():
				detail = commandFailure(verification, "version verification")
			case verifiedVer == "":
				detail = "the installed version could not be verified"
			default:
				detail = fmt.Sprintf("it still reports %s (expected %s)", verifiedVer, targetVersion)
			}
			code := result.ExitCode
			return UpdateResult{
				Status:   status,
				Outcome:  OutcomeFailed,
				Message:  "Update command finished, but " + detail,
				ExitCode: &code,
			}
		}
		reported := verifiedVer
		if untouchedNewerPrimary {
			reported = targetVersion
		}
		code := result.ExitCode
		return UpdateResult{
			Status:   status,
			Outcome:  OutcomeUpdated,
			Message:  "Updated to " + reported,
			ExitCode: &code,
		}
	}

	code := result.ExitCode
	return UpdateResult{
		Status:   status,
		Outcome:  OutcomeFailed,
		Message:  commandFailure(result, ""),
		ExitCode: &code,
	}
}

// SyncToDaemon brings every npm installation of a harness on PATH up to the
// exact version its background daemon already runs.
func (m *Manager) SyncToDaemon(status Status) UpdateResult {
	def := status.Definition
	if !status.Installed() || len(def.DaemonVersionArgs) == 0 || !def.UpdateWithNPMGlobal || def.NPMPackage == "" {
		return UpdateResult{Status: status, Outcome: OutcomeSkipped, Message: "Skipped: daemon sync is not configured for this harness"}
	}
	if status.DaemonVersion == "" {
		return UpdateResult{Status: status, Outcome: OutcomeSkipped, Message: "Skipped: background daemon version unavailable"}
	}
	if status.CurrentVersion == "" {
		return UpdateResult{Status: status, Outcome: OutcomeSkipped, Message: "Skipped: installed version could not be verified"}
	}

	cmp := CompareVersions(status.DaemonVersion, status.CurrentVersion)
	if cmp == 0 {
		return UpdateResult{
			Status:  status,
			Outcome: OutcomeUpToDate,
			Message: fmt.Sprintf("Already matches the background daemon (%s)", status.DaemonVersion),
		}
	}
	if cmp < 0 {
		return UpdateResult{
			Status:  status,
			Outcome: OutcomeSkipped,
			Message: fmt.Sprintf("Skipped: background daemon %s is older than the CLI; its scheduled updater will catch up", status.DaemonVersion),
		}
	}

	candidates := []string{status.ExecutablePath}
	seen := map[string]bool{resolvedPath(status.ExecutablePath): true}
	locator, args := whichAllArgs(def.Executable, m.Env.IsWindows)
	pathsRes := m.runner().Run(locator, args, 10*time.Second, nil)
	if pathsRes.Succeeded() {
		for _, line := range strings.Split(cleanANSI(pathsRes.Stdout), "\n") {
			p := strings.TrimSpace(line)
			if p == "" {
				continue
			}
			rp := resolvedPath(p)
			if seen[rp] || npmInstallationFor(p, m.Env.IsWindows) == nil {
				continue
			}
			seen[rp] = true
			candidates = append(candidates, p)
		}
	}

	var outdated []string
	for _, p := range candidates {
		res := m.runner().Run(p, def.VersionArgs, 10*time.Second, nil)
		ver := ""
		if res.Succeeded() {
			ver = versionFrom(res.Stdout, false)
		}
		if ver == "" || CompareVersions(ver, status.DaemonVersion) < 0 {
			outdated = append(outdated, p)
		}
	}
	if len(outdated) == 0 {
		return UpdateResult{
			Status:  status,
			Outcome: OutcomeUpToDate,
			Message: fmt.Sprintf("Already matches the background daemon (%s)", status.DaemonVersion),
		}
	}

	for _, p := range outdated {
		res := m.runNPMGlobalInstall(def, p, status.DaemonVersion)
		if !res.Succeeded() {
			code := res.ExitCode
			return UpdateResult{
				Status:   status,
				Outcome:  OutcomeFailed,
				Message:  commandFailure(res, "Daemon sync"),
				ExitCode: &code,
			}
		}
	}
	for _, p := range outdated {
		verification := m.runner().Run(p, def.VersionArgs, 10*time.Second, nil)
		ver := ""
		if verification.Succeeded() {
			ver = versionFrom(verification.Stdout, false)
		}
		if ver == "" || CompareVersions(ver, status.DaemonVersion) < 0 {
			var detail string
			if !verification.Succeeded() {
				detail = commandFailure(verification, "version verification")
			} else {
				detail = fmt.Sprintf("it still reports %s (expected %s)", ver, status.DaemonVersion)
			}
			return UpdateResult{Status: status, Outcome: OutcomeFailed, Message: "Sync command finished, but " + detail}
		}
	}
	zero := 0
	return UpdateResult{
		Status:   status,
		Outcome:  OutcomeUpdated,
		Message:  "Synced to background daemon " + status.DaemonVersion,
		ExitCode: &zero,
	}
}

func (m *Manager) canPinUpdate(status Status, executable string) bool {
	def := status.Definition
	if status.EffectiveUpdateSource() != SourceNPM || def.NPMPackage == "" {
		return false
	}
	if def.UpdateWithNPMGlobal {
		return true
	}
	if def.UpdatePackageInPlace && npmPrefixFor(executable) != "" {
		return true
	}
	return false
}

func (m *Manager) runUpdate(status Status, executable, targetVersion string) CommandResult {
	def := status.Definition
	if def.UpdateWithNPMGlobal && status.EffectiveUpdateSource() == SourceNPM && def.NPMPackage != "" {
		return m.runNPMGlobalInstall(def, executable, targetVersion)
	}
	if def.UpdatePackageInPlace && status.EffectiveUpdateSource() == SourceNPM && def.NPMPackage != "" {
		if prefix := npmPrefixFor(executable); prefix != "" {
			args := []string{"install", "--prefix", prefix, "--no-save", "--no-package-lock"}
			var extraEnv map[string]string
			if def.NPMMinReleaseAgeExempt {
				excl := releaseAgeExclusions(def.NPMPackage)
				args = append(args, "--min-release-age-exclude", excl)
				extraEnv = map[string]string{"npm_config_min_release_age_exclude": excl}
			}
			args = append(args, def.NPMPackage+"@"+targetVersion)
			return m.runner().Run("npm", args, 5*time.Minute, extraEnv)
		}
	}
	return m.runner().Run(executable, def.UpdateArgs, 5*time.Minute, nil)
}

func (m *Manager) runNPMGlobalInstall(def Definition, executable, targetVersion string) CommandResult {
	pkg := def.NPMPackage
	inst := npmInstallationFor(executable, m.Env.IsWindows)
	args := []string{"install", "--global"}
	if inst != nil {
		args = append(args, "--prefix", inst.prefix)
	}
	var extraEnv map[string]string
	if def.NPMMinReleaseAgeExempt {
		excl := releaseAgeExclusions(pkg)
		args = append(args, "--min-release-age-exclude", excl)
		extraEnv = map[string]string{"npm_config_min_release_age_exclude": excl}
	}
	args = append(args, pkg+"@"+targetVersion)
	npmBin := "npm"
	if inst != nil {
		npmBin = inst.executable
	}
	return m.runner().Run(npmBin, args, 5*time.Minute, extraEnv)
}

func releaseAgeExclusions(pkg string) string {
	switch pkg {
	case "@openai/codex":
		return "@openai/codex,@openai/codex-*"
	case "opencode-ai":
		return "opencode-ai,opencode-*"
	case "@anthropic-ai/claude-code":
		return "@anthropic-ai/claude-code,@anthropic-ai/claude-code-*"
	default:
		return pkg
	}
}

func (m *Manager) inspectDefinition(def Definition) Status {
	executablePath := m.findExecutable(def.Executable)
	configs := InspectConfigs(def, m.Env)
	if executablePath == "" {
		return Status{Definition: def, Configs: configs, OtherCopies: []Copy{}}
	}

	versionResult := m.runner().Run(executablePath, def.VersionArgs, 10*time.Second, nil)
	var health *string
	if def.StatusOutput {
		if fl := firstLine(versionResult.Stdout); fl != "" {
			r := redact(fl)
			health = &r
		}
	}
	currentVersion := versionFrom(versionResult.Stdout, def.StatusOutput)
	originalExecutable := executablePath
	originalVersion := currentVersion
	checkError := ""
	if !versionResult.Succeeded() || currentVersion == "" {
		checkError = commandFailure(versionResult, "Version check")
	}

	daemonVersion := ""
	if len(def.DaemonVersionArgs) > 0 {
		daemonResult := m.runner().Run(executablePath, def.DaemonVersionArgs, 15*time.Second, nil)
		if payload, ok := decodeJSON(daemonResult.Stdout).(map[string]any); ok {
			if s, ok := payload["managedCodexVersion"].(string); ok && s != "" {
				daemonVersion = s
			} else if s, ok := payload["appServerVersion"].(string); ok && s != "" {
				daemonVersion = s
			}
		}
	}

	var installSource UpdateSource
	if def.UpdateSource == SourceOfficialChannel && def.NPMPackage != "" && npmPrefixFor(executablePath) != "" {
		installSource = SourceNPM
	}
	effectiveSource := def.UpdateSource
	if installSource != "" {
		effectiveSource = installSource
	}

	var lookup releaseLookup
	switch {
	case effectiveSource == SourceNPM:
		lookup = m.lookupNPMRelease(def, executablePath)
	case effectiveSource == SourceGitHubRelease:
		lookup = m.lookupGitHubRelease(def)
	case def.ReleaseChannel != nil:
		lookup = m.lookupChannelRelease(*def.ReleaseChannel)
	case len(def.CheckArgs) > 0:
		checkRes := m.runner().Run(executablePath, def.CheckArgs, 10*time.Second, nil)
		lookup = parseOfficialCheck(checkRes.Stdout)
		if !checkRes.Succeeded() && lookup.errMsg == "" {
			checkError = commandFailure(checkRes, "Update check")
		}
	}

	var additionalPaths []string
	additionalVersions := map[string]string{}
	if def.UpdateWithNPMGlobal && effectiveSource == SourceNPM && lookup.release != nil && currentVersion != "" && versionResult.Succeeded() {
		locator, args := whichAllArgs(def.Executable, m.Env.IsWindows)
		pathsRes := m.runner().Run(locator, args, 10*time.Second, nil)
		seen := map[string]bool{resolvedPath(executablePath): true}
		var outdated []string
		if lookup.release.IsNewerThan(currentVersion) {
			outdated = append(outdated, executablePath)
		}
		if pathsRes.Succeeded() {
			for _, line := range strings.Split(cleanANSI(pathsRes.Stdout), "\n") {
				p := strings.TrimSpace(line)
				if p == "" {
					continue
				}
				rp := resolvedPath(p)
				if seen[rp] || npmInstallationFor(p, m.Env.IsWindows) == nil {
					continue
				}
				seen[rp] = true
				res := m.runner().Run(p, def.VersionArgs, 10*time.Second, nil)
				ver := ""
				if res.Succeeded() {
					ver = versionFrom(res.Stdout, false)
				}
				if ver == "" || !lookup.release.IsNewerThan(ver) {
					continue
				}
				outdated = append(outdated, p)
				additionalVersions[p] = ver
				if CompareVersions(ver, currentVersion) < 0 {
					currentVersion = ver
					executablePath = p
				}
			}
		}
		for _, p := range outdated {
			if p != executablePath {
				additionalPaths = append(additionalPaths, p)
			}
		}
		if executablePath != originalExecutable && slices.Contains(outdated, originalExecutable) {
			additionalVersions[originalExecutable] = originalVersion
		}
	}

	otherCopies := []Copy{}
	if effectiveSource == SourceNPM {
		otherCopies = m.otherNPMPrefixCopies(def, originalExecutable)
	}
	if checkError == "" {
		checkError = lookup.errMsg
	}

	return Status{
		Definition:                   def,
		Configs:                      configs,
		ExecutablePath:               executablePath,
		AdditionalExecutablePaths:    additionalPaths,
		CurrentVersion:               currentVersion,
		DaemonVersion:                daemonVersion,
		Release:                      lookup.release,
		CheckError:                   checkError,
		Health:                       health,
		InstallSource:                installSource,
		AdditionalExecutableVersions: additionalVersions,
		OtherCopies:                  otherCopies,
		CheckedAt:                    m.now(),
	}
}

func (m *Manager) otherNPMPrefixCopies(def Definition, runningExecutable string) []Copy {
	if len(def.PackageCandidates()) == 0 {
		return []Copy{}
	}
	prefixRes := m.runner().Run("npm", []string{"config", "get", "prefix"}, 10*time.Second, nil)
	if !prefixRes.Succeeded() {
		return []Copy{}
	}
	prefix := firstLine(prefixRes.Stdout)
	if prefix == "" || !filepath.IsAbs(prefix) {
		return []Copy{}
	}
	candidate := filepath.Join(prefix, "bin", def.Executable)
	if m.Env.IsWindows {
		candidate = filepath.Join(prefix, def.Executable+".cmd")
	}
	if info, err := os.Stat(candidate); err != nil || info.IsDir() {
		return []Copy{}
	}
	if resolvedPath(candidate) == resolvedPath(runningExecutable) {
		return []Copy{}
	}
	verRes := m.runner().Run(candidate, def.VersionArgs, 10*time.Second, nil)
	var ver *string
	if verRes.Succeeded() {
		if v := versionFrom(verRes.Stdout, false); v != "" {
			ver = &v
		}
	}
	return []Copy{{Path: candidate, Version: ver}}
}

func (m *Manager) findExecutable(executable string) string {
	locator := "which"
	if m.Env.IsWindows {
		locator = "where.exe"
	}
	res := m.runner().Run(locator, []string{executable}, 10*time.Second, nil)
	if res.Succeeded() {
		if p := firstLine(res.Stdout); p != "" {
			return p
		}
	}
	fallback := filepath.Join(m.Env.Home, ".local", "bin", executable)
	if info, err := os.Stat(fallback); err == nil && !info.IsDir() {
		return fallback
	}
	if m.Env.IsWindows {
		winFallback := fallback + ".exe"
		if info, err := os.Stat(winFallback); err == nil && !info.IsDir() {
			return winFallback
		}
	}
	return ""
}

func (m *Manager) lookupNPMRelease(def Definition, executablePath string) releaseLookup {
	pkgs := def.PackageCandidates()
	if len(pkgs) == 0 {
		return releaseLookup{errMsg: "npm package is not configured"}
	}
	npmBin := "npm"
	if executablePath != "" {
		if inst := npmInstallationFor(executablePath, m.Env.IsWindows); inst != nil {
			npmBin = inst.executable
		}
	}
	var lastLookup *releaseLookup
	for _, pkg := range pkgs {
		res := m.runner().Run(npmBin, []string{"view", pkg, "version", "time", "--json"}, 20*time.Second, nil)
		if !res.Succeeded() {
			l := releaseLookup{errMsg: commandFailure(res, "npm check")}
			lastLookup = &l
			continue
		}
		payload, ok := decodeJSON(res.Stdout).(map[string]any)
		if !ok {
			l := releaseLookup{errMsg: "npm returned invalid release metadata"}
			lastLookup = &l
			continue
		}
		version, _ := payload["version"].(string)
		if version == "" {
			l := releaseLookup{errMsg: "npm returned no latest version"}
			lastLookup = &l
			continue
		}
		var publishedAt *time.Time
		versionTimes := map[string]time.Time{}
		if times, ok := payload["time"].(map[string]any); ok {
			for k, v := range times {
				if s, ok := v.(string); ok {
					if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
						versionTimes[k] = t
						if k == version {
							tc := t
							publishedAt = &tc
						}
					}
				}
			}
		}
		var eligibleVer string
		var eligiblePub *time.Time
		if ev, ep, ok := NewestEligible(versionTimes, version, m.now(), MinimumReleaseAge); ok {
			eligibleVer = ev
			epc := ep
			eligiblePub = &epc
		}
		return releaseLookup{
			release: &Release{
				LatestVersion:       version,
				PublishedAt:         publishedAt,
				Source:              SourceNPM,
				EligibleVersion:     eligibleVer,
				EligiblePublishedAt: eligiblePub,
			},
		}
	}
	if lastLookup != nil {
		return *lastLookup
	}
	return releaseLookup{errMsg: "npm release check failed"}
}

func (m *Manager) lookupGitHubRelease(def Definition) releaseLookup {
	if def.ReleaseRepository == "" {
		return releaseLookup{errMsg: "release repository is not configured"}
	}
	base := m.GitHubBaseURL
	if base == "" {
		base = "https://api.github.com"
	}
	url := strings.TrimRight(base, "/") + "/repos/" + def.ReleaseRepository + "/releases/latest"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return releaseLookup{errMsg: "GitHub release check unavailable"}
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := m.client().Do(req)
	if err != nil {
		return releaseLookup{errMsg: "GitHub release check unavailable"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return releaseLookup{errMsg: fmt.Sprintf("GitHub release check failed (%d)", resp.StatusCode)}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	payload, ok := decodeJSON(string(body)).(map[string]any)
	if !ok {
		return releaseLookup{errMsg: "GitHub returned invalid release metadata"}
	}
	version, _ := payload["tag_name"].(string)
	if version == "" {
		return releaseLookup{errMsg: "GitHub returned no latest release version"}
	}
	var publishedAt *time.Time
	if s, ok := payload["published_at"].(string); ok {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			tc := t
			publishedAt = &tc
		}
	}
	prerelease, _ := payload["prerelease"].(bool)
	var eligibleVer string
	var eligiblePub *time.Time
	if publishedAt != nil && !prerelease && !publishedAt.UTC().After(m.now().UTC().Add(-MinimumReleaseAge)) {
		eligibleVer = version
		eligiblePub = publishedAt
	}
	return releaseLookup{
		release: &Release{
			LatestVersion:       version,
			PublishedAt:         publishedAt,
			Source:              SourceGitHubRelease,
			EligibleVersion:     eligibleVer,
			EligiblePublishedAt: eligiblePub,
		},
	}
}

var channelVersionRe = regexp.MustCompile(`^v?[0-9]+\.[0-9]+`)

func (m *Manager) lookupChannelRelease(channel ReleaseChannel) releaseLookup {
	name := m.selectedChannel(channel)
	url := strings.ReplaceAll(channel.URLTemplate, "{channel}", name)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return releaseLookup{errMsg: "Official channel check unavailable"}
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := m.client().Do(req)
	if err != nil {
		return releaseLookup{errMsg: "Official channel check unavailable"}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return releaseLookup{errMsg: fmt.Sprintf("Official channel check failed (%d)", resp.StatusCode)}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	version := firstLine(string(body))
	if version == "" || !channelVersionRe.MatchString(version) {
		return releaseLookup{errMsg: "Official channel returned no version"}
	}
	return releaseLookup{
		release: &Release{
			LatestVersion: version,
			Source:        SourceOfficialChannel,
		},
	}
}

func (m *Manager) selectedChannel(channel ReleaseChannel) string {
	fallback := channel.Channels[0]
	if channel.SettingsPathTemplate == "" || channel.SettingsKey == "" {
		return fallback
	}
	path, ok := m.Env.Resolve(channel.SettingsPathTemplate)
	if !ok {
		return fallback
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fallback
	}
	payload, ok := decodeJSON(string(raw)).(map[string]any)
	if !ok {
		return fallback
	}
	val, ok := payload[channel.SettingsKey].(string)
	if !ok || !slices.Contains(channel.Channels, val) {
		return fallback
	}
	return val
}

func parseOfficialCheck(output string) releaseLookup {
	payload, ok := decodeJSON(output).(map[string]any)
	if !ok {
		return releaseLookup{errMsg: "update check returned invalid metadata"}
	}
	var latest string
	if s, ok := payload["latestVersion"].(string); ok && s != "" {
		latest = s
	} else if data, ok := payload["data"].(map[string]any); ok {
		if s, ok := data["latestVersion"].(string); ok && s != "" {
			latest = s
		} else if rel, ok := data["release"].(map[string]any); ok {
			if s, ok := rel["latestVersion"].(string); ok && s != "" {
				latest = s
			}
		}
	}
	if latest == "" {
		return releaseLookup{errMsg: "update check returned no latest version"}
	}
	return releaseLookup{
		release: &Release{
			LatestVersion: latest,
			Source:        SourceOfficialChannel,
		},
	}
}

func npmInstallationFor(executable string, isWindows bool) *npmInstallation {
	resolved := resolvedPath(executable)
	npmName := "npm"
	if isWindows {
		npmName = "npm.cmd"
	}
	candidates := []string{executable}
	if resolved != executable {
		candidates = append(candidates, resolved)
	}
	for _, cand := range candidates {
		sibling := filepath.Join(filepath.Dir(cand), npmName)
		if info, err := os.Stat(sibling); err == nil && !info.IsDir() {
			prefix := filepath.Dir(filepath.Dir(sibling))
			return &npmInstallation{executable: sibling, prefix: prefix}
		}
		dir := filepath.Dir(cand)
		for {
			if filepath.Base(dir) == "node_modules" {
				nmParent := filepath.Dir(dir)
				prefix := nmParent
				if filepath.Base(nmParent) == "lib" {
					prefix = filepath.Dir(nmParent)
				}
				npmCand := filepath.Join(prefix, "bin", npmName)
				if info, err := os.Stat(npmCand); err == nil && !info.IsDir() {
					return &npmInstallation{executable: npmCand, prefix: prefix}
				}
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return nil
}

func npmPrefixFor(executable string) string {
	dir := filepath.Dir(resolvedPath(executable))
	for {
		if filepath.Base(dir) == "node_modules" {
			return filepath.Dir(dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func resolvedPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func whichAllArgs(executable string, isWindows bool) (string, []string) {
	if isWindows {
		return "where.exe", []string{executable}
	}
	return "which", []string{"-a", executable}
}

func decodeJSON(output string) any {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err == nil {
		return v
	}
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start < 0 || end <= start {
		return nil
	}
	if err := json.Unmarshal([]byte(trimmed[start:end+1]), &v); err == nil {
		return v
	}
	return nil
}

var (
	ansiRe    = regexp.MustCompile(`\x1B\[[0-?]*[ -/]*[@-~]`)
	versionRe = regexp.MustCompile(`v?([0-9]+\.[0-9]+\.[0-9]+(?:[-+][0-9A-Za-z.-]+)?)`)
	redactRe  = regexp.MustCompile(`(?i)(token|api[_-]?key|secret|password|authorization)(\s*[:=]\s*)\S+`)
)

func cleanANSI(value string) string {
	return ansiRe.ReplaceAllString(value, "")
}

func firstLine(output string) string {
	for _, line := range strings.Split(cleanANSI(output), "\n") {
		if v := strings.TrimSpace(line); v != "" {
			return v
		}
	}
	return ""
}

func versionFrom(output string, requireVersion bool) string {
	cleaned := cleanANSI(output)
	if m := versionRe.FindStringSubmatch(cleaned); m != nil {
		return m[1]
	}
	if requireVersion {
		return ""
	}
	return firstLine(cleaned)
}

func commandFailure(res CommandResult, prefix string) string {
	detail := firstLine(res.Stderr)
	if detail == "" {
		detail = firstLine(res.Stdout)
	}
	label := "Command failed"
	if prefix != "" {
		label = prefix + " failed"
	}
	if res.ExitCode == -2 {
		return label + ": timed out"
	}
	if detail == "" {
		return fmt.Sprintf("%s (exit %d)", label, res.ExitCode)
	}
	return label + ": " + redact(detail)
}

func redact(value string) string {
	out := redactRe.ReplaceAllString(value, "${1}${2}[redacted]")
	if len(out) > 240 {
		return out[:240]
	}
	return out
}
