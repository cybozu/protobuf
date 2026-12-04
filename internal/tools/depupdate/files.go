package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Files the updater reads and changes, relative to the repository root.
const (
	goModFile         = "go.mod"
	goSumFile         = "go.sum"
	aquaFile          = "aqua.yaml"
	aquaChecksumsFile = "aqua-checksums.json"
	setupAquaFile     = "scripts/setup-aqua.sh"
)

// Repositories of aqua itself and of its standard registry.
const (
	aquaRepo         = "aquaproj/aqua"
	aquaRegistryRepo = "aquaproj/aqua-registry"
)

type requirement struct {
	Path     string
	Version  string
	Indirect bool
}

type goMod struct {
	Go        string
	Toolchain string
	Requires  []requirement
}

// droppedToolchain reports whether the go command removed the toolchain line
// of before because it equals the go line of after, which then selects the
// same Go.
func droppedToolchain(before, after goMod) bool {
	return before.Toolchain != "" && after.Toolchain == "" && before.Toolchain == "go"+after.Go
}

func (m goMod) direct() []requirement {
	var result []requirement
	for _, r := range m.Requires {
		if !r.Indirect {
			result = append(result, r)
		}
	}
	return result
}

func (m goMod) find(path string) (requirement, bool) {
	for _, r := range m.Requires {
		if r.Path == path {
			return r, true
		}
	}
	return requirement{}, false
}

var (
	goLineRE        = regexp.MustCompile(`(?m)^go (\S+)\n`)
	toolchainLineRE = regexp.MustCompile(`(?m)^toolchain go(\S+)\n`)
	requireLineRE   = regexp.MustCompile(`^(\S+)\s+(\S+)(\s*//\s*indirect)?\s*$`)
)

// parseGoMod reads the go and toolchain lines and the requirements. The go
// command writes go.mod in a canonical form, which is all this reads.
func parseGoMod(text string) (goMod, error) {
	var m goMod
	if g := goLineRE.FindStringSubmatch(text); g != nil {
		m.Go = g[1]
	}
	if t := toolchainLineRE.FindStringSubmatch(text); t != nil {
		m.Toolchain = "go" + t[1]
	}
	inBlock := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		var spec string
		switch {
		case line == "require (":
			inBlock = true
			continue
		case inBlock && line == ")":
			inBlock = false
			continue
		case inBlock:
			spec = line
		case strings.HasPrefix(line, "require "):
			spec = strings.TrimPrefix(line, "require ")
		default:
			continue
		}
		if spec == "" || strings.HasPrefix(spec, "//") {
			continue
		}
		r := requireLineRE.FindStringSubmatch(spec)
		if r == nil {
			return goMod{}, fmt.Errorf("go.mod: cannot parse requirement %q", spec)
		}
		m.Requires = append(m.Requires, requirement{Path: r[1], Version: r[2], Indirect: r[3] != ""})
	}
	if m.Go == "" {
		return goMod{}, fmt.Errorf("go.mod has no go line")
	}
	return m, nil
}

// setGoLines rewrites the go line and adds or replaces the toolchain line.
func setGoLines(text, goLine, toolchain string) string {
	text = goLineRE.ReplaceAllString(text, "go "+goLine+"\n")
	if toolchainLineRE.MatchString(text) {
		return toolchainLineRE.ReplaceAllString(text, "toolchain "+toolchain+"\n")
	}
	loc := goLineRE.FindStringIndex(text)
	return text[:loc[1]] + "\ntoolchain " + toolchain + "\n" + text[loc[1]:]
}

// goModSkeleton removes what the updater may change from go.mod: the go and
// toolchain lines, and requirements. It returns the rest with blank lines
// removed, and the sorted paths of the direct requirements.
func goModSkeleton(text string) (string, []string) {
	var rest, direct []string
	inBlock := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			continue
		case trimmed == "require (":
			inBlock = true
			continue
		case inBlock && trimmed == ")":
			inBlock = false
			continue
		case inBlock || strings.HasPrefix(trimmed, "require "):
			spec := strings.TrimPrefix(trimmed, "require ")
			if r := requireLineRE.FindStringSubmatch(spec); r != nil {
				if r[3] == "" {
					direct = append(direct, r[1])
				}
				continue
			}
		case strings.HasPrefix(trimmed, "go ") || strings.HasPrefix(trimmed, "toolchain "):
			continue
		}
		rest = append(rest, trimmed)
	}
	sort.Strings(direct)
	return strings.Join(rest, "\n"), direct
}

// parseGoSum maps "path version" (version may end with /go.mod) to hashes.
func parseGoSum(text string) (map[string]string, error) {
	sums := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) != 3 {
			return nil, fmt.Errorf("go.sum: cannot parse %q", line)
		}
		sums[f[0]+" "+f[1]] = f[2]
	}
	return sums, nil
}

// goSumModule returns the module path and version of a go.sum key.
func goSumModule(key string) (string, string) {
	path, ver, _ := strings.Cut(key, " ")
	return path, strings.TrimSuffix(ver, "/go.mod")
}

type aquaPackage struct {
	Name    string
	Version string
}

var (
	// [ \t], not \s: under (?m), \s would take the line breaks around a match.
	aquaRegistryRE = regexp.MustCompile(`(?m)^([ \t]+ref:[ \t]*)(\S+)[ \t]*$`)
	aquaPackageRE  = regexp.MustCompile(`(?m)^([ \t]*- name:[ \t]*)([\w.-]+/[\w.-]+)@(\S+)[ \t]*$`)
	aquaSchemaRE   = regexp.MustCompile(`(aquaproj/aqua/)(v\d+\.\d+\.\d+)(/json-schema/)`)
	aquaChecksumRE = regexp.MustCompile(`(?m)^([ \t]+require_checksum:[ \t]*)true[ \t]*$`)
	setupAquaRE    = regexp.MustCompile(`(?m)^(AQUA_VERSION=)(\S+)$`)
)

// parseAqua reads the standard registry ref and the packages of aqua.yaml.
// Packages must be named owner/repo after their GitHub repository.
func parseAqua(text string) (string, []aquaPackage, error) {
	refs := aquaRegistryRE.FindAllStringSubmatch(text, -1)
	if len(refs) != 1 {
		return "", nil, fmt.Errorf("aqua.yaml must have exactly one registry ref")
	}
	if !aquaChecksumRE.MatchString(text) {
		return "", nil, fmt.Errorf("aqua.yaml must set require_checksum: true")
	}
	var pkgs []aquaPackage
	for _, m := range aquaPackageRE.FindAllStringSubmatch(text, -1) {
		pkgs = append(pkgs, aquaPackage{Name: m[2], Version: m[3]})
	}
	if strings.Count(text, "- name:") != len(pkgs) {
		return "", nil, fmt.Errorf("aqua.yaml has a package that is not owner/repo@version")
	}
	return refs[0][2], pkgs, nil
}

func setAquaRegistry(text, ref string) string {
	return aquaRegistryRE.ReplaceAllString(text, "${1}"+ref)
}

func setAquaPackage(text, name, ver string) string {
	return aquaPackageRE.ReplaceAllStringFunc(text, func(line string) string {
		m := aquaPackageRE.FindStringSubmatch(line)
		if m[2] != name {
			return line
		}
		return m[1] + name + "@" + ver
	})
}

func setAquaSchema(text, aquaVersion string) string {
	return aquaSchemaRE.ReplaceAllString(text, "${1}"+aquaVersion+"${3}")
}

// maskAqua hides the versions the updater may change.
func maskAqua(text string) string {
	text = aquaRegistryRE.ReplaceAllString(text, "${1}VERSION")
	text = aquaPackageRE.ReplaceAllString(text, "${1}${2}@VERSION")
	return aquaSchemaRE.ReplaceAllString(text, "${1}VERSION${3}")
}

func parseSetupAqua(text string) (string, error) {
	m := setupAquaRE.FindAllStringSubmatch(text, -1)
	if len(m) != 1 {
		return "", fmt.Errorf("%s must set AQUA_VERSION exactly once", setupAquaFile)
	}
	return m[0][2], nil
}

func setSetupAqua(text, ver string) string {
	return setupAquaRE.ReplaceAllString(text, "${1}"+ver)
}

func maskSetupAqua(text string) string {
	return setupAquaRE.ReplaceAllString(text, "${1}VERSION")
}

// parseAquaChecksums maps checksum IDs to "algorithm:checksum".
func parseAquaChecksums(text string) (map[string]string, error) {
	var data struct {
		Checksums []struct {
			ID        string `json:"id"`
			Checksum  string `json:"checksum"`
			Algorithm string `json:"algorithm"`
		} `json:"checksums"`
	}
	if err := json.Unmarshal([]byte(text), &data); err != nil {
		return nil, fmt.Errorf("%s: %w", aquaChecksumsFile, err)
	}
	sums := map[string]string{}
	for _, c := range data.Checksums {
		sums[c.ID] = c.Algorithm + ":" + c.Checksum
	}
	return sums, nil
}

// unchangedChecksums fails when a checksum present before has another value.
func unchangedChecksums(before, after map[string]string, kind string) error {
	for key, sum := range before {
		if next, ok := after[key]; ok && next != sum {
			return fmt.Errorf("%s checksum changed: %s", kind, key)
		}
	}
	return nil
}

// generated reports whether a Go file is generated code.
func generated(text string) bool {
	return regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.$`).MatchString(text)
}
