package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
)

func (r repository) git(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = r.root
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return "", fmt.Errorf("git %v: %w: %s", args, err, exitErr.Stderr)
		}
		return "", fmt.Errorf("git %v: %w", args, err)
	}
	return string(out), nil
}

// show reads a file at a commit.
func (r repository) show(commit, file string) (string, error) {
	return r.git("show", commit+":"+file)
}

var baseRE = regexp.MustCompile(`^[0-9a-f]{40}$`)

// changedFiles lists the files that differ from base. Only changes to
// existing regular files are allowed.
func (r repository) changedFiles(base string) ([]string, error) {
	if !baseRE.MatchString(base) {
		return nil, errors.New("the base must be a full commit SHA")
	}
	untracked, err := r.git("ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(untracked) != "" {
		return nil, fmt.Errorf("untracked files: %s", strings.Join(strings.Fields(untracked), ", "))
	}
	raw, err := r.git("diff", "--raw", "--no-renames", base, "--")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if line == "" {
			continue
		}
		meta, file, ok := strings.Cut(line, "\t")
		f := strings.Fields(strings.TrimPrefix(meta, ":"))
		if !ok || len(f) != 5 || f[4] != "M" || f[0] != f[1] || (f[1] != "100644" && f[1] != "100755") {
			return nil, fmt.Errorf("updates can only modify regular files: %s", line)
		}
		files = append(files, file)
	}
	return files, nil
}

func sortedNewKeys(before, after map[string]string) []string {
	var keys []string
	for k := range after {
		if _, ok := before[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// checkScope fails when a change is outside what the updater may change.
func checkScope(files []string, before, after map[string]string) error {
	changed := map[string]bool{}
	for _, f := range files {
		changed[f] = true
	}
	for _, f := range files {
		b, a := before[f], after[f]
		switch {
		case f == goModFile:
			bs, bd := goModSkeleton(b)
			as, ad := goModSkeleton(a)
			if bs != as {
				return errors.New("go.mod changed outside the go, toolchain and require lines")
			}
			if strings.Join(bd, " ") != strings.Join(ad, " ") {
				return errors.New("go.mod changed the set of direct requirements")
			}
		case f == goSumFile:
			if !changed[goModFile] {
				return errors.New("go.sum can change only with go.mod")
			}
		case f == aquaFile:
			if maskAqua(b) != maskAqua(a) {
				return errors.New("aqua.yaml changed outside versions")
			}
		case f == aquaChecksumsFile:
			if !changed[aquaFile] && !changed[setupAquaFile] {
				return errors.New("aqua-checksums.json can change only with aqua.yaml or scripts/setup-aqua.sh")
			}
		case f == setupAquaFile:
			if maskSetupAqua(b) != maskSetupAqua(a) {
				return errors.New("scripts/setup-aqua.sh changed outside AQUA_VERSION")
			}
		case strings.HasSuffix(f, ".pb.go"):
			if !generated(b) || !generated(a) {
				return fmt.Errorf("%s is not generated code", f)
			}
		case strings.HasSuffix(f, ".proto"):
			// A new buf may format protos differently; nothing else may change.
			if err := formatOnly(b, a); err != nil {
				return fmt.Errorf("%s changed beyond formatting: %w", f, err)
			}
		default:
			return fmt.Errorf("updates cannot change %s", f)
		}
	}
	return nil
}

// verify checks the working tree against base: the scope of the changes,
// the age of every new version, unchanged checksums, and the checksums of
// new aqua downloads.
func verify(r repository, c *client, base string) error {
	files, err := r.changedFiles(base)
	if err != nil {
		return err
	}
	before, after := map[string]string{}, map[string]string{}
	for _, f := range append([]string{goModFile, goSumFile, aquaFile, aquaChecksumsFile, setupAquaFile}, files...) {
		if before[f], err = r.show(base, f); err != nil {
			return err
		}
		if after[f], err = r.read(f); err != nil {
			return err
		}
	}
	if err := checkScope(files, before, after); err != nil {
		return err
	}
	if err := verifyGo(c, before, after); err != nil {
		return err
	}
	if err := verifyAqua(c, before, after); err != nil {
		return err
	}
	fmt.Println("Dependency policy passed.")
	return nil
}

// eligibleGo fails unless v is a release in the Go release history that is
// out of the embargo.
func eligibleGo(releases []goRelease, v goVersion, now time.Time, goDev string) error {
	for _, rel := range releases {
		if rel.version == v {
			return rel.evidence(goDev).check(now)
		}
	}
	return fmt.Errorf("go%s is not in the Go release history", v)
}

func verifyGo(c *client, before, after map[string]string) error {
	oldMod, err := parseGoMod(before[goModFile])
	if err != nil {
		return err
	}
	newMod, err := parseGoMod(after[goModFile])
	if err != nil {
		return err
	}
	oldGo, _ := parseGoVersion(oldMod.Go)
	newGo, ok := parseGoVersion(newMod.Go)
	if !ok {
		return fmt.Errorf("unsupported go line %s", newMod.Go)
	}
	if oldMod.Go != newMod.Go || oldMod.Toolchain != newMod.Toolchain {
		if newGo.compare(oldGo) < 0 {
			return fmt.Errorf("the go line cannot go down from %s to %s", oldMod.Go, newMod.Go)
		}
		releases, err := c.goReleases()
		if err != nil {
			return err
		}
		p, err := selectGo(releases, oldGo, c.now)
		if err != nil {
			return err
		}
		if newGo.minor > p.GoLine.minor {
			return fmt.Errorf("the go line %s is above the policy, 1.%d", newMod.Go, p.GoLine.minor)
		}
		if oldMod.Go != newMod.Go && newGo.patch >= 0 {
			if err := eligibleGo(releases, newGo, c.now, c.goDev); err != nil {
				return fmt.Errorf("go line: %w", err)
			}
		}
		if oldMod.Toolchain != newMod.Toolchain && !droppedToolchain(oldMod, newMod) {
			if newMod.Toolchain == "" {
				return errors.New("the toolchain line cannot be removed")
			}
			tc, ok := parseGoVersion(newMod.Toolchain)
			if !ok || tc.patch < 0 {
				return fmt.Errorf("unsupported toolchain %s", newMod.Toolchain)
			}
			if old, ok := parseGoVersion(oldMod.Toolchain); ok && tc.compare(old) < 0 {
				return fmt.Errorf("the toolchain cannot go down from %s to %s", oldMod.Toolchain, newMod.Toolchain)
			}
			if tc.minor != newGo.minor {
				return fmt.Errorf("the toolchain %s is not a release of the go line's Go 1.%d", newMod.Toolchain, newGo.minor)
			}
			if err := eligibleGo(releases, tc, c.now, c.goDev); err != nil {
				return fmt.Errorf("toolchain: %w", err)
			}
		}
	}
	if tc, ok := parseGoVersion(newMod.Toolchain); ok && tc.compare(newGo) < 0 {
		return fmt.Errorf("the toolchain %s is below the go line %s", newMod.Toolchain, newMod.Go)
	}

	oldSums, err := parseGoSum(before[goSumFile])
	if err != nil {
		return err
	}
	newSums, err := parseGoSum(after[goSumFile])
	if err != nil {
		return err
	}
	if err := unchangedChecksums(oldSums, newSums, "Go"); err != nil {
		return err
	}
	for _, m := range newModuleVersions(oldMod, newMod, oldSums, newSums) {
		e, err := c.moduleEvidence(m.Path, m.Version)
		if err != nil {
			return fmt.Errorf("%s@%s: %w", m.Path, m.Version, err)
		}
		if err := e.check(c.now); err != nil {
			return fmt.Errorf("%s: %w", m.Path, err)
		}
	}
	return nil
}

// newModuleVersions lists the module versions a change brings: new or
// changed requirements, which need no new go.sum entry, and new go.sum
// entries.
func newModuleVersions(oldMod, newMod goMod, oldSums, newSums map[string]string) []requirement {
	var list []requirement
	seen := map[string]bool{}
	add := func(path, ver string) {
		if !seen[path+"@"+ver] {
			seen[path+"@"+ver] = true
			list = append(list, requirement{Path: path, Version: ver})
		}
	}
	for _, req := range newMod.Requires {
		if old, ok := oldMod.find(req.Path); !ok || old.Version != req.Version {
			add(req.Path, req.Version)
		}
	}
	for _, key := range sortedNewKeys(oldSums, newSums) {
		add(goSumModule(key))
	}
	return list
}

// aquaPins maps each GitHub repository aqua uses to its pinned version.
func aquaPins(aquaText, setupText string) (map[string]string, error) {
	aquaVersion, err := parseSetupAqua(setupText)
	if err != nil {
		return nil, err
	}
	registry, pkgs, err := parseAqua(aquaText)
	if err != nil {
		return nil, err
	}
	pins := map[string]string{aquaRepo: aquaVersion, aquaRegistryRepo: registry}
	for _, p := range pkgs {
		pins[p.Name] = p.Version
	}
	return pins, nil
}

var (
	aquaReleaseIDRE  = regexp.MustCompile(`^github_release/github\.com/([^/]+/[^/]+)/(.+)/([^/]+)$`)
	aquaRegistryIDRE = regexp.MustCompile(`^registries/github_content/github\.com/aquaproj/aqua-registry/([^/]+)/registry\.yaml$`)
)

func verifyAqua(c *client, before, after map[string]string) error {
	oldPins, err := aquaPins(before[aquaFile], before[setupAquaFile])
	if err != nil {
		return err
	}
	newPins, err := aquaPins(after[aquaFile], after[setupAquaFile])
	if err != nil {
		return err
	}
	for repo, ver := range newPins {
		old := oldPins[repo]
		if old == ver {
			continue
		}
		ov, ok1 := parseVersion(old)
		nv, ok2 := parseVersion(ver)
		if !ok1 || !ok2 || nv.compare(ov) <= 0 || nv.major != ov.major {
			return fmt.Errorf("%s: %s to %s is not an update within the major version", repo, old, ver)
		}
		rel, err := c.releaseByTag(repo, ver)
		if err != nil {
			return fmt.Errorf("%s@%s: %w", repo, ver, err)
		}
		if err := rel.evidence().check(c.now); err != nil {
			return fmt.Errorf("%s: %w", repo, err)
		}
	}

	oldSums, err := parseAquaChecksums(before[aquaChecksumsFile])
	if err != nil {
		return err
	}
	newSums, err := parseAquaChecksums(after[aquaChecksumsFile])
	if err != nil {
		return err
	}
	if err := unchangedChecksums(oldSums, newSums, "aqua"); err != nil {
		return err
	}
	for _, id := range sortedNewKeys(oldSums, newSums) {
		if err := verifyAquaChecksum(c, id, newSums[id], newPins); err != nil {
			return err
		}
	}
	return nil
}

func verifyAquaChecksum(c *client, id, sum string, pins map[string]string) error {
	algorithm, checksum, _ := strings.Cut(sum, ":")
	if algorithm != "sha256" || !regexp.MustCompile(`^[0-9a-fA-F]{64}$`).MatchString(checksum) {
		return fmt.Errorf("invalid aqua checksum: %s", id)
	}
	var expected string
	if m := aquaReleaseIDRE.FindStringSubmatch(id); m != nil {
		repo, tag, asset := m[1], m[2], m[3]
		if pins[repo] != tag {
			return fmt.Errorf("unexpected aqua artifact: %s", id)
		}
		rel, err := c.releaseByTag(repo, tag)
		if err != nil {
			return fmt.Errorf("%s: %w", id, err)
		}
		for _, a := range rel.Assets {
			if a.Name != asset {
				continue
			}
			if d, ok := strings.CutPrefix(a.Digest, "sha256:"); ok {
				expected = d
			} else if expected, err = c.downloadSHA256(a.BrowserDownloadURL); err != nil {
				return err
			}
		}
	} else if m := aquaRegistryIDRE.FindStringSubmatch(id); m != nil {
		if pins[aquaRegistryRepo] != m[1] {
			return fmt.Errorf("unexpected aqua registry checksum: %s", id)
		}
		raw, err := c.githubRaw(aquaRegistryRepo, "registry.yaml", m[1])
		if err != nil {
			return err
		}
		h := sha256.Sum256(raw)
		expected = hex.EncodeToString(h[:])
	} else {
		return fmt.Errorf("unexpected aqua checksum: %s", id)
	}
	if !strings.EqualFold(expected, checksum) {
		return fmt.Errorf("aqua checksum mismatch: %s", id)
	}
	return nil
}
