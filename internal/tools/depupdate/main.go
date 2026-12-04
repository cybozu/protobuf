// Command depupdate updates the dependencies of this repository under a
// release-age policy. The monthly dependency update workflow runs it; see
// README.md in this directory.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

const usage = `Usage: depupdate COMMAND [ARGS]

Monthly updates (run from the repository root):
  plan                  print the updates the policy allows now
  stage                 write the selected versions to go.mod, aqua.yaml and scripts/setup-aqua.sh
  finish                after activating the staged Go toolchain: update Go modules,
                        refresh aqua checksums, and regenerate code
  verify BASE_SHA       check the changes from BASE_SHA against the policy
  report BASE_SHA       print the pull request description for the changes from BASE_SHA
  check                 report whether an update pull request is open (GitHub Actions)
  publish BASE_SHA PATCH
                        open the update pull request (GitHub Actions)

GitHub Actions pins (for interactive maintenance):
  actions plan          select eligible updates of the actions in .github
  actions apply REPO... rewrite the pins of the named, planned repositories
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "depupdate:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	r := repository{root: "."}
	c := newClient()
	switch cmd := args[0]; {
	case cmd == "plan" && len(args) == 1:
		sel, err := plan(r, c)
		if err != nil {
			return err
		}
		if err := r.saveSelection("plan.json", sel); err != nil {
			return err
		}
		return printJSON(sel)
	case cmd == "stage" && len(args) == 1:
		sel, err := stage(r, c)
		if err != nil {
			return err
		}
		return printJSON(sel)
	case cmd == "finish" && len(args) == 1:
		sel, err := finish(r, c, r.runner())
		if err != nil {
			return err
		}
		return printJSON(sel)
	case cmd == "verify" && len(args) == 2:
		return verify(r, c, args[1])
	case cmd == "report" && len(args) == 2:
		var held []heldUpdate
		if sel, err := r.loadSelection("staged.json"); err == nil {
			held = sel.Held
		}
		body, err := report(r, c, args[1], held, runURL())
		if err != nil {
			return err
		}
		fmt.Print(body)
		return nil
	case cmd == "check" && len(args) == 1:
		pending, err := pendingUpdate(c, os.Getenv("GITHUB_REPOSITORY"))
		if err != nil {
			return err
		}
		if pending != nil {
			fmt.Println("An update pull request is open:", pending.HTMLURL)
		} else {
			fmt.Println("No update pull request is open.")
		}
		return githubOutput("pending", fmt.Sprint(pending != nil))
	case cmd == "publish" && len(args) == 3:
		branch := fmt.Sprintf("%s%s-%s", branchPrefix, os.Getenv("GITHUB_RUN_ID"), os.Getenv("GITHUB_RUN_ATTEMPT"))
		msg, err := publish(r, c, r.runner(), os.Getenv("GITHUB_REPOSITORY"), args[1], branch, args[2], runURL())
		if err != nil {
			return err
		}
		fmt.Println(msg)
		return nil
	case cmd == "actions" && len(args) == 2 && args[1] == "plan":
		p, err := planActions(r, c)
		if err != nil {
			return err
		}
		if err := saveActionPlan(r.root, "plan", p, "GitHub Actions update plan"); err != nil {
			return err
		}
		fmt.Print(renderActionPlan(p, "GitHub Actions update plan"))
		return nil
	case cmd == "actions" && len(args) >= 3 && args[1] == "apply":
		p, err := applyActions(r, c, args[2:])
		if err != nil {
			return err
		}
		fmt.Print(renderActionPlan(p, "Applied GitHub Actions updates"))
		return nil
	}
	return errors.New(usage)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func runURL() string {
	server, repo, id := os.Getenv("GITHUB_SERVER_URL"), os.Getenv("GITHUB_REPOSITORY"), os.Getenv("GITHUB_RUN_ID")
	if server == "" || repo == "" || id == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s/actions/runs/%s", server, repo, id)
}

func githubOutput(key, value string) error {
	path := os.Getenv("GITHUB_OUTPUT")
	if path == "" {
		return nil
	}
	if strings.ContainsAny(value, "\r\n") {
		return errors.New("multi-line outputs are not supported")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "%s=%s\n", key, value)
	return err
}
