package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// goRelease is a Go release from the official release history.
type goRelease struct {
	version goVersion
	date    time.Time
}

func (r goRelease) evidence(baseURL string) evidence {
	return evidence{
		Version:   "go" + r.version.String(),
		Published: r.date,
		DateOnly:  true,
		Source:    sourceGoRelease,
		URL:       baseURL + "/doc/devel/release#go" + r.version.String(),
	}
}

var goReleaseRE = regexp.MustCompile(`id="go1\.(\d+)(?:\.(\d+))?">\s*go1\.[\d.]+\s*\(released (\d{4}-\d{2}-\d{2})\)`)

// parseGoReleaseHistory reads https://go.dev/doc/devel/release. Releases
// before Go 1.21 have no ".0" for their first release; they get patch 0.
func parseGoReleaseHistory(html string) []goRelease {
	var releases []goRelease
	for _, m := range goReleaseRE.FindAllStringSubmatch(html, -1) {
		minor, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		patch := 0
		if m[2] != "" {
			if patch, err = strconv.Atoi(m[2]); err != nil {
				continue
			}
		}
		date, err := time.Parse("2006-01-02", m[3])
		if err != nil {
			continue
		}
		releases = append(releases, goRelease{version: goVersion{minor: minor, patch: patch}, date: date})
	}
	return releases
}

func (c *client) goReleases() ([]goRelease, error) {
	body, err := c.get(c.goDev+"/doc/devel/release", "")
	if err != nil {
		return nil, err
	}
	releases := parseGoReleaseHistory(string(body))
	if len(releases) == 0 {
		return nil, errors.New("no Go releases in the release history")
	}
	return releases, nil
}

// goPolicy is the Go version policy: the go line is the previous minor
// release of the latest Go, and the toolchain is the latest patch release
// of the go line's minor release.
type goPolicy struct {
	// Latest is the first release of the latest Go minor release.
	Latest goRelease
	// GoLine is the go line the policy wants. It is never lower than the
	// current go line.
	GoLine goVersion
	// Toolchain is the latest patch release of GoLine's minor release.
	Toolchain goRelease
}

// selectGo applies the Go version policy to the current go line.
func selectGo(releases []goRelease, current goVersion, now time.Time) (goPolicy, error) {
	var eligible []goRelease
	for _, r := range releases {
		if r.evidence("").check(now) == nil {
			eligible = append(eligible, r)
		}
	}
	if len(eligible) == 0 {
		return goPolicy{}, errors.New("no eligible Go release")
	}
	sort.Slice(eligible, func(i, j int) bool { return eligible[i].version.compare(eligible[j].version) > 0 })
	latestMinor := eligible[0].version.minor
	var p goPolicy
	for _, r := range eligible {
		if r.version.minor == latestMinor && r.version.patch == 0 {
			p.Latest = r
		}
	}
	if p.Latest.date.IsZero() {
		return goPolicy{}, fmt.Errorf("no first release of Go 1.%d", latestMinor)
	}
	// A raised go line names the first release, as go mod tidy writes it
	// when a dependency needs that release; otherwise the line flips
	// between 1.N and 1.N.0.
	p.GoLine = goVersion{minor: latestMinor - 1, patch: 0}
	if current.minor >= p.GoLine.minor {
		p.GoLine = current
	}
	for _, r := range eligible {
		if r.version.minor == p.GoLine.minor {
			p.Toolchain = r
			break
		}
	}
	if p.Toolchain.date.IsZero() {
		return goPolicy{}, fmt.Errorf("no eligible release of Go 1.%d", p.GoLine.minor)
	}
	return p, nil
}

type ghRelease struct {
	TagName     string     `json:"tag_name"`
	Draft       bool       `json:"draft"`
	Prerelease  bool       `json:"prerelease"`
	PublishedAt *time.Time `json:"published_at"`
	HTMLURL     string     `json:"html_url"`
	Assets      []ghAsset  `json:"assets"`
}

type ghAsset struct {
	Name               string `json:"name"`
	Digest             string `json:"digest"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func (r ghRelease) evidence() evidence {
	e := evidence{
		Version:    r.TagName,
		Source:     sourceGitHubRelease,
		URL:        r.HTMLURL,
		Draft:      r.Draft,
		Prerelease: r.Prerelease,
	}
	if r.PublishedAt != nil {
		e.Published = *r.PublishedAt
	}
	return e
}

// releases lists the GitHub releases of repo, newest first, until it
// reaches the current version. When current is not a stable version, the
// first page is enough: selectRelease holds such a pin.
func (c *client) releases(repo, current string) ([]ghRelease, error) {
	cur, stable := parseVersion(current)
	var all []ghRelease
	for page := 1; page <= 10; page++ {
		var batch []ghRelease
		if err := c.github(fmt.Sprintf("repos/%s/releases?per_page=100&page=%d", repo, page), &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < 100 || !stable {
			break
		}
		reached := false
		for _, r := range batch {
			if v, ok := parseVersion(r.TagName); ok && v.compare(cur) <= 0 {
				reached = true
			}
		}
		if reached {
			break
		}
	}
	return all, nil
}

func (v version) String() string {
	return fmt.Sprintf("v%d.%d.%d", v.major, v.minor, v.patch)
}

// releaseByTag returns errNotFound when the tag has no API-visible release.
func (c *client) releaseByTag(repo, tag string) (ghRelease, error) {
	var r ghRelease
	err := c.github(fmt.Sprintf("repos/%s/releases/tags/%s", repo, url.PathEscape(tag)), &r)
	return r, err
}

// selectRelease picks the highest eligible release newer than current. It
// stays in the current major version unless anyMajor is set. held is the
// highest newer version that is not eligible, with the reason.
func selectRelease(releases []ghRelease, current string, anyMajor bool, now time.Time) (selected *ghRelease, held *heldUpdate) {
	cur, ok := parseVersion(current)
	if !ok {
		return nil, &heldUpdate{Version: current, Reason: "the current version is not a stable version"}
	}
	sorted := make([]ghRelease, 0, len(releases))
	for _, r := range releases {
		v, ok := parseVersion(r.TagName)
		if ok && v.compare(cur) > 0 {
			sorted = append(sorted, r)
		}
	}
	sort.SliceStable(sorted, func(i, j int) bool { return compareVersions(sorted[i].TagName, sorted[j].TagName) > 0 })
	for i := range sorted {
		r := sorted[i]
		v, _ := parseVersion(r.TagName)
		if !anyMajor && v.major != cur.major {
			if held == nil {
				held = &heldUpdate{Version: r.TagName, Reason: "a new major version needs a manual update"}
			}
			continue
		}
		if err := r.evidence().check(now); err != nil {
			if held == nil {
				held = &heldUpdate{Version: r.TagName, Reason: err.Error()}
			}
			continue
		}
		return &r, held
	}
	return nil, held
}

type ghObject struct {
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

// tagCommit resolves a tag to its commit, peeling annotated tags.
func (c *client) tagCommit(repo, tag string) (string, error) {
	var ref struct {
		Object ghObject `json:"object"`
	}
	if err := c.github(fmt.Sprintf("repos/%s/git/ref/tags/%s", repo, url.PathEscape(tag)), &ref); err != nil {
		return "", err
	}
	obj := ref.Object
	for depth := 0; obj.Type == "tag" && depth < 8; depth++ {
		var t struct {
			Object ghObject `json:"object"`
		}
		if err := c.github(fmt.Sprintf("repos/%s/git/tags/%s", repo, obj.SHA), &t); err != nil {
			return "", err
		}
		obj = t.Object
	}
	if obj.Type != "commit" || !shaRE.MatchString(obj.SHA) {
		return "", fmt.Errorf("tag does not resolve to a commit: %s@%s", repo, tag)
	}
	return obj.SHA, nil
}

var shaRE = regexp.MustCompile(`^[0-9a-f]{40}$`)

// gitTagEvidence dates a tag without a release: the tagger date of an
// annotated tag, or the committer date of the commit a lightweight tag
// points to. Both can be backdated.
func (c *client) gitTagEvidence(repo, tag string) (evidence, error) {
	var ref struct {
		Object ghObject `json:"object"`
	}
	if err := c.github(fmt.Sprintf("repos/%s/git/ref/tags/%s", repo, url.PathEscape(tag)), &ref); err != nil {
		return evidence{}, err
	}
	e := evidence{Version: tag, URL: fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, tag)}
	switch ref.Object.Type {
	case "tag":
		var t struct {
			Tagger struct {
				Date time.Time `json:"date"`
			} `json:"tagger"`
		}
		if err := c.github(fmt.Sprintf("repos/%s/git/tags/%s", repo, ref.Object.SHA), &t); err != nil {
			return evidence{}, err
		}
		e.Published, e.Source = t.Tagger.Date, sourceGitTag
	case "commit":
		var commit struct {
			Committer struct {
				Date time.Time `json:"date"`
			} `json:"committer"`
		}
		if err := c.github(fmt.Sprintf("repos/%s/git/commits/%s", repo, ref.Object.SHA), &commit); err != nil {
			return evidence{}, err
		}
		e.Published, e.Source = commit.Committer.Date, sourceGitCommit
	default:
		return evidence{}, fmt.Errorf("unexpected tag object type %q: %s@%s", ref.Object.Type, repo, tag)
	}
	return e, nil
}

// moduleRepo maps a module version to the GitHub repository and tag that
// publish it.
func moduleRepo(path, version string) (repo, tag string, ok bool) {
	known := map[string]string{
		"google.golang.org/protobuf": "protocolbuffers/protobuf-go",
		"google.golang.org/grpc":     "grpc/grpc-go",
		"gopkg.in/yaml.v3":           "go-yaml/yaml",
		"go.yaml.in/yaml/v3":         "yaml/go-yaml",
	}
	if repo, ok := known[path]; ok {
		return repo, version, true
	}
	if name, ok := strings.CutPrefix(path, "golang.org/x/"); ok && !strings.Contains(name, "/") {
		return "golang/" + name, version, true
	}
	rest, ok := strings.CutPrefix(path, "github.com/")
	if !ok {
		return "", "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 {
		return "", "", false
	}
	sub := parts[2:]
	if n := len(sub); n > 0 && regexp.MustCompile(`^v\d+$`).MatchString(sub[n-1]) {
		sub = sub[:n-1]
	}
	tag = version
	if len(sub) > 0 {
		tag = strings.Join(sub, "/") + "/" + version
	}
	return parts[0] + "/" + parts[1], tag, true
}

// escapeModulePath escapes upper-case letters for the module proxy.
func escapeModulePath(s string) string {
	var b strings.Builder
	for _, r := range s {
		if 'A' <= r && r <= 'Z' {
			b.WriteByte('!')
			b.WriteRune(r + ('a' - 'A'))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// moduleEvidence dates a module version. A GitHub release wins, with its
// draft and prerelease flags. Without one, the git tag dates it, and
// modules without a known repository use the Go proxy's commit time.
func (c *client) moduleEvidence(path, version string) (evidence, error) {
	e, err := c.moduleTime(path, version)
	// Without a GitHub release, the version itself says it is a prerelease.
	e.Prerelease = e.Prerelease || modulePrerelease(version)
	return e, err
}

func (c *client) moduleTime(path, version string) (evidence, error) {
	repo, tag, ok := moduleRepo(path, version)
	if ok {
		r, err := c.releaseByTag(repo, tag)
		if err == nil {
			e := r.evidence()
			e.Version = version
			return e, nil
		}
		if !errors.Is(err, errNotFound) {
			return evidence{}, err
		}
		e, err := c.gitTagEvidence(repo, tag)
		if err == nil {
			e.Version = version
			return e, nil
		}
		if !errors.Is(err, errNotFound) {
			return evidence{}, err
		}
	}
	body, err := c.get(fmt.Sprintf("%s/%s/@v/%s.info", c.goProxy, escapeModulePath(path), escapeModulePath(version)), "")
	if err != nil {
		return evidence{}, err
	}
	var info struct {
		Time time.Time `json:"Time"`
	}
	if err := json.Unmarshal(body, &info); err != nil {
		return evidence{}, err
	}
	return evidence{
		Version:   version,
		Published: info.Time,
		Source:    sourceGoProxy,
		URL:       fmt.Sprintf("https://pkg.go.dev/%s@%s", path, version),
	}, nil
}

// moduleVersions lists the stable versions of a module, newest first.
func (c *client) moduleVersions(path string) ([]string, error) {
	body, err := c.get(fmt.Sprintf("%s/%s/@v/list", c.goProxy, escapeModulePath(path)), "")
	if err != nil {
		return nil, err
	}
	var versions []string
	for _, v := range strings.Fields(string(body)) {
		if _, ok := parseVersion(v); ok {
			versions = append(versions, v)
		}
	}
	sort.Slice(versions, func(i, j int) bool { return compareVersions(versions[i], versions[j]) > 0 })
	return versions, nil
}
