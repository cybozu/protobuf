package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func pullsJSON(t *testing.T, refs ...string) string {
	var pulls []map[string]any
	for _, ref := range refs {
		repo, branch, _ := strings.Cut(ref, ":")
		pulls = append(pulls, map[string]any{
			"html_url": "https://github.com/" + repo + "/pull/1",
			"head":     map[string]any{"ref": branch, "repo": map[string]any{"full_name": repo}},
			"base":     map[string]any{"ref": "main"},
		})
	}
	if pulls == nil {
		return "[]"
	}
	return mustJSON(t, pulls)
}

func TestPendingUpdate(t *testing.T) {
	const list = "/api/repos/o/r/pulls?state=open&base=main&per_page=100&page=1"
	c, f := newFakeClient(t, map[string]string{list: pullsJSON(t, "o/r:feature", "fork/r:deps/monthly-1-1")})
	if p, err := pendingUpdate(c, "o/r"); p != nil || err != nil {
		t.Errorf("got %+v, %v", p, err)
	}
	f.routes[list] = pullsJSON(t, "o/r:deps/monthly-1-1")
	c.cache = map[string][]byte{}
	if p, err := pendingUpdate(c, "o/r"); p == nil || err != nil {
		t.Errorf("got %+v, %v", p, err)
	}
	if _, err := pendingUpdate(c, "o/r/../x"); err == nil {
		t.Error("an invalid repository must fail")
	}
}

// publishRepo creates a repository with a bare origin, and a patch that
// changes generated code.
func publishRepo(t *testing.T) (repository, string, string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	r, base := newGitRepo(t, baseFiles())
	origin := filepath.Join(t.TempDir(), "origin.git")
	gitRun(t, r.root, "init", "-q", "--bare", origin)
	gitRun(t, r.root, "remote", "add", "origin", origin)
	gitRun(t, r.root, "push", "-q", "origin", "main")
	writeFile(t, r, "x.pb.go", strings.Replace(baseFiles()["x.pb.go"], "v1.36.11", "v1.36.12", 1))
	out, err := exec.Command("git", "-C", r.root, "diff", "--binary").Output()
	if err != nil {
		t.Fatal(err)
	}
	patch := filepath.Join(t.TempDir(), "update.patch")
	if err := os.WriteFile(patch, out, 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, r.root, "checkout", "-q", "--", ".")
	return r, base, patch, origin
}

func TestPublish(t *testing.T) {
	r, base, patch, origin := publishRepo(t)
	c, f := newFakeClient(t, map[string]string{
		"/api/repos/o/r/pulls?state=open&base=main&per_page=100&page=1": "[]",
		"POST /api/repos/o/r/pulls":                                     `{"html_url":"https://github.com/o/r/pull/2"}`,
		"POST /api/repos/o/r/actions/workflows/ci.yaml/dispatches":      "",
	})
	msg, err := publish(r, c, r.runner(), "o/r", base, "deps/monthly-7-1", patch, "https://example.com/run")
	if err != nil {
		t.Fatal(err)
	}
	if msg != "Created https://github.com/o/r/pull/2" {
		t.Errorf("message: %s", msg)
	}
	if got := strings.Join(f.requests, "\n"); !strings.Contains(got, "POST /api/repos/o/r/pulls") || !strings.Contains(got, "POST /api/repos/o/r/actions/workflows/ci.yaml/dispatches") {
		t.Errorf("requests:\n%s", got)
	}
	out, err := exec.Command("git", "-C", origin, "show", "--stat", "--format=%s", "deps/monthly-7-1").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), prTitle) || !strings.Contains(string(out), "x.pb.go") {
		t.Errorf("pushed commit:\n%s", out)
	}
}

func TestPublishRefuses(t *testing.T) {
	r, base, patch, _ := publishRepo(t)
	c, f := newFakeClient(t, map[string]string{
		"/api/repos/o/r/pulls?state=open&base=main&per_page=100&page=1": pullsJSON(t, "o/r:deps/monthly-1-1"),
	})
	msg, err := publish(r, c, r.runner(), "o/r", base, "deps/monthly-7-1", patch, "")
	if err != nil || !strings.Contains(msg, "already open") {
		t.Errorf("open update: %s, %v", msg, err)
	}
	if _, err := publish(r, c, r.runner(), "o/r", base, "main", patch, ""); err == nil {
		t.Error("an invalid branch must fail")
	}

	// A patch outside the scope fails verification before anything is pushed.
	f.routes["/api/repos/o/r/pulls?state=open&base=main&per_page=100&page=1"] = "[]"
	c.cache = map[string][]byte{}
	writeFile(t, r, "README.md", "evil\n")
	out, err := exec.Command("git", "-C", r.root, "diff", "--binary").Output()
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, r.root, "checkout", "-q", "--", ".")
	if err := os.WriteFile(patch, out, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := publish(r, c, r.runner(), "o/r", base, "deps/monthly-7-1", patch, ""); err == nil || !strings.Contains(err.Error(), "README.md") {
		t.Errorf("got %v", err)
	}
	for _, req := range f.requests {
		if strings.HasPrefix(req, "POST") {
			t.Errorf("unexpected request: %s", req)
		}
	}
}
