package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// workDir holds the updater's state and reports. It is ignored by git.
const workDir = ".depupdate"

const (
	kindGo           = "go"
	kindToolchain    = "toolchain"
	kindModule       = "module"
	kindAqua         = "aqua"
	kindAquaRegistry = "aqua-registry"
	kindAquaPackage  = "aqua-package"
)

type update struct {
	Kind     string   `json:"kind"`
	Name     string   `json:"name"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	Evidence evidence `json:"evidence"`
}

type heldUpdate struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Reason  string `json:"reason"`
}

type selection struct {
	Generated time.Time    `json:"generated"`
	Updates   []update     `json:"updates"`
	Held      []heldUpdate `json:"held"`
}

type repository struct {
	root string
}

func (r repository) read(file string) (string, error) {
	data, err := os.ReadFile(filepath.Join(r.root, file))
	return string(data), err
}

func (r repository) write(file, text string) error {
	path := filepath.Join(r.root, file)
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), info.Mode().Perm())
}

// runner runs a command in the repository root.
type runner func(name string, args ...string) error

func (r repository) runner() runner {
	return func(name string, args ...string) error {
		cmd := exec.Command(name, args...)
		cmd.Dir = r.root
		cmd.Stdout = os.Stderr
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s %v: %w", name, args, err)
		}
		return nil
	}
}

func (r repository) saveSelection(file string, sel selection) error {
	dir := filepath.Join(r.root, workDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(sel, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, file), append(data, '\n'), 0o644)
}

func (r repository) loadSelection(file string) (selection, error) {
	var sel selection
	data, err := os.ReadFile(filepath.Join(r.root, workDir, file))
	if err != nil {
		return sel, err
	}
	return sel, json.Unmarshal(data, &sel)
}

// plan selects the updates the policy allows now.
func plan(r repository, c *client) (selection, error) {
	sel := selection{Generated: c.now}
	text, err := r.read(goModFile)
	if err != nil {
		return sel, err
	}
	mod, err := parseGoMod(text)
	if err != nil {
		return sel, err
	}

	if err := planGo(&sel, mod, c); err != nil {
		return sel, err
	}
	for _, req := range mod.direct() {
		if err := planModule(&sel, req, c); err != nil {
			return sel, err
		}
	}
	if err := planAqua(&sel, r, c); err != nil {
		return sel, err
	}
	return sel, nil
}

func planGo(sel *selection, mod goMod, c *client) error {
	current, ok := parseGoVersion(mod.Go)
	if !ok {
		return fmt.Errorf("go.mod: unsupported go line %q", mod.Go)
	}
	releases, err := c.goReleases()
	if err != nil {
		return err
	}
	p, err := selectGo(releases, current, c.now)
	if err != nil {
		return err
	}
	if p.GoLine.compare(current) != 0 {
		sel.Updates = append(sel.Updates, update{Kind: kindGo, Name: "go line", From: mod.Go, To: p.GoLine.String(), Evidence: p.Latest.evidence(c.goDev)})
	}
	if mod.Toolchain != "" {
		tc, ok := parseGoVersion(mod.Toolchain)
		if !ok || tc.patch < 0 {
			return fmt.Errorf("go.mod: unsupported toolchain line %q", mod.Toolchain)
		}
		if tc.compare(p.Toolchain.version) >= 0 {
			return nil
		}
	} else if current.compare(p.Toolchain.version) >= 0 {
		// The go line selects the Go release, after the go command dropped
		// a toolchain line equal to it.
		return nil
	}
	sel.Updates = append(sel.Updates, update{Kind: kindToolchain, Name: "toolchain", From: mod.Toolchain, To: "go" + p.Toolchain.version.String(), Evidence: p.Toolchain.evidence(c.goDev)})
	return nil
}

func planModule(sel *selection, req requirement, c *client) error {
	if _, ok := parseVersion(req.Version); !ok {
		sel.Held = append(sel.Held, heldUpdate{Name: req.Path, Version: req.Version, Reason: "the current version is not a stable version"})
		return nil
	}
	versions, err := c.moduleVersions(req.Path)
	if err != nil {
		return err
	}
	cur, _ := parseVersion(req.Version)
	incompatible := strings.HasSuffix(req.Version, "+incompatible")
	held := false
	for _, v := range versions {
		if compareVersions(v, req.Version) <= 0 {
			break
		}
		// A v2+ module without a go.mod has +incompatible versions in the
		// same module path; like a new major version, it is a breaking change.
		if pv, _ := parseVersion(v); pv.major != cur.major || strings.HasSuffix(v, "+incompatible") != incompatible {
			if !held {
				sel.Held = append(sel.Held, heldUpdate{Name: req.Path, Version: v, Reason: "a new major version needs a manual update"})
				held = true
			}
			continue
		}
		e, err := c.moduleEvidence(req.Path, v)
		if err != nil {
			return err
		}
		if err := e.check(c.now); err != nil {
			if !held {
				sel.Held = append(sel.Held, heldUpdate{Name: req.Path, Version: v, Reason: err.Error()})
				held = true
			}
			continue
		}
		sel.Updates = append(sel.Updates, update{Kind: kindModule, Name: req.Path, From: req.Version, To: v, Evidence: e})
		return nil
	}
	return nil
}

func planAqua(sel *selection, r repository, c *client) error {
	setup, err := r.read(setupAquaFile)
	if err != nil {
		return err
	}
	aquaVersion, err := parseSetupAqua(setup)
	if err != nil {
		return err
	}
	text, err := r.read(aquaFile)
	if err != nil {
		return err
	}
	registry, pkgs, err := parseAqua(text)
	if err != nil {
		return err
	}
	type item struct{ kind, name, repo, current string }
	items := []item{{kindAqua, aquaRepo, aquaRepo, aquaVersion}, {kindAquaRegistry, aquaRegistryRepo, aquaRegistryRepo, registry}}
	for _, p := range pkgs {
		items = append(items, item{kindAquaPackage, p.Name, p.Name, p.Version})
	}
	for _, it := range items {
		releases, err := c.releases(it.repo, it.current)
		if err != nil {
			return err
		}
		selected, held := selectRelease(releases, it.current, false, c.now)
		if held != nil {
			held.Name = it.name
			sel.Held = append(sel.Held, *held)
		}
		if selected != nil {
			sel.Updates = append(sel.Updates, update{Kind: it.kind, Name: it.name, From: it.current, To: selected.TagName, Evidence: selected.evidence()})
		}
	}
	return nil
}

// stage writes the selected versions without running package managers.
// The selected Go toolchain must be activated before finish.
func stage(r repository, c *client) (selection, error) {
	sel, err := plan(r, c)
	if err != nil {
		return sel, err
	}
	mod, err := r.read(goModFile)
	if err != nil {
		return sel, err
	}
	parsed, err := parseGoMod(mod)
	if err != nil {
		return sel, err
	}
	aqua, err := r.read(aquaFile)
	if err != nil {
		return sel, err
	}
	setup, err := r.read(setupAquaFile)
	if err != nil {
		return sel, err
	}
	goLine, toolchain := parsed.Go, parsed.Toolchain
	for _, u := range sel.Updates {
		switch u.Kind {
		case kindGo:
			goLine = u.To
		case kindToolchain:
			toolchain = u.To
		case kindAqua:
			setup = setSetupAqua(setup, u.To)
			aqua = setAquaSchema(aqua, u.To)
		case kindAquaRegistry:
			aqua = setAquaRegistry(aqua, u.To)
		case kindAquaPackage:
			aqua = setAquaPackage(aqua, u.Name, u.To)
		}
	}
	if goLine != parsed.Go || toolchain != parsed.Toolchain {
		mod = setGoLines(mod, goLine, toolchain)
	}
	for file, text := range map[string]string{goModFile: mod, aquaFile: aqua, setupAquaFile: setup} {
		if err := r.write(file, text); err != nil {
			return sel, err
		}
	}
	return sel, r.saveSelection("staged.json", sel)
}

// finish applies the staged module updates, refreshes the aqua checksums
// and regenerates code. A module update that needs a newer Go than the go
// line, or brings a dependency version still under embargo, is held back.
func finish(r repository, c *client, run runner) (selection, error) {
	sel, err := r.loadSelection("staged.json")
	if err != nil {
		return sel, fmt.Errorf("run stage first: %w", err)
	}
	var kept []update
	aquaChanged := false
	for _, u := range sel.Updates {
		switch u.Kind {
		case kindModule:
			held, err := updateModule(r, c, run, u)
			if err != nil {
				return sel, err
			}
			if held != nil {
				fmt.Fprintf(os.Stderr, "Held %s@%s: %s\n", held.Name, held.Version, held.Reason)
				sel.Held = append(sel.Held, *held)
				continue
			}
		case kindAqua, kindAquaRegistry, kindAquaPackage:
			aquaChanged = true
		}
		kept = append(kept, u)
	}
	sel.Updates = kept
	if aquaChanged {
		// aqua refuses to install a package until its checksum is recorded.
		if err := run("./"+setupAquaFile, "--update-checksum"); err != nil {
			return sel, err
		}
	}
	if err := run("make", "all"); err != nil {
		return sel, err
	}
	if err := run("go", "mod", "tidy"); err != nil {
		return sel, err
	}
	return sel, r.saveSelection("staged.json", sel)
}

func updateModule(r repository, c *client, run runner, u update) (*heldUpdate, error) {
	savedMod, err := r.read(goModFile)
	if err != nil {
		return nil, err
	}
	savedSum, err := r.read(goSumFile)
	if err != nil {
		return nil, err
	}
	before, err := parseGoMod(savedMod)
	if err != nil {
		return nil, err
	}
	// An earlier update may have raised this module already.
	if cur, ok := before.find(u.Name); ok {
		if _, stable := parseVersion(cur.Version); stable && compareVersions(cur.Version, u.To) >= 0 {
			return nil, nil
		}
	}
	hold := func(reason string) (*heldUpdate, error) {
		if err := r.write(goModFile, savedMod); err != nil {
			return nil, err
		}
		if err := r.write(goSumFile, savedSum); err != nil {
			return nil, err
		}
		return &heldUpdate{Name: u.Name, Version: u.To, Reason: reason}, nil
	}
	if err := run("go", "get", u.Name+"@"+u.To); err != nil {
		return hold("go get failed; see the workflow log")
	}
	if err := run("go", "mod", "tidy"); err != nil {
		return hold("go mod tidy failed; see the workflow log")
	}
	text, err := r.read(goModFile)
	if err != nil {
		return nil, err
	}
	after, err := parseGoMod(text)
	if err != nil {
		return nil, err
	}
	bg, _ := parseGoVersion(before.Go)
	ag, ok := parseGoVersion(after.Go)
	if !ok || ag.minor != bg.minor {
		return hold(fmt.Sprintf("it needs go %s, above the go line %s", after.Go, before.Go))
	}
	if after.Go != before.Go && ag.patch >= 0 {
		releases, err := c.goReleases()
		if err != nil {
			return nil, err
		}
		if err := eligibleGo(releases, ag, c.now, c.goDev); err != nil {
			return hold(fmt.Sprintf("it needs go %s: %v", after.Go, err))
		}
	}
	if after.Toolchain != before.Toolchain && !droppedToolchain(before, after) {
		return hold(fmt.Sprintf("it changed the toolchain line to %s", after.Toolchain))
	}
	oldSums, err := parseGoSum(savedSum)
	if err != nil {
		return nil, err
	}
	sumText, err := r.read(goSumFile)
	if err != nil {
		return nil, err
	}
	newSums, err := parseGoSum(sumText)
	if err != nil {
		return nil, err
	}
	if err := unchangedChecksums(oldSums, newSums, "Go"); err != nil {
		return nil, err
	}
	for _, m := range newModuleVersions(before, after, oldSums, newSums) {
		e, err := c.moduleEvidence(m.Path, m.Version)
		if errors.Is(err, errNotFound) {
			return hold(fmt.Sprintf("no publication time for %s@%s", m.Path, m.Version))
		}
		if err != nil {
			return nil, err
		}
		if err := e.check(c.now); err != nil {
			return hold(fmt.Sprintf("dependency %s: %v", m.Path, err))
		}
	}
	return nil, nil
}
