package harnesses

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// UpdateSource identifies how a harness checks for and installs updates.
type UpdateSource string

const (
	SourceNPM             UpdateSource = "npm"
	SourceGitHubRelease   UpdateSource = "githubRelease"
	SourceOfficialChannel UpdateSource = "officialChannel"
)

// MinimumReleaseAge is the default 14-day release-age gate.
const MinimumReleaseAge = 14 * 24 * time.Hour

// ConfigSpec describes one config file or folder for a harness.
type ConfigSpec struct {
	Label        string
	PathTemplate string
	Sensitive    bool
}

// ReleaseChannel describes an official HTTPS endpoint returning the latest
// version as plain text for an allowlisted channel.
type ReleaseChannel struct {
	URLTemplate          string
	Channels             []string
	SettingsPathTemplate string
	SettingsKey          string
}

// Definition describes one allowlisted AI coding harness.
type Definition struct {
	ID                     string
	DisplayName            string
	Executable             string
	VersionArgs            []string
	UpdateArgs             []string
	UpdateSource           UpdateSource
	Configs                []ConfigSpec
	NPMPackage             string
	NPMPackages            []string
	ReleaseRepository      string
	ReleaseChannel         *ReleaseChannel
	CheckArgs              []string
	Description            string
	SupportsUpdate         bool
	UpdatePackageInPlace   bool
	UpdateWithNPMGlobal    bool
	NPMMinReleaseAgeExempt bool
	DaemonVersionArgs      []string
	StatusOutput           bool
}

// PackageCandidates returns all configured npm package names in priority order.
func (d Definition) PackageCandidates() []string {
	out := make([]string, 0, 1+len(d.NPMPackages))
	if d.NPMPackage != "" {
		out = append(out, d.NPMPackage)
	}
	out = append(out, d.NPMPackages...)
	return out
}

// ConfigFile holds the inspected state of one harness config entry.
type ConfigFile struct {
	Label     string
	Path      string
	Sensitive bool
	Exists    bool
	Summary   *string
}

// Release holds the discovered release metadata for a harness.
type Release struct {
	LatestVersion       string
	Source              UpdateSource
	PublishedAt         *time.Time
	EligibleVersion     string
	EligiblePublishedAt *time.Time
}

var stableVersionRe = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+$`)

// NewestEligible selects the newest stable release (no prerelease tag, not
// newer than latestVersion) published at least minimumAge before now.
func NewestEligible(times map[string]time.Time, latestVersion string, now time.Time, minimumAge time.Duration) (version string, publishedAt time.Time, ok bool) {
	cutoff := now.UTC().Add(-minimumAge)
	for v, pub := range times {
		if !stableVersionRe.MatchString(v) {
			continue
		}
		if CompareVersions(v, latestVersion) > 0 {
			continue
		}
		if pub.UTC().After(cutoff) {
			continue
		}
		if !ok || CompareVersions(v, version) > 0 {
			version = v
			publishedAt = pub
			ok = true
		}
	}
	return version, publishedAt, ok
}

// IsNewerThan reports whether LatestVersion is strictly newer than currentVersion.
func (r Release) IsNewerThan(currentVersion string) bool {
	return CompareVersions(r.LatestVersion, currentVersion) > 0
}

// AgeGateSatisfied reports whether PublishedAt is at least minimumAge before now.
func (r Release) AgeGateSatisfied(now time.Time, minimumAge time.Duration) bool {
	if r.PublishedAt == nil {
		return false
	}
	return !r.PublishedAt.UTC().After(now.UTC().Add(-minimumAge))
}

// AgeLabelAt formats a human-readable release age relative to now.
func (r Release) AgeLabelAt(now time.Time) string {
	if r.PublishedAt == nil {
		return "release age unavailable"
	}
	elapsed := now.UTC().Sub(r.PublishedAt.UTC())
	if elapsed < 0 {
		return "release is dated in the future"
	}
	days := int(elapsed.Hours() / 24)
	if days == 0 {
		return "released today"
	}
	if days == 1 {
		return "released 1 day ago"
	}
	return "released " + strconv.Itoa(days) + " days ago"
}

// Copy describes another installation of the same CLI in npm's global prefix.
type Copy struct {
	Path    string
	Version *string
}

// Status holds the discovered state of one harness on this device.
type Status struct {
	Definition                   Definition
	Configs                      []ConfigFile
	ExecutablePath               string
	AdditionalExecutablePaths    []string
	CurrentVersion               string
	DaemonVersion                string
	Release                      *Release
	CheckError                   string
	Health                       *string
	InstallSource                UpdateSource
	AdditionalExecutableVersions map[string]string
	OtherCopies                  []Copy
	CheckedAt                    time.Time
}

// EffectiveUpdateSource returns the per-install source override if detected.
func (s Status) EffectiveUpdateSource() UpdateSource {
	if s.InstallSource != "" {
		return s.InstallSource
	}
	return s.Definition.UpdateSource
}

// RequiresReleaseAge reports whether updates follow the 14-day release-age gate.
func (s Status) RequiresReleaseAge() bool {
	src := s.EffectiveUpdateSource()
	return src == SourceNPM || src == SourceGitHubRelease
}

// Installed reports whether an executable was found.
func (s Status) Installed() bool {
	return s.ExecutablePath != ""
}

// UpdateAvailable reports whether a newer release exists than CurrentVersion.
func (s Status) UpdateAvailable() bool {
	return s.Installed() && s.CurrentVersion != "" && s.Release != nil && s.Release.IsNewerThan(s.CurrentVersion)
}

// EligibleUpdateAvailable reports whether an age-gate-eligible release is newer.
func (s Status) EligibleUpdateAvailable() bool {
	return s.Installed() &&
		s.CurrentVersion != "" &&
		s.Release != nil &&
		s.Release.EligibleVersion != "" &&
		CompareVersions(s.Release.EligibleVersion, s.CurrentVersion) > 0
}

// UpdateTargetVersion returns the version an update should install, or empty.
func (s Status) UpdateTargetVersion(allowEarlyRelease bool) string {
	if !s.UpdateAvailable() {
		return ""
	}
	if !s.RequiresReleaseAge() {
		return s.Release.LatestVersion
	}
	if s.EligibleUpdateAvailable() {
		return s.Release.EligibleVersion
	}
	if allowEarlyRelease {
		return s.Release.LatestVersion
	}
	return ""
}

// UpdateCandidate reports whether this harness is ready for an update attempt.
func (s Status) UpdateCandidate() bool {
	return s.Definition.SupportsUpdate &&
		s.CheckError == "" &&
		s.UpdateAvailable() &&
		(!s.RequiresReleaseAge() || s.Release.PublishedAt != nil)
}

// DaemonAhead reports whether the companion daemon runs a newer version.
func (s Status) DaemonAhead() bool {
	return s.Installed() &&
		s.CurrentVersion != "" &&
		s.DaemonVersion != "" &&
		CompareVersions(s.DaemonVersion, s.CurrentVersion) > 0
}

// DaemonSyncCandidate reports whether the CLI can be synced up to its daemon.
func (s Status) DaemonSyncCandidate() bool {
	return s.DaemonAhead() &&
		s.Definition.SupportsUpdate &&
		s.Definition.UpdateWithNPMGlobal &&
		s.Definition.NPMPackage != "" &&
		len(s.Definition.DaemonVersionArgs) > 0
}

// HasUpdateAction reports whether update or daemon sync applies.
func (s Status) HasUpdateAction() bool {
	return s.UpdateCandidate() || s.DaemonSyncCandidate()
}

// AgeGateSatisfied reports whether the available update satisfies the 14-day gate.
func (s Status) AgeGateSatisfied(now time.Time) bool {
	if !s.RequiresReleaseAge() {
		return true
	}
	if s.EligibleUpdateAvailable() {
		return true
	}
	if s.Release == nil {
		return false
	}
	ref := now
	if !s.CheckedAt.IsZero() {
		ref = s.CheckedAt
	}
	return s.Release.AgeGateSatisfied(ref, MinimumReleaseAge)
}

// UpdateOutcome classifies the result of one update or daemon sync attempt.
type UpdateOutcome string

const (
	OutcomeUpdated  UpdateOutcome = "updated"
	OutcomeSkipped  UpdateOutcome = "skipped"
	OutcomeUpToDate UpdateOutcome = "upToDate"
	OutcomeFailed   UpdateOutcome = "failed"
)

// UpdateResult holds the outcome of updating or syncing one harness.
type UpdateResult struct {
	Status   Status
	Outcome  UpdateOutcome
	Message  string
	ExitCode *int
}

// UpdateReport summarizes a batch of update results.
type UpdateReport struct {
	Results []UpdateResult
}

func (r UpdateReport) count(outcome UpdateOutcome) int {
	n := 0
	for _, res := range r.Results {
		if res.Outcome == outcome {
			n++
		}
	}
	return n
}

func (r UpdateReport) UpdatedCount() int  { return r.count(OutcomeUpdated) }
func (r UpdateReport) SkippedCount() int  { return r.count(OutcomeSkipped) }
func (r UpdateReport) UpToDateCount() int { return r.count(OutcomeUpToDate) }
func (r UpdateReport) FailedCount() int   { return r.count(OutcomeFailed) }

var semverRe = regexp.MustCompile(`^\s*[v=]?([0-9]+)(?:\.([0-9]+))?(?:\.([0-9]+))?(?:-([0-9A-Za-z.-]+))?`)

type parsedVersion struct {
	core       [3]int
	prerelease string
	hasPre     bool
}

func parseVersion(value string) (parsedVersion, bool) {
	m := semverRe.FindStringSubmatch(value)
	if m == nil {
		return parsedVersion{}, false
	}
	var pv parsedVersion
	pv.core[0], _ = strconv.Atoi(m[1])
	if m[2] != "" {
		pv.core[1], _ = strconv.Atoi(m[2])
	}
	if m[3] != "" {
		pv.core[2], _ = strconv.Atoi(m[3])
	}
	if m[4] != "" {
		pv.prerelease = m[4]
		pv.hasPre = true
	}
	return pv, true
}

// CompareVersions compares two semver-like strings, returning -1, 0, or +1.
func CompareVersions(left, right string) int {
	lv, lok := parseVersion(left)
	rv, rok := parseVersion(right)
	if !lok || !rok {
		return strings.Compare(left, right)
	}
	for i := 0; i < 3; i++ {
		if lv.core[i] < rv.core[i] {
			return -1
		}
		if lv.core[i] > rv.core[i] {
			return 1
		}
	}
	if !lv.hasPre && !rv.hasPre {
		return 0
	}
	if !lv.hasPre {
		return 1
	}
	if !rv.hasPre {
		return -1
	}
	lp := strings.Split(lv.prerelease, ".")
	rp := strings.Split(rv.prerelease, ".")
	n := len(lp)
	if len(rp) < n {
		n = len(rp)
	}
	for i := 0; i < n; i++ {
		ln, lok := parseUint(lp[i])
		rn, rok := parseUint(rp[i])
		switch {
		case lok && rok:
			if ln < rn {
				return -1
			}
			if ln > rn {
				return 1
			}
		case lok:
			return -1
		case rok:
			return 1
		default:
			if cmp := strings.Compare(lp[i], rp[i]); cmp != 0 {
				return cmp
			}
		}
	}
	if len(lp) < len(rp) {
		return -1
	}
	if len(lp) > len(rp) {
		return 1
	}
	return 0
}

func parseUint(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}
