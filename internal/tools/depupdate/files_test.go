package main

import (
	"strings"
	"testing"
)

const testGoMod = `module example.com/m

go 1.26

toolchain go1.26.11

require (
	github.com/stretchr/testify v1.11.1
	golang.org/x/text v0.36.0
)

require (
	github.com/davecgh/go-spew v1.1.1 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)
`

func TestParseGoMod(t *testing.T) {
	m, err := parseGoMod(testGoMod)
	if err != nil {
		t.Fatal(err)
	}
	if m.Go != "1.26" || m.Toolchain != "go1.26.11" || len(m.Requires) != 4 || len(m.direct()) != 2 {
		t.Fatalf("got %+v", m)
	}
	if r, _ := m.find("gopkg.in/yaml.v3"); !r.Indirect || r.Version != "v3.0.1" {
		t.Errorf("find = %+v", r)
	}
	single, err := parseGoMod("module m\n\ngo 1.25.5\n\nrequire example.com/a v1.0.0\n")
	if err != nil || len(single.Requires) != 1 || single.Toolchain != "" {
		t.Errorf("got %+v, %v", single, err)
	}
	if _, err := parseGoMod("module m\n"); err == nil {
		t.Error("go.mod without a go line must fail")
	}
}

func TestSetGoLines(t *testing.T) {
	got := setGoLines(testGoMod, "1.27.0", "go1.27.3")
	if !strings.Contains(got, "\ngo 1.27.0\n\ntoolchain go1.27.3\n\nrequire (") {
		t.Errorf("replace:\n%s", got)
	}
	got = setGoLines("module m\n\ngo 1.25.5\n\nrequire example.com/a v1.0.0\n", "1.26", "go1.26.11")
	if got != "module m\n\ngo 1.26\n\ntoolchain go1.26.11\n\nrequire example.com/a v1.0.0\n" {
		t.Errorf("insert:\n%s", got)
	}
}

func TestGoModSkeleton(t *testing.T) {
	base, direct := goModSkeleton(testGoMod)
	if strings.Join(direct, " ") != "github.com/stretchr/testify golang.org/x/text" {
		t.Errorf("direct = %v", direct)
	}
	// Versions, the go and toolchain lines, and indirect requirements may change.
	updated := strings.NewReplacer("go 1.26\n", "go 1.26.0\n", "v1.11.1", "v1.12.1", "github.com/davecgh/go-spew v1.1.1 // indirect\n", "").Replace(testGoMod)
	if s, d := goModSkeleton(updated); s != base || strings.Join(d, " ") != strings.Join(direct, " ") {
		t.Errorf("allowed changes changed the skeleton")
	}
	for _, bad := range []string{
		testGoMod + "\nreplace example.com/a => ../a\n",
		strings.Replace(testGoMod, "module example.com/m", "module example.com/n", 1),
		strings.Replace(testGoMod, "golang.org/x/text v0.36.0", "golang.org/x/net v0.1.0", 1),
	} {
		s, d := goModSkeleton(bad)
		if s == base && strings.Join(d, " ") == strings.Join(direct, " ") {
			t.Errorf("not detected:\n%s", bad)
		}
	}
}

func TestParseGoSum(t *testing.T) {
	sums, err := parseGoSum("example.com/a v1.0.0 h1:aaa=\nexample.com/a v1.0.0/go.mod h1:bbb=\n")
	if err != nil || len(sums) != 2 || sums["example.com/a v1.0.0/go.mod"] != "h1:bbb=" {
		t.Fatalf("got %v, %v", sums, err)
	}
	if p, v := goSumModule("example.com/a v1.0.0/go.mod"); p != "example.com/a" || v != "v1.0.0" {
		t.Errorf("goSumModule = %s %s", p, v)
	}
	if err := unchangedChecksums(sums, map[string]string{"example.com/a v1.0.0": "h1:zzz="}, "Go"); err == nil {
		t.Error("a changed checksum must fail")
	}
	if err := unchangedChecksums(sums, map[string]string{"example.com/b v1.0.0": "h1:ccc="}, "Go"); err != nil {
		t.Errorf("added and removed checksums are fine: %v", err)
	}
}

const testAqua = `---
# yaml-language-server: $schema=https://raw.githubusercontent.com/aquaproj/aqua/v2.66.1/json-schema/aqua-yaml.json
checksum:
  enabled: true
  require_checksum: true
registries:
  - type: standard
    ref: v4.596.0
packages:
  - name: bufbuild/buf@v1.75.0
  - name: goreleaser/goreleaser@v2.20.3
`

func TestAqua(t *testing.T) {
	ref, pkgs, err := parseAqua(testAqua)
	if err != nil || ref != "v4.596.0" || len(pkgs) != 2 || pkgs[0] != (aquaPackage{"bufbuild/buf", "v1.75.0"}) {
		t.Fatalf("got %s %v %v", ref, pkgs, err)
	}
	updated := setAquaPackage(setAquaRegistry(setAquaSchema(testAqua, "v2.67.0"), "v4.600.0"), "bufbuild/buf", "v1.76.0")
	if !strings.Contains(updated, "aqua/v2.67.0/json-schema") || !strings.Contains(updated, "ref: v4.600.0") ||
		!strings.Contains(updated, "bufbuild/buf@v1.76.0\n") || !strings.Contains(updated, "goreleaser/goreleaser@v2.20.3") {
		t.Errorf("updated:\n%s", updated)
	}
	if maskAqua(updated) != maskAqua(testAqua) {
		t.Error("version changes must not change the mask")
	}
	// Only the versions change: not the final newline, nor blank lines.
	spaced := strings.Replace(testAqua, "ref: v4.596.0\n", "ref: v4.596.0\n\n", 1)
	got := setAquaPackage(setAquaRegistry(spaced, "v4.600.0"), "goreleaser/goreleaser", "v2.21.0")
	want := strings.NewReplacer("v4.596.0", "v4.600.0", "v2.20.3", "v2.21.0").Replace(spaced)
	if got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
	if maskAqua(strings.TrimSuffix(testAqua, "\n")) == maskAqua(testAqua) {
		t.Error("a removed final newline must change the mask")
	}
	if maskAqua(testAqua+"  - name: evil/tool@v1.0.0\n") == maskAqua(testAqua) {
		t.Error("a new package must change the mask")
	}
	if _, _, err := parseAqua(strings.Replace(testAqua, "require_checksum: true", "require_checksum: false", 1)); err == nil {
		t.Error("aqua.yaml must require checksums")
	}
	if _, _, err := parseAqua(testAqua + "  - name: kubernetes-sigs/kustomize@kustomize/v5.8.3\n  - name: x/y/z@v1.0.0\n"); err == nil {
		t.Error("a package not named owner/repo must fail")
	}
}

func TestSetupAqua(t *testing.T) {
	text := "#!/bin/bash\nset -eu\n\nAQUA_VERSION=v2.66.1\n\necho $AQUA_VERSION\n"
	v, err := parseSetupAqua(text)
	if err != nil || v != "v2.66.1" {
		t.Fatalf("got %s, %v", v, err)
	}
	updated := setSetupAqua(text, "v2.67.0")
	if !strings.Contains(updated, "AQUA_VERSION=v2.67.0\n") || maskSetupAqua(updated) != maskSetupAqua(text) {
		t.Errorf("updated:\n%s", updated)
	}
}

func TestParseAquaChecksums(t *testing.T) {
	sums, err := parseAquaChecksums(`{"checksums":[{"id":"a","checksum":"ABC","algorithm":"sha256"}]}`)
	if err != nil || sums["a"] != "sha256:ABC" {
		t.Errorf("got %v, %v", sums, err)
	}
}

func TestGenerated(t *testing.T) {
	if !generated("// Code generated by protoc-gen-go. DO NOT EDIT.\npackage x\n") || generated("package x\n") {
		t.Error("generated() is wrong")
	}
}
