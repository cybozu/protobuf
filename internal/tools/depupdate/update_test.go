package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newRepo(t *testing.T, files map[string]string) repository {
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
	return repository{root: root}
}

func releasesJSON(t *testing.T, rels ...ghRelease) string {
	return mustJSON(t, rels)
}

func TestStage(t *testing.T) {
	goMod := "module m\n\ngo 1.25.5\n\nrequire github.com/stretchr/testify v1.11.1\n\nrequire gopkg.in/yaml.v3 v3.0.1 // indirect\n"
	aqua := strings.NewReplacer("v2.66.1", "v2.66.0", "v4.596.0", "v4.595.0").Replace(testAqua)
	r := newRepo(t, map[string]string{
		goModFile:     goMod,
		aquaFile:      aqua,
		setupAquaFile: strings.Replace(testSetupAqua, "v2.66.1", "v2.66.0", 1),
	})
	old, fresh := ago(1000*time.Hour), ago(10*time.Hour)
	c, _ := newFakeClient(t, map[string]string{
		"/godev/doc/devel/release": releaseHistory(map[string]string{
			"1.25.9": "2026-07-01", "1.26.0": "2026-02-10", "1.26.11": "2026-11-10", "1.27.0": "2026-08-19", "1.27.4": "2026-11-10",
		}),
		"/proxy/github.com/stretchr/testify/@v/list":                     "v1.11.1\nv1.12.0\nv1.12.1\nv1.13.0-rc.1\n",
		"/api/repos/stretchr/testify/releases/tags/v1.12.1":              mustJSON(t, release("v1.12.1", fresh)),
		"/api/repos/stretchr/testify/releases/tags/v1.12.0":              mustJSON(t, release("v1.12.0", old)),
		"/api/repos/aquaproj/aqua/releases?per_page=100&page=1":          releasesJSON(t, release("v3.0.0", old), release("v2.66.1", old), release("v2.66.0", old)),
		"/api/repos/aquaproj/aqua-registry/releases?per_page=100&page=1": releasesJSON(t, release("v4.596.0", old), release("v4.595.0", old)),
		"/api/repos/bufbuild/buf/releases?per_page=100&page=1":           releasesJSON(t, release("v1.76.0", fresh), release("v1.75.0", old)),
		"/api/repos/goreleaser/goreleaser/releases?per_page=100&page=1":  releasesJSON(t, release("v2.20.3", old)),
	})
	sel, err := stage(r, c)
	if err != nil {
		t.Fatal(err)
	}
	var updates, held []string
	for _, u := range sel.Updates {
		updates = append(updates, fmt.Sprintf("%s %s->%s", u.Name, u.From, u.To))
	}
	for _, h := range sel.Held {
		held = append(held, h.Name+"@"+h.Version)
	}
	wantUpdates := "go line 1.25.5->1.26.0, toolchain ->go1.26.11, github.com/stretchr/testify v1.11.1->v1.12.0, aquaproj/aqua v2.66.0->v2.66.1, aquaproj/aqua-registry v4.595.0->v4.596.0"
	if got := strings.Join(updates, ", "); got != wantUpdates {
		t.Errorf("updates:\n got %s\nwant %s", got, wantUpdates)
	}
	if got := strings.Join(held, ", "); got != "github.com/stretchr/testify@v1.12.1, aquaproj/aqua@v3.0.0, bufbuild/buf@v1.76.0" {
		t.Errorf("held: %s", got)
	}
	// Staging writes the pins, but leaves module requirements to finish.
	wantMod := "module m\n\ngo 1.26.0\n\ntoolchain go1.26.11\n\nrequire github.com/stretchr/testify v1.11.1\n\nrequire gopkg.in/yaml.v3 v3.0.1 // indirect\n"
	if got := readFile(t, r, goModFile); got != wantMod {
		t.Errorf("go.mod:\n%s", got)
	}
	if got := readFile(t, r, aquaFile); got != testAqua {
		t.Errorf("aqua.yaml:\n%s", got)
	}
	if got := readFile(t, r, setupAquaFile); got != testSetupAqua {
		t.Errorf("setup-aqua.sh:\n%s", got)
	}
	if _, err := r.loadSelection("staged.json"); err != nil {
		t.Error(err)
	}
}

// fakeGo imitates go get by rewriting go.mod and go.sum.
type fakeGo struct {
	t        *testing.T
	r        repository
	commands []string
	onGet    func() error
}

func (f *fakeGo) run(name string, args ...string) error {
	f.commands = append(f.commands, strings.Join(append([]string{name}, args...), " "))
	if name == "go" && args[0] == "get" && f.onGet != nil {
		return f.onGet()
	}
	return nil
}

func TestUpdateModule(t *testing.T) {
	old, fresh := ago(1000*time.Hour), ago(10*time.Hour)
	goMod := "module m\n\ngo 1.26\n\ntoolchain go1.26.11\n\nrequire github.com/stretchr/testify v1.11.1\n"
	u := update{Kind: kindModule, Name: "github.com/stretchr/testify", From: "v1.11.1", To: "v1.12.1"}
	newMod := strings.Replace(goMod, "v1.11.1", "v1.12.1", 1)
	newSum := testGoSum + "github.com/stretchr/testify v1.12.1 h1:new=\ngithub.com/stretchr/testify v1.12.1/go.mod h1:newmod=\n"
	routes := map[string]string{
		"/api/repos/stretchr/testify/releases/tags/v1.12.1": mustJSON(t, release("v1.12.1", old)),
		"/api/repos/fresh/dep/releases/tags/v1.0.0":         mustJSON(t, release("v1.0.0", fresh)),
		"/proxy/example.com/rc/@v/v1.0.0-rc.1.info":         mustJSON(t, map[string]any{"Version": "v1.0.0-rc.1", "Time": old}),
		"/godev/doc/devel/release": releaseHistory(map[string]string{
			"1.26.0": "2026-02-10", "1.26.11": "2026-11-10", "1.26.12": "2026-12-02", "1.27.0": "2026-08-19",
		}),
	}
	cases := []struct {
		name   string
		mod    string
		sum    string
		getErr error
		held   string
	}{
		{"success", newMod, newSum, nil, ""},
		{"go get fails", newMod, newSum, errors.New("exit 1"), "go get failed"},
		{"needs newer Go", strings.Replace(newMod, "go 1.26\n", "go 1.27.0\n", 1), newSum, nil, "needs go 1.27.0"},
		{"go patch is fine", strings.Replace(newMod, "go 1.26\n", "go 1.26.0\n", 1), newSum, nil, ""},
		{"go line takes the toolchain's place", strings.Replace(strings.Replace(newMod, "go 1.26\n", "go 1.26.11\n", 1), "toolchain go1.26.11\n\n", "", 1), newSum, nil, ""},
		{"toolchain removed", strings.Replace(newMod, "toolchain go1.26.11\n\n", "", 1), newSum, nil, "changed the toolchain line"},
		{"go patch under embargo", strings.Replace(newMod, "go 1.26\n", "go 1.26.12\n", 1), newSum, nil, "needs go 1.26.12"},
		{"prerelease transitive", newMod, newSum + "example.com/rc v1.0.0-rc.1 h1:x=\n", nil, "prerelease"},
		{"fresh requirement without go.sum", newMod + "require github.com/fresh/dep v1.0.0 // indirect\n", newSum, nil, "dependency github.com/fresh/dep"},
		{"fresh transitive", newMod, newSum + "github.com/fresh/dep v1.0.0 h1:x=\n", nil, "dependency github.com/fresh/dep"},
		{"unknown transitive", newMod, newSum + "example.com/gone v1.0.0 h1:x=\n", nil, "no publication time"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRepo(t, map[string]string{goModFile: goMod, goSumFile: testGoSum})
			c, _ := newFakeClient(t, routes)
			f := &fakeGo{t: t, r: r, onGet: func() error {
				writeFile(t, r, goModFile, tc.mod)
				writeFile(t, r, goSumFile, tc.sum)
				return tc.getErr
			}}
			held, err := updateModule(r, c, f.run, u)
			if err != nil {
				t.Fatal(err)
			}
			if tc.held == "" {
				if held != nil {
					t.Fatalf("held: %+v", held)
				}
				if readFile(t, r, goModFile) != tc.mod {
					t.Error("go.mod was not updated")
				}
				return
			}
			if held == nil || !strings.Contains(held.Reason, tc.held) {
				t.Fatalf("held = %+v, want %q", held, tc.held)
			}
			if readFile(t, r, goModFile) != goMod || readFile(t, r, goSumFile) != testGoSum {
				t.Error("go.mod and go.sum were not restored")
			}
		})
	}

	// A module an earlier update already raised is left alone.
	r := newRepo(t, map[string]string{goModFile: newMod, goSumFile: newSum})
	c, _ := newFakeClient(t, routes)
	f := &fakeGo{t: t, r: r}
	if held, err := updateModule(r, c, f.run, update{Name: u.Name, To: "v1.12.0"}); held != nil || err != nil || len(f.commands) != 0 {
		t.Errorf("held %+v, err %v, commands %v", held, err, f.commands)
	}

	// A changed checksum of an existing version stops the run.
	r = newRepo(t, map[string]string{goModFile: goMod, goSumFile: testGoSum})
	f = &fakeGo{t: t, r: r, onGet: func() error {
		writeFile(t, r, goModFile, newMod)
		writeFile(t, r, goSumFile, strings.Replace(testGoSum, "h1:aaa=", "h1:evil=", 1))
		return nil
	}}
	if _, err := updateModule(r, c, f.run, u); err == nil || !strings.Contains(err.Error(), "checksum changed") {
		t.Errorf("got %v", err)
	}
}

func TestFinish(t *testing.T) {
	goMod := "module m\n\ngo 1.26\n\ntoolchain go1.26.11\n\nrequire github.com/stretchr/testify v1.11.1\n"
	r := newRepo(t, map[string]string{goModFile: goMod, goSumFile: testGoSum})
	c, _ := newFakeClient(t, nil)
	sel := selection{Updates: []update{
		{Kind: kindToolchain, Name: "toolchain", To: "go1.26.11"},
		{Kind: kindModule, Name: "github.com/stretchr/testify", From: "v1.11.1", To: "v1.12.1"},
		{Kind: kindAquaPackage, Name: "bufbuild/buf", From: "v1.75.0", To: "v1.76.0"},
	}}
	if err := r.saveSelection("staged.json", sel); err != nil {
		t.Fatal(err)
	}
	f := &fakeGo{t: t, r: r, onGet: func() error { return errors.New("exit 1") }}
	got, err := finish(r, c, f.run)
	if err != nil {
		t.Fatal(err)
	}
	want := "go get github.com/stretchr/testify@v1.12.1|./scripts/setup-aqua.sh --update-checksum|make all|go mod tidy"
	if strings.Join(f.commands, "|") != want {
		t.Errorf("commands:\n got %s\nwant %s", strings.Join(f.commands, "|"), want)
	}
	if len(got.Updates) != 2 || len(got.Held) != 1 || got.Held[0].Name != "github.com/stretchr/testify" {
		t.Errorf("got %+v", got)
	}
	saved, err := r.loadSelection("staged.json")
	if err != nil || len(saved.Held) != 1 {
		t.Errorf("saved %+v, %v", saved, err)
	}
}

// Modules stay in their major version, and +incompatible versions are a
// different major version from compatible ones.
func TestPlanModuleMajor(t *testing.T) {
	old := ago(1000 * time.Hour)
	info := func(v string) string { return mustJSON(t, map[string]any{"Version": v, "Time": old}) }
	c, _ := newFakeClient(t, map[string]string{
		"/proxy/example.com/m/@v/list":                     "v1.5.0\nv1.6.0\nv2.0.0+incompatible\nv2.1.0+incompatible\nv3.0.0+incompatible\n",
		"/proxy/example.com/m/@v/v1.6.0.info":              info("v1.6.0"),
		"/proxy/example.com/m/@v/v2.1.0+incompatible.info": info("v2.1.0+incompatible"),
	})
	cases := []struct{ current, to, held string }{
		{"v1.5.0", "v1.6.0", "v3.0.0+incompatible"},
		{"v2.0.0+incompatible", "v2.1.0+incompatible", "v3.0.0+incompatible"},
	}
	for _, tc := range cases {
		var sel selection
		if err := planModule(&sel, requirement{Path: "example.com/m", Version: tc.current}, c); err != nil {
			t.Fatal(err)
		}
		if len(sel.Updates) != 1 || sel.Updates[0].To != tc.to {
			t.Errorf("%s: updates %+v", tc.current, sel.Updates)
		}
		if len(sel.Held) != 1 || sel.Held[0].Version != tc.held || !strings.Contains(sel.Held[0].Reason, "major") {
			t.Errorf("%s: held %+v", tc.current, sel.Held)
		}
	}
}
