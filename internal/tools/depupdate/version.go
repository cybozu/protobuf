package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// embargo is how long a release must have been public before it is used.
const embargo = 72 * time.Hour

var semverRE = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(\+incompatible)?$`)

// version is a stable semantic version. Prereleases and other build metadata
// than +incompatible are not versions here, so they are never selected.
type version struct {
	major, minor, patch int
}

func parseVersion(s string) (version, bool) {
	m := semverRE.FindStringSubmatch(s)
	if m == nil {
		return version{}, false
	}
	var v version
	var err error
	if v.major, err = strconv.Atoi(m[1]); err != nil {
		return version{}, false
	}
	if v.minor, err = strconv.Atoi(m[2]); err != nil {
		return version{}, false
	}
	if v.patch, err = strconv.Atoi(m[3]); err != nil {
		return version{}, false
	}
	return v, true
}

// pseudoVersionRE matches Go pseudo-versions, which name untagged commits;
// it is the pattern of golang.org/x/mod/module.IsPseudoVersion.
var pseudoVersionRE = regexp.MustCompile(`^v[0-9]+\.(0\.0-|\d+\.\d+-([^+]*\.)?0\.)\d{14}-[A-Za-z0-9]+(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

// modulePrerelease reports whether a module version is a prerelease such as
// v1.2.3-rc.1. A pseudo-version is not: it names a commit, and its time is
// that of the commit.
func modulePrerelease(v string) bool {
	if pseudoVersionRE.MatchString(v) {
		return false
	}
	core, _, _ := strings.Cut(v, "+")
	return strings.Contains(core, "-")
}

func (v version) compare(o version) int {
	switch {
	case v.major != o.major:
		return cmpInt(v.major, o.major)
	case v.minor != o.minor:
		return cmpInt(v.minor, o.minor)
	default:
		return cmpInt(v.patch, o.patch)
	}
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// compareVersions compares two stable versions. It panics on others, so
// callers must parse untrusted input first.
func compareVersions(a, b string) int {
	va, ok := parseVersion(a)
	if !ok {
		panic("not a stable version: " + a)
	}
	vb, ok := parseVersion(b)
	if !ok {
		panic("not a stable version: " + b)
	}
	return va.compare(vb)
}

var goVersionRE = regexp.MustCompile(`^(?:go)?1\.(\d+)(?:\.(\d+))?$`)

// goVersion is a Go release or language version. patch is -1 for a
// language version such as "1.26", which Go orders before "1.26.0".
type goVersion struct {
	minor, patch int
}

func parseGoVersion(s string) (goVersion, bool) {
	m := goVersionRE.FindStringSubmatch(s)
	if m == nil {
		return goVersion{}, false
	}
	minor, err := strconv.Atoi(m[1])
	if err != nil {
		return goVersion{}, false
	}
	patch := -1
	if m[2] != "" {
		if patch, err = strconv.Atoi(m[2]); err != nil {
			return goVersion{}, false
		}
	}
	return goVersion{minor: minor, patch: patch}, true
}

func (v goVersion) compare(o goVersion) int {
	if v.minor != o.minor {
		return cmpInt(v.minor, o.minor)
	}
	return cmpInt(v.patch, o.patch)
}

func (v goVersion) String() string {
	if v.patch < 0 {
		return fmt.Sprintf("1.%d", v.minor)
	}
	return fmt.Sprintf("1.%d.%d", v.minor, v.patch)
}

// evidence records when and where a version was published.
type evidence struct {
	Version   string    `json:"version"`
	Published time.Time `json:"published"`
	// DateOnly means Published is a day, not a moment. The release counts
	// as published at the end of that day.
	DateOnly   bool   `json:"date_only,omitempty"`
	Source     string `json:"source"`
	URL        string `json:"url,omitempty"`
	Draft      bool   `json:"draft,omitempty"`
	Prerelease bool   `json:"prerelease,omitempty"`
}

// Evidence sources. The git and proxy sources are fallbacks whose dates
// the author of the commit or tag controls.
const (
	sourceGitHubRelease = "github-release"
	sourceGitTag        = "git-tag"
	sourceGitCommit     = "git-commit"
	sourceGoProxy       = "go-proxy"
	sourceGoRelease     = "go-release-history"
)

func (e evidence) fallback() bool {
	return e.Source == sourceGitTag || e.Source == sourceGitCommit || e.Source == sourceGoProxy
}

// available is when the release counts as published.
func (e evidence) available() time.Time {
	if e.DateOnly {
		return e.Published.Add(24 * time.Hour)
	}
	return e.Published
}

// check returns nil when the release may be used at now.
func (e evidence) check(now time.Time) error {
	switch {
	case e.Draft:
		return fmt.Errorf("%s is a draft", e.Version)
	case e.Prerelease:
		return fmt.Errorf("%s is a prerelease", e.Version)
	case e.Published.IsZero():
		return fmt.Errorf("%s has no publication time", e.Version)
	case e.available().After(now):
		if e.Published.After(now) {
			return fmt.Errorf("%s has a publication time in the future: %s", e.Version, e.Published.Format(time.RFC3339))
		}
		return fmt.Errorf("%s is not published yet: %s", e.Version, e.available().Format(time.RFC3339))
	case now.Sub(e.available()) < embargo:
		return fmt.Errorf("%s was published %s, less than 72 hours ago", e.Version, e.available().Format(time.RFC3339))
	}
	return nil
}
