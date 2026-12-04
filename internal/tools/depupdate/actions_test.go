package main

import (
	"strings"
	"testing"
	"time"
)

const (
	shaA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	shaC = "cccccccccccccccccccccccccccccccccccccccc"
)

const testWorkflow = `name: CI
on: push
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
    - uses: actions/checkout@` + shaA + ` # v7.0.1
      with:
        persist-credentials: false
    - uses: ./.github/actions/local
    # uses: commented/out@v1
    - name: nested
      uses: github/codeql-action/init@` + shaC + ` # v4.1.0
`

func TestParseActionRefs(t *testing.T) {
	refs, err := parseActionRefs("ci.yaml", testWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || refs[0].repo() != "actions/checkout" || refs[0].Line != 7 || refs[1].repo() != "github/codeql-action" || refs[1].Path != "github/codeql-action/init" {
		t.Fatalf("got %+v", refs)
	}
	for _, bad := range []string{
		"    - uses: actions/checkout@v7\n",
		"    - uses: actions/checkout@" + shaA + "\n",
		"    - uses: actions/checkout@" + shaA + " # main\n",
	} {
		if _, err := parseActionRefs("ci.yaml", bad); err == nil {
			t.Errorf("not rejected: %q", bad)
		}
	}
}

func actionRoutes(t *testing.T) map[string]string {
	old := ago(1000 * time.Hour)
	return map[string]string{
		"/api/repos/actions/checkout/git/ref/tags/v7.0.1":              `{"object":{"type":"commit","sha":"` + shaA + `"}}`,
		"/api/repos/actions/checkout/git/ref/tags/v8.0.0":              `{"object":{"type":"commit","sha":"` + shaB + `"}}`,
		"/api/repos/actions/checkout/releases?per_page=100&page=1":     releasesJSON(t, release("v8.0.0", old), release("v7.0.1", old)),
		"/api/repos/actions/checkout/releases/tags/v8.0.0":             mustJSON(t, release("v8.0.0", old)),
		"/api/repos/github/codeql-action/git/ref/tags/v4.1.0":          `{"object":{"type":"commit","sha":"` + shaC + `"}}`,
		"/api/repos/github/codeql-action/releases?per_page=100&page=1": releasesJSON(t, release("v4.2.0", ago(time.Hour)), release("v4.1.0", old)),
	}
}

func TestActionsPlanApply(t *testing.T) {
	r := newRepo(t, map[string]string{".github/workflows/ci.yaml": testWorkflow, ".github/actions/local/action.yml": "runs:\n  using: composite\n  steps:\n  - uses: actions/checkout@" + shaA + " # v7.0.1\n"})
	c, f := newFakeClient(t, actionRoutes(t))
	p, err := planActions(r, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Candidates) != 1 || p.Candidates[0].Repo != "actions/checkout" || p.Candidates[0].ToSHA != shaB || len(p.Candidates[0].Refs) != 2 {
		t.Fatalf("candidates: %+v", p.Candidates)
	}
	if len(p.Held) != 1 || p.Held[0].Name != "github/codeql-action" {
		t.Errorf("held: %+v", p.Held)
	}
	if err := saveActionPlan(r.root, "plan", p, "plan"); err != nil {
		t.Fatal(err)
	}
	if _, err := applyActions(r, c, []string{"github/codeql-action"}); err == nil {
		t.Error("a repository without a planned update must fail")
	}
	if _, err := applyActions(r, c, []string{"actions/checkout"}); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(testWorkflow, shaA+" # v7.0.1", shaB+" # v8.0.0", 1)
	if got := readFile(t, r, ".github/workflows/ci.yaml"); got != want {
		t.Errorf("workflow:\n%s", got)
	}
	if got := readFile(t, r, ".github/actions/local/action.yml"); !strings.Contains(got, "actions/checkout@"+shaB+" # v8.0.0") {
		t.Errorf("action:\n%s", got)
	}

	// The plan is stale now.
	if _, err := applyActions(r, c, []string{"actions/checkout"}); err == nil || !strings.Contains(err.Error(), "changed since the plan") {
		t.Errorf("got %v", err)
	}

	// A tag that moved since the plan is refused.
	writeFile(t, r, ".github/workflows/ci.yaml", testWorkflow)
	writeFile(t, r, ".github/actions/local/action.yml", "runs:\n  using: composite\n  steps:\n  - uses: actions/checkout@"+shaA+" # v7.0.1\n")
	f.routes["/api/repos/actions/checkout/git/ref/tags/v8.0.0"] = `{"object":{"type":"commit","sha":"` + shaC + `"}}`
	c.cache = map[string][]byte{}
	if _, err := applyActions(r, c, []string{"actions/checkout"}); err == nil || !strings.Contains(err.Error(), "v8.0.0 moved") {
		t.Errorf("got %v", err)
	}

	// So is a pinned tag that moved since the plan.
	f.routes["/api/repos/actions/checkout/git/ref/tags/v8.0.0"] = `{"object":{"type":"commit","sha":"` + shaB + `"}}`
	f.routes["/api/repos/actions/checkout/git/ref/tags/v7.0.1"] = `{"object":{"type":"commit","sha":"` + shaC + `"}}`
	c.cache = map[string][]byte{}
	if _, err := applyActions(r, c, []string{"actions/checkout"}); err == nil || !strings.Contains(err.Error(), "v7.0.1 moved") {
		t.Errorf("got %v", err)
	}
	if got := readFile(t, r, ".github/workflows/ci.yaml"); got != testWorkflow {
		t.Errorf("a refused apply changed the workflow:\n%s", got)
	}
}

func TestActionsPlanMovedTag(t *testing.T) {
	r := newRepo(t, map[string]string{".github/workflows/ci.yaml": testWorkflow})
	routes := actionRoutes(t)
	routes["/api/repos/actions/checkout/git/ref/tags/v7.0.1"] = `{"object":{"type":"commit","sha":"` + shaB + `"}}`
	c, _ := newFakeClient(t, routes)
	if _, err := planActions(r, c); err == nil || !strings.Contains(err.Error(), "tag moved") {
		t.Errorf("got %v", err)
	}
}

// apply rewrites a pin with any spacing around # that plan accepts, and
// naming a repository twice is the same as naming it once.
func TestActionsApplySpacing(t *testing.T) {
	workflow := strings.Replace(testWorkflow, shaA+" # v7.0.1", shaA+"  #v7.0.1  ", 1)
	r := newRepo(t, map[string]string{".github/workflows/ci.yaml": workflow})
	c, _ := newFakeClient(t, actionRoutes(t))
	p, err := planActions(r, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveActionPlan(r.root, "plan", p, "plan"); err != nil {
		t.Fatal(err)
	}
	if _, err := applyActions(r, c, []string{"actions/checkout", "actions/checkout"}); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(testWorkflow, shaA+" # v7.0.1", shaB+" # v8.0.0", 1)
	if got := readFile(t, r, ".github/workflows/ci.yaml"); got != want {
		t.Errorf("workflow:\n%s", got)
	}
}
