package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// testNow is the fixed "now" of the tests.
var testNow = time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time {
	return testNow.Add(-d)
}

// fakeServer serves fixed responses by request URI. Unknown URIs get 404.
type fakeServer struct {
	routes   map[string]string
	requests []string
}

func newFakeClient(t *testing.T, routes map[string]string) (*client, *fakeServer) {
	t.Helper()
	f := &fakeServer{routes: routes}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests = append(f.requests, r.Method+" "+r.URL.RequestURI())
		if r.Method != http.MethodGet {
			key := r.Method + " " + r.URL.RequestURI()
			body, ok := f.routes[key]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(body))
			return
		}
		body, ok := f.routes[r.URL.RequestURI()]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return &client{
		http:          srv.Client(),
		githubAPI:     srv.URL + "/api",
		goProxy:       srv.URL + "/proxy",
		goDev:         srv.URL + "/godev",
		downloadHosts: []string{u.Host},
		token:         "test-token",
		now:           testNow,
		cache:         map[string][]byte{},
	}, f
}

// newGitRepo creates a git repository with files and commits them.
func newGitRepo(t *testing.T, files map[string]string) (repository, string) {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := repository{root: root}
	gitRun(t, root, "init", "-q", "-b", "main")
	gitRun(t, root, "add", "-A")
	gitRun(t, root, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "-m", "base")
	base, err := r.git("rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return r, base[:40]
}

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeFile(t *testing.T, r repository, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.root, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, r repository, name string) string {
	t.Helper()
	text, err := r.read(name)
	if err != nil {
		t.Fatal(err)
	}
	return text
}
