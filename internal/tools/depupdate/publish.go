package main

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// branchPrefix starts the name of every update branch.
const branchPrefix = "deps/monthly-"

// prTitle is the title and commit message of update pull requests.
const prTitle = "Monthly dependency updates"

var (
	repoNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$`)
	branchRE   = regexp.MustCompile(`^deps/monthly-\d+-\d+$`)
)

type ghPull struct {
	HTMLURL string `json:"html_url"`
	Head    struct {
		Ref  string `json:"ref"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

// pendingUpdate returns the open update pull request, if any.
func pendingUpdate(c *client, repo string) (*ghPull, error) {
	if !repoNameRE.MatchString(repo) {
		return nil, fmt.Errorf("invalid repository: %q", repo)
	}
	for page := 1; ; page++ {
		var pulls []ghPull
		if err := c.github(fmt.Sprintf("repos/%s/pulls?state=open&base=main&per_page=100&page=%d", repo, page), &pulls); err != nil {
			return nil, err
		}
		for i, p := range pulls {
			if p.Head.Repo != nil && p.Head.Repo.FullName == repo && strings.HasPrefix(p.Head.Ref, branchPrefix) && p.Base.Ref == "main" {
				return &pulls[i], nil
			}
		}
		if len(pulls) < 100 {
			return nil, nil
		}
	}
}

// publish applies the tested patch to base, verifies it again, pushes it to
// a new branch, opens a draft pull request, and starts CI on the branch.
// It runs no package manager and no test: those ran without write access.
func publish(r repository, c *client, run runner, repo, base, branch, patch, runURL string) (string, error) {
	if !baseRE.MatchString(base) || !branchRE.MatchString(branch) {
		return "", errors.New("invalid base or branch")
	}
	if pending, err := pendingUpdate(c, repo); err != nil {
		return "", err
	} else if pending != nil {
		return "An update pull request is already open: " + pending.HTMLURL, nil
	}
	head, err := r.git("rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(head) != base {
		return "", errors.New("the checkout is not the tested base")
	}
	if err := run("git", "apply", "--check", patch); err != nil {
		return "", err
	}
	if err := run("git", "apply", patch); err != nil {
		return "", err
	}
	if err := verify(r, c, base); err != nil {
		return "", err
	}
	files, err := r.changedFiles(base)
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "The patch changes nothing.", nil
	}
	body, err := report(r, c, base, nil, runURL)
	if err != nil {
		return "", err
	}
	if err := run("git", "switch", "-c", branch); err != nil {
		return "", err
	}
	if err := run("git", append([]string{"add", "--"}, files...)...); err != nil {
		return "", err
	}
	if err := run("git",
		"-c", "user.name=github-actions[bot]",
		"-c", "user.email=41898282+github-actions[bot]@users.noreply.github.com",
		"-c", "core.hooksPath=/dev/null",
		"commit", "-m", prTitle); err != nil {
		return "", err
	}
	// A new branch: never overwrite an existing one or a reviewer's edits.
	if err := run("git", "push", "origin", "HEAD:refs/heads/"+branch); err != nil {
		return "", err
	}
	var pr struct {
		HTMLURL string `json:"html_url"`
	}
	if err := c.githubAPIRequest("POST", fmt.Sprintf("repos/%s/pulls", repo), map[string]any{
		"title": prTitle,
		"head":  branch,
		"base":  "main",
		"draft": true,
		"body":  body,
	}, &pr); err != nil {
		return "", err
	}
	// Pushes and pull requests made with GITHUB_TOKEN start no workflow.
	if err := c.githubAPIRequest("POST", fmt.Sprintf("repos/%s/actions/workflows/ci.yaml/dispatches", repo), map[string]any{"ref": branch}, nil); err != nil {
		return "", fmt.Errorf("created %s, but could not start CI: %w", pr.HTMLURL, err)
	}
	return "Created " + pr.HTMLURL, nil
}
