package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// releaseHistory imitates https://go.dev/doc/devel/release.
func releaseHistory(releases map[string]string) string {
	var b strings.Builder
	for v, date := range releases {
		if strings.Count(v, ".") == 2 && strings.HasSuffix(v, ".0") {
			fmt.Fprintf(&b, "\t<h2 id=\"go%s\">go%s (released %s)</h2>\n", v, v, date)
		} else {
			fmt.Fprintf(&b, "\t\t<p id=\"go%s\">\n\t\tgo%s\n\t\t(released %s)\n\n\t\t\tincludes fixes\n", v, v, date)
		}
	}
	return b.String()
}

func TestParseGoReleaseHistory(t *testing.T) {
	html := releaseHistory(map[string]string{"1.27.0": "2026-08-19", "1.26.11": "2026-11-10"}) +
		`<h2 id="go1.20">go1.20 (released 2023-02-01)</h2>`
	got := map[string]string{}
	for _, r := range parseGoReleaseHistory(html) {
		got[r.version.String()] = r.date.Format("2006-01-02")
	}
	want := map[string]string{"1.27.0": "2026-08-19", "1.26.11": "2026-11-10", "1.20.0": "2023-02-01"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func goReleasesFor(t *testing.T, m map[string]string) []goRelease {
	t.Helper()
	return parseGoReleaseHistory(releaseHistory(m))
}

func TestSelectGo(t *testing.T) {
	releases := goReleasesFor(t, map[string]string{
		"1.25.0": "2025-08-12", "1.25.9": "2026-07-01",
		"1.26.0": "2026-02-10", "1.26.10": "2026-10-07", "1.26.11": "2026-11-10", "1.26.12": "2026-12-02",
		"1.27.0": "2026-08-19", "1.27.4": "2026-11-10",
	})
	cases := []struct {
		current, goLine, toolchain string
	}{
		// The go line becomes the previous minor release of Go 1.27; 1.26.12 is too new.
		{"1.25.5", "1.26.0", "1.26.11"},
		{"1.25", "1.26.0", "1.26.11"},
		// Within the minor release, the go line stays as it is.
		{"1.26", "1.26", "1.26.11"},
		{"1.26.0", "1.26.0", "1.26.11"},
		// Never lower the go line; the toolchain follows its minor release.
		{"1.27.2", "1.27.2", "1.27.4"},
	}
	for _, tc := range cases {
		cur, _ := parseGoVersion(tc.current)
		p, err := selectGo(releases, cur, testNow)
		if err != nil {
			t.Fatal(err)
		}
		if p.GoLine.String() != tc.goLine || p.Toolchain.version.String() != tc.toolchain || p.Latest.version.String() != "1.27.0" {
			t.Errorf("current %s: got go %s, toolchain %s, latest %s", tc.current, p.GoLine, p.Toolchain.version, p.Latest.version)
		}
	}

	// A minor release under embargo does not count yet.
	fresh := goReleasesFor(t, map[string]string{"1.25.9": "2026-07-01", "1.26.0": "2026-02-10", "1.26.11": "2026-11-10", "1.27.0": "2026-12-02"})
	cur, _ := parseGoVersion("1.25.5")
	p, err := selectGo(fresh, cur, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if p.GoLine.String() != "1.25.5" || p.Latest.version.String() != "1.26.0" || p.Toolchain.version.String() != "1.25.9" {
		t.Errorf("got go %s, toolchain %s, latest %s", p.GoLine, p.Toolchain.version, p.Latest.version)
	}
}

func release(tag string, published time.Time) ghRelease {
	return ghRelease{TagName: tag, PublishedAt: &published, HTMLURL: "https://example.com/" + tag}
}

func TestSelectRelease(t *testing.T) {
	draft := release("v1.9.0", ago(500*time.Hour))
	draft.Draft = true
	pre := release("v1.8.1", ago(500*time.Hour))
	pre.Prerelease = true
	releases := []ghRelease{
		release("v2.0.0", ago(500*time.Hour)),
		release("v1.10.0", ago(10*time.Hour)),
		draft,
		pre,
		release("v1.8.0", ago(100*time.Hour)),
		release("v1.7.0", ago(1000*time.Hour)),
		release("not-a-version", ago(1000*time.Hour)),
	}
	selected, held := selectRelease(releases, "v1.7.0", false, testNow)
	if selected == nil || selected.TagName != "v1.8.0" {
		t.Fatalf("selected %+v", selected)
	}
	if held == nil || held.Version != "v2.0.0" || !strings.Contains(held.Reason, "major") {
		t.Errorf("held %+v", held)
	}
	selected, _ = selectRelease(releases, "v1.7.0", true, testNow)
	if selected == nil || selected.TagName != "v2.0.0" {
		t.Errorf("with any major, selected %+v", selected)
	}
	selected, held = selectRelease(releases[1:], "v1.8.0", false, testNow)
	if selected != nil || held == nil || held.Version != "v1.10.0" || !strings.Contains(held.Reason, "72 hours") {
		t.Errorf("selected %+v, held %+v", selected, held)
	}
}

func TestModuleRepo(t *testing.T) {
	cases := map[string][2]string{
		"github.com/stretchr/testify@v1.12.1": {"stretchr/testify", "v1.12.1"},
		"github.com/foo/bar/v2@v2.1.0":        {"foo/bar", "v2.1.0"},
		"github.com/foo/bar/sub/mod@v0.3.0":   {"foo/bar", "sub/mod/v0.3.0"},
		"github.com/foo/bar/sub/v3@v3.0.0":    {"foo/bar", "sub/v3.0.0"},
		"golang.org/x/text@v0.44.0":           {"golang/text", "v0.44.0"},
		"google.golang.org/protobuf@v1.36.12": {"protocolbuffers/protobuf-go", "v1.36.12"},
		"go.yaml.in/yaml/v3@v3.0.5":           {"yaml/go-yaml", "v3.0.5"},
		"golang.org/x/tools/gopls@v0.20.0":    {"", ""},
		"example.com/unknown@v1.0.0":          {"", ""},
		"github.com/onlyowner@v1.0.0":         {"", ""},
	}
	for in, want := range cases {
		path, ver, _ := strings.Cut(in, "@")
		repo, tag, _ := moduleRepo(path, ver)
		if repo != want[0] || (repo != "" && tag != want[1]) {
			t.Errorf("moduleRepo(%s) = %s %s, want %v", in, repo, tag, want)
		}
	}
	if got := escapeModulePath("github.com/BurntSushi/toml"); got != "github.com/!burnt!sushi/toml" {
		t.Errorf("escapeModulePath = %s", got)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestModuleEvidence(t *testing.T) {
	old := ago(1000 * time.Hour)
	c, _ := newFakeClient(t, map[string]string{
		// A GitHub release wins over git dates.
		"/api/repos/stretchr/testify/releases/tags/v1.12.1": mustJSON(t, release("v1.12.1", old)),
		// An annotated tag without a release.
		"/api/repos/golang/text/git/ref/tags/v0.44.0":                              `{"object":{"type":"tag","sha":"1111111111111111111111111111111111111111"}}`,
		"/api/repos/golang/text/git/tags/1111111111111111111111111111111111111111": mustJSON(t, map[string]any{"tagger": map[string]any{"date": old}}),
		// A lightweight tag without a release.
		"/api/repos/golang/net/git/ref/tags/v0.50.0":                                 `{"object":{"type":"commit","sha":"2222222222222222222222222222222222222222"}}`,
		"/api/repos/golang/net/git/commits/2222222222222222222222222222222222222222": mustJSON(t, map[string]any{"committer": map[string]any{"date": old}}),
		// No known repository: the proxy's time.
		"/proxy/example.com/!some/mod/@v/v1.0.0.info": mustJSON(t, map[string]any{"Version": "v1.0.0", "Time": old}),
	})
	cases := map[string]string{
		"github.com/stretchr/testify@v1.12.1": sourceGitHubRelease,
		"golang.org/x/text@v0.44.0":           sourceGitTag,
		"golang.org/x/net@v0.50.0":            sourceGitCommit,
		"example.com/Some/mod@v1.0.0":         sourceGoProxy,
	}
	for in, want := range cases {
		path, ver, _ := strings.Cut(in, "@")
		e, err := c.moduleEvidence(path, ver)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if e.Source != want || !e.Published.Equal(old) || e.Version != ver {
			t.Errorf("%s: got %+v, want source %s", in, e, want)
		}
	}
	if _, err := c.moduleEvidence("example.com/missing", "v1.0.0"); !errors.Is(err, errNotFound) {
		t.Errorf("missing module: %v", err)
	}
}

func TestTagCommit(t *testing.T) {
	c, _ := newFakeClient(t, map[string]string{
		"/api/repos/o/r/git/ref/tags/v1.0.0":                               `{"object":{"type":"tag","sha":"1111111111111111111111111111111111111111"}}`,
		"/api/repos/o/r/git/tags/1111111111111111111111111111111111111111": `{"object":{"type":"tag","sha":"2222222222222222222222222222222222222222"}}`,
		"/api/repos/o/r/git/tags/2222222222222222222222222222222222222222": `{"object":{"type":"commit","sha":"3333333333333333333333333333333333333333"}}`,
	})
	sha, err := c.tagCommit("o/r", "v1.0.0")
	if err != nil || sha != "3333333333333333333333333333333333333333" {
		t.Errorf("tagCommit = %s, %v", sha, err)
	}
}

func TestClientRejectsOtherHosts(t *testing.T) {
	c, _ := newFakeClient(t, nil)
	if _, err := c.get("https://example.com/x", ""); err == nil || !strings.Contains(err.Error(), "unapproved") {
		t.Errorf("got %v", err)
	}
	if _, err := c.downloadSHA256("https://example.com/x"); err == nil || !strings.Contains(err.Error(), "unapproved") {
		t.Errorf("got %v", err)
	}
}

// A pin that is not a stable version reads one page of releases, and
// selectRelease holds it.
func TestReleasesUnstablePin(t *testing.T) {
	var page []ghRelease
	for i := 0; i < 100; i++ {
		page = append(page, release(fmt.Sprintf("v1.%d.0", 100-i), ago(1000*time.Hour)))
	}
	c, _ := newFakeClient(t, map[string]string{
		"/api/repos/o/r/releases?per_page=100&page=1": mustJSON(t, page),
	})
	got, err := c.releases("o/r", "v1.2.3-rc.1")
	if err != nil || len(got) != 100 {
		t.Fatalf("got %d releases, %v", len(got), err)
	}
	if selected, held := selectRelease(got, "v1.2.3-rc.1", false, testNow); selected != nil || held == nil {
		t.Errorf("selected %v, held %v", selected, held)
	}
}
