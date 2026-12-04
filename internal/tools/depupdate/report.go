package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

type reportRow struct {
	Name     string
	From     string
	To       string
	Evidence evidence
	Note     string
}

type reportData struct {
	GoLineFrom, GoLineTo string
	Rows                 []reportRow
	Transitive           []reportRow
	Held                 []heldUpdate
	GoSumAdded           int
	GoSumRemoved         int
	AquaAdded            int
	AquaRemoved          int
	Generated            int
	Formatted            []string
	RunURL               string
}

// report describes the changes from base for the pull request.
func report(r repository, c *client, base string, held []heldUpdate, runURL string) (string, error) {
	files, err := r.changedFiles(base)
	if err != nil {
		return "", err
	}
	before, after := map[string]string{}, map[string]string{}
	for _, f := range []string{goModFile, goSumFile, aquaFile, aquaChecksumsFile, setupAquaFile} {
		if before[f], err = r.show(base, f); err != nil {
			return "", err
		}
		if after[f], err = r.read(f); err != nil {
			return "", err
		}
	}
	d := reportData{Held: held, RunURL: runURL}
	for _, f := range files {
		if strings.HasSuffix(f, ".pb.go") {
			d.Generated++
		}
		if strings.HasSuffix(f, ".proto") {
			d.Formatted = append(d.Formatted, f)
		}
	}

	oldMod, err := parseGoMod(before[goModFile])
	if err != nil {
		return "", err
	}
	newMod, err := parseGoMod(after[goModFile])
	if err != nil {
		return "", err
	}
	var releases []goRelease
	if oldMod.Go != newMod.Go || oldMod.Toolchain != newMod.Toolchain {
		if releases, err = c.goReleases(); err != nil {
			return "", err
		}
	}
	if oldMod.Go != newMod.Go {
		oldGo, _ := parseGoVersion(oldMod.Go)
		newGo, _ := parseGoVersion(newMod.Go)
		row := reportRow{Name: "go line", From: oldMod.Go, To: newMod.Go}
		if newGo.minor != oldGo.minor {
			// The policy raised the go line: the latest Go is the evidence.
			d.GoLineFrom, d.GoLineTo = oldMod.Go, newMod.Go
			p, err := selectGo(releases, oldGo, c.now)
			if err != nil {
				return "", err
			}
			row.Evidence = p.Latest.evidence(c.goDev)
			row.Note = fmt.Sprintf("Go 1.%d is the latest minor release", p.Latest.version.minor)
		} else {
			// The go command raised it within the minor release for a
			// dependency that requires a newer patch release.
			for _, rel := range releases {
				if rel.version.minor == newGo.minor && rel.version.patch == max(newGo.patch, 0) {
					row.Evidence = rel.evidence(c.goDev)
				}
			}
			row.Note = "a dependency requires it"
		}
		d.Rows = append(d.Rows, row)
	}
	if oldMod.Toolchain != newMod.Toolchain {
		row := reportRow{Name: "toolchain", From: oldMod.Toolchain, To: newMod.Toolchain}
		if droppedToolchain(oldMod, newMod) {
			row.To = "(removed)"
			row.Note = "the go line names the same Go, so the go command removed the line"
		}
		// A dropped line leaves the go line to name the release.
		tc, _ := parseGoVersion(newMod.Toolchain)
		if droppedToolchain(oldMod, newMod) {
			tc, _ = parseGoVersion(newMod.Go)
		}
		for _, rel := range releases {
			if rel.version == tc {
				row.Evidence = rel.evidence(c.goDev)
			}
		}
		d.Rows = append(d.Rows, row)
	}

	reported := map[string]bool{}
	for _, req := range newMod.direct() {
		old, _ := oldMod.find(req.Path)
		if old.Version == req.Version {
			continue
		}
		e, err := c.moduleEvidence(req.Path, req.Version)
		if err != nil {
			return "", err
		}
		d.Rows = append(d.Rows, reportRow{Name: req.Path, From: old.Version, To: req.Version, Evidence: e})
		reported[req.Path+" "+req.Version] = true
	}

	oldSums, err := parseGoSum(before[goSumFile])
	if err != nil {
		return "", err
	}
	newSums, err := parseGoSum(after[goSumFile])
	if err != nil {
		return "", err
	}
	oldVersions := map[string][]string{}
	for key := range oldSums {
		path, ver := goSumModule(key)
		oldVersions[path] = appendUnique(oldVersions[path], ver)
	}
	// The same versions verify checks: changed requirements, which may
	// already be in go.sum, and new go.sum entries.
	for _, m := range newModuleVersions(oldMod, newMod, oldSums, newSums) {
		if reported[m.Path+" "+m.Version] {
			continue
		}
		reported[m.Path+" "+m.Version] = true
		e, err := c.moduleEvidence(m.Path, m.Version)
		if err != nil {
			return "", err
		}
		// The old requirement, or else the versions go.sum had.
		sort.Strings(oldVersions[m.Path])
		from := strings.Join(oldVersions[m.Path], ", ")
		if old, ok := oldMod.find(m.Path); ok {
			from = old.Version
		}
		d.Transitive = append(d.Transitive, reportRow{Name: m.Path, From: from, To: m.Version, Evidence: e})
	}
	d.GoSumAdded = len(sortedNewKeys(oldSums, newSums))
	d.GoSumRemoved = len(sortedNewKeys(newSums, oldSums))

	oldPins, err := aquaPins(before[aquaFile], before[setupAquaFile])
	if err != nil {
		return "", err
	}
	newPins, err := aquaPins(after[aquaFile], after[setupAquaFile])
	if err != nil {
		return "", err
	}
	repos := make([]string, 0, len(newPins))
	for repo := range newPins {
		repos = append(repos, repo)
	}
	sort.Strings(repos)
	for _, repo := range repos {
		if oldPins[repo] == newPins[repo] {
			continue
		}
		rel, err := c.releaseByTag(repo, newPins[repo])
		if err != nil {
			return "", err
		}
		d.Rows = append(d.Rows, reportRow{Name: repo, From: oldPins[repo], To: newPins[repo], Evidence: rel.evidence()})
	}
	oldAqua, err := parseAquaChecksums(before[aquaChecksumsFile])
	if err != nil {
		return "", err
	}
	newAqua, err := parseAquaChecksums(after[aquaChecksumsFile])
	if err != nil {
		return "", err
	}
	d.AquaAdded = len(sortedNewKeys(oldAqua, newAqua))
	d.AquaRemoved = len(sortedNewKeys(newAqua, oldAqua))
	return renderReport(d), nil
}

func appendUnique(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

func published(e evidence) string {
	if e.Published.IsZero() {
		return "unknown"
	}
	if e.DateOnly {
		return e.Published.Format("2006-01-02")
	}
	return e.Published.UTC().Format(time.RFC3339)
}

func renderRows(b *strings.Builder, rows []reportRow) {
	b.WriteString("| Dependency | From | To | Published | Evidence |\n|---|---|---|---|---|\n")
	for _, r := range rows {
		source := r.Evidence.Source
		if r.Evidence.URL != "" {
			source = fmt.Sprintf("[%s](%s)", source, r.Evidence.URL)
		}
		if r.Note != "" {
			source += "; " + r.Note
		}
		from := r.From
		if from == "" {
			from = "(none)"
		}
		fmt.Fprintf(b, "| `%s` | %s | %s | %s | %s |\n", r.Name, from, r.To, published(r.Evidence), source)
	}
}

func renderReport(d reportData) string {
	var b strings.Builder
	b.WriteString("Monthly dependency updates selected by `internal/tools/depupdate`. Every new version was published at least 72 hours ago. ")
	b.WriteString("This pull request was created by GitHub Actions; review it like any other change.\n\n")
	if d.GoLineTo != "" {
		fmt.Fprintf(&b, "> [!IMPORTANT]\n> The go line changes from %s to %s. Users of this module need Go %s or later.\n\n", d.GoLineFrom, d.GoLineTo, d.GoLineTo)
	}
	if len(d.Rows) > 0 {
		b.WriteString("## Updates\n\n")
		renderRows(&b, d.Rows)
		b.WriteString("\n")
	}
	if len(d.Transitive) > 0 {
		b.WriteString("## Other new Go module versions\n\n")
		renderRows(&b, d.Transitive)
		b.WriteString("\n")
	}
	var fallbacks []string
	for _, r := range append(append([]reportRow{}, d.Rows...), d.Transitive...) {
		if r.Evidence.fallback() {
			fallbacks = append(fallbacks, fmt.Sprintf("`%s@%s` (%s)", r.Name, r.To, r.Evidence.Source))
		}
	}
	if len(fallbacks) > 0 {
		b.WriteString("## Fallback publication times\n\n")
		b.WriteString("These versions have no GitHub release, so their times come from a git tag, a commit, or the Go proxy. ")
		b.WriteString("Their authors can backdate those times, and a new tag can point to an old commit, so they do not prove 72 hours of public availability:\n\n")
		for _, f := range fallbacks {
			fmt.Fprintf(&b, "- %s\n", f)
		}
		b.WriteString("\n")
	}
	if len(d.Held) > 0 {
		b.WriteString("## Held updates\n\n")
		for _, h := range d.Held {
			fmt.Fprintf(&b, "- `%s@%s`: %s\n", h.Name, h.Version, h.Reason)
		}
		b.WriteString("\n")
	}
	b.WriteString("## Checksums, formatting and generated code\n\n")
	fmt.Fprintf(&b, "- go.sum: %d added, %d removed; no existing checksum changed\n", d.GoSumAdded, d.GoSumRemoved)
	fmt.Fprintf(&b, "- aqua-checksums.json: %d added, %d removed; no existing checksum changed, and new ones match the upstream release digests\n", d.AquaAdded, d.AquaRemoved)
	if len(d.Formatted) > 0 {
		fmt.Fprintf(&b, "- `.proto` files reformatted by `buf format`, with the same tokens and comment text: `%s`\n", strings.Join(d.Formatted, "`, `"))
	}
	fmt.Fprintf(&b, "- generated `*.pb.go` files: %d changed\n", d.Generated)
	if d.RunURL != "" {
		fmt.Fprintf(&b, "\nThe [preparation run](%s) has the test results and the held updates.\n", d.RunURL)
	}
	return b.String()
}
