package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type actionRef struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Path    string `json:"path"`
	SHA     string `json:"sha"`
	Version string `json:"version"`
}

func (a actionRef) repo() string {
	parts := strings.SplitN(a.Path, "/", 3)
	return parts[0] + "/" + parts[1]
}

var usesRE = regexp.MustCompile(`^(\s*-?\s*uses:\s*)([^\s@#]+)@([^\s#]+)(?:\s+#\s*(\S+))?\s*$`)

// usesValueRE finds every uses key, to reject what usesRE cannot parse.
var usesValueRE = regexp.MustCompile(`^\s*-?\s*uses:\s*(\S+)`)

// actionFiles lists workflows and local action definitions.
func actionFiles(root string) ([]string, error) {
	var files []string
	for _, pattern := range []string{".github/workflows/*.yaml", ".github/workflows/*.yml"} {
		m, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return nil, err
		}
		files = append(files, m...)
	}
	actions := filepath.Join(root, ".github/actions")
	err := filepath.WalkDir(actions, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && path == actions {
				return filepath.SkipDir
			}
			return err
		}
		if name := d.Name(); !d.IsDir() && (name == "action.yaml" || name == "action.yml") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i, f := range files {
		if files[i], err = filepath.Rel(root, f); err != nil {
			return nil, err
		}
	}
	sort.Strings(files)
	return files, nil
}

// parseActionRefs finds the remote actions a file uses. Each must be pinned
// to a commit SHA with its version in a comment.
func parseActionRefs(file, text string) ([]actionRef, error) {
	var refs []actionRef
	for i, line := range strings.Split(text, "\n") {
		u := usesValueRE.FindStringSubmatch(line)
		if u == nil {
			continue
		}
		if v := strings.Trim(u[1], `"'`); strings.HasPrefix(v, "./") || strings.HasPrefix(v, "docker://") {
			continue
		}
		m := usesRE.FindStringSubmatch(line)
		if m == nil {
			return nil, fmt.Errorf("%s:%d: cannot parse %q", file, i+1, strings.TrimSpace(line))
		}
		path := strings.Trim(m[2], `"'`)
		if strings.Count(path, "/") < 1 {
			return nil, fmt.Errorf("%s:%d: unexpected action %q", file, i+1, path)
		}
		if !shaRE.MatchString(m[3]) {
			return nil, fmt.Errorf("%s:%d: %s must be pinned to a commit SHA", file, i+1, path)
		}
		if _, ok := parseVersion(m[4]); !ok || !strings.HasPrefix(m[4], "v") {
			return nil, fmt.Errorf("%s:%d: %s needs its version in a comment, such as # v1.2.3", file, i+1, path)
		}
		refs = append(refs, actionRef{File: file, Line: i + 1, Path: path, SHA: m[3], Version: m[4]})
	}
	return refs, nil
}

type actionCandidate struct {
	Repo      string      `json:"repo"`
	From      string      `json:"from"`
	FromSHA   string      `json:"from_sha"`
	To        string      `json:"to"`
	ToSHA     string      `json:"to_sha"`
	Published time.Time   `json:"published"`
	URL       string      `json:"url"`
	Refs      []actionRef `json:"refs"`
}

type actionPlan struct {
	Generated  time.Time         `json:"generated"`
	Sources    map[string]string `json:"sources"`
	Candidates []actionCandidate `json:"candidates"`
	Held       []heldUpdate      `json:"held"`
}

func actionsDir(root string) string {
	return filepath.Join(root, workDir, "actions")
}

func hashText(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

// inventoryActions reads every action reference, grouped by repository.
func inventoryActions(r repository) (map[string][]actionRef, map[string]string, error) {
	files, err := actionFiles(r.root)
	if err != nil {
		return nil, nil, err
	}
	groups := map[string][]actionRef{}
	sources := map[string]string{}
	for _, f := range files {
		text, err := r.read(f)
		if err != nil {
			return nil, nil, err
		}
		sources[f] = hashText(text)
		refs, err := parseActionRefs(f, text)
		if err != nil {
			return nil, nil, err
		}
		for _, ref := range refs {
			groups[ref.repo()] = append(groups[ref.repo()], ref)
		}
	}
	return groups, sources, nil
}

// planActions selects the newest eligible release of every action. Unlike
// the monthly updates, it crosses major versions: a person reviews them.
func planActions(r repository, c *client) (actionPlan, error) {
	groups, sources, err := inventoryActions(r)
	if err != nil {
		return actionPlan{}, err
	}
	p := actionPlan{Generated: c.now, Sources: sources}
	repos := make([]string, 0, len(groups))
	for repo := range groups {
		repos = append(repos, repo)
	}
	sort.Strings(repos)
	for _, repo := range repos {
		refs := groups[repo]
		for _, ref := range refs[1:] {
			if ref.SHA != refs[0].SHA || ref.Version != refs[0].Version {
				return p, fmt.Errorf("%s is pinned to different versions: %s:%d and %s:%d", repo, refs[0].File, refs[0].Line, ref.File, ref.Line)
			}
		}
		sha, err := c.tagCommit(repo, refs[0].Version)
		if err != nil {
			return p, err
		}
		if sha != refs[0].SHA {
			return p, fmt.Errorf("%s@%s is %s, not the pinned %s: the tag moved or the comment is wrong", repo, refs[0].Version, sha, refs[0].SHA)
		}
		releases, err := c.releases(repo, refs[0].Version)
		if err != nil {
			return p, err
		}
		selected, held := selectRelease(releases, refs[0].Version, true, c.now)
		if held != nil {
			held.Name = repo
			p.Held = append(p.Held, *held)
		}
		if selected == nil {
			continue
		}
		toSHA, err := c.tagCommit(repo, selected.TagName)
		if err != nil {
			return p, err
		}
		p.Candidates = append(p.Candidates, actionCandidate{
			Repo: repo, From: refs[0].Version, FromSHA: refs[0].SHA,
			To: selected.TagName, ToSHA: toSHA,
			Published: selected.evidence().Published, URL: selected.HTMLURL, Refs: refs,
		})
	}
	return p, nil
}

func renderActionPlan(p actionPlan, title string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s\n\nChecked at %s with the 72-hour release embargo.\n\n", title, p.Generated.Format(time.RFC3339))
	if len(p.Candidates) == 0 {
		b.WriteString("No eligible updates.\n")
	} else {
		b.WriteString("| Action | From | To | Published | Uses |\n|---|---|---|---|---|\n")
		for _, c := range p.Candidates {
			var at []string
			for _, ref := range c.Refs {
				at = append(at, fmt.Sprintf("%s:%d", ref.File, ref.Line))
			}
			fmt.Fprintf(&b, "| `%s` | %s `%s` | [%s](%s) `%s` | %s | %s |\n", c.Repo, c.From, c.FromSHA[:12], c.To, c.URL, c.ToSHA[:12], c.Published.Format(time.RFC3339), strings.Join(at, ", "))
		}
	}
	if len(p.Held) > 0 {
		b.WriteString("\nHeld:\n\n")
		for _, h := range p.Held {
			fmt.Fprintf(&b, "- `%s@%s`: %s\n", h.Name, h.Version, h.Reason)
		}
	}
	return b.String()
}

func saveActionPlan(root, name string, p actionPlan, title string) error {
	dir := actionsDir(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name+".md"), []byte(renderActionPlan(p, title)), 0o644)
}

// applyActions rewrites the pins of the named repositories as planned. It
// refuses a plan whose source files changed, and checks the releases and
// tags again before writing.
func applyActions(r repository, c *client, repos []string) (actionPlan, error) {
	var p actionPlan
	data, err := os.ReadFile(filepath.Join(actionsDir(r.root), "plan.json"))
	if err != nil {
		return p, fmt.Errorf("run actions plan first: %w", err)
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, err
	}
	_, sources, err := inventoryActions(r)
	if err != nil {
		return p, err
	}
	if len(sources) != len(p.Sources) {
		return p, fmt.Errorf("the workflow files changed since the plan; plan again")
	}
	for f, h := range sources {
		if p.Sources[f] != h {
			return p, fmt.Errorf("%s changed since the plan; plan again", f)
		}
	}
	applied := actionPlan{Generated: c.now, Sources: p.Sources}
	named := map[string]bool{}
	for _, repo := range repos {
		if named[repo] {
			continue
		}
		named[repo] = true
		var cand *actionCandidate
		for i := range p.Candidates {
			if p.Candidates[i].Repo == repo {
				cand = &p.Candidates[i]
			}
		}
		if cand == nil {
			return p, fmt.Errorf("%s has no planned update", repo)
		}
		rel, err := c.releaseByTag(repo, cand.To)
		if err != nil {
			return p, err
		}
		if err := rel.evidence().check(c.now); err != nil {
			return p, fmt.Errorf("%s: %w", repo, err)
		}
		if sha, err := c.tagCommit(repo, cand.From); err != nil {
			return p, err
		} else if sha != cand.FromSHA {
			return p, fmt.Errorf("%s@%s moved from %s to %s since the plan", repo, cand.From, cand.FromSHA, sha)
		}
		if sha, err := c.tagCommit(repo, cand.To); err != nil {
			return p, err
		} else if sha != cand.ToSHA {
			return p, fmt.Errorf("%s@%s moved from %s to %s since the plan", repo, cand.To, cand.ToSHA, sha)
		}
		applied.Candidates = append(applied.Candidates, *cand)
	}
	// Rewrite every file in memory first, so that a failure changes nothing.
	updated := map[string]string{}
	for _, f := range sortedKeys(sources) {
		text, err := r.read(f)
		if err != nil {
			return p, err
		}
		lines := strings.Split(text, "\n")
		for _, cand := range applied.Candidates {
			for _, ref := range cand.Refs {
				if ref.File != f {
					continue
				}
				// The pin as plan parsed it, whatever the spacing around #.
				m := usesRE.FindStringSubmatch(lines[ref.Line-1])
				if m == nil || strings.Trim(m[2], `"'`) != ref.Path || m[3] != cand.FromSHA || m[4] != cand.From {
					return p, fmt.Errorf("%s:%d does not pin %s@%s # %s as planned", f, ref.Line, ref.Path, cand.FromSHA, cand.From)
				}
				lines[ref.Line-1] = fmt.Sprintf("%s%s@%s # %s", m[1], m[2], cand.ToSHA, cand.To)
			}
		}
		if text2 := strings.Join(lines, "\n"); text2 != text {
			updated[f] = text2
		}
	}
	for _, f := range sortedKeys(updated) {
		if err := r.write(f, updated[f]); err != nil {
			return p, err
		}
	}
	return applied, saveActionPlan(r.root, "applied", applied, "Applied GitHub Actions updates")
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
