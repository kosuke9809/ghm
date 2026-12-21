package commands

import (
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

// recipe is a common task as steps. A step names each ghm command it runs as
// `ghm ...`, and a recipe is shown only when ghm has every one of them.
type recipe struct {
	Name  string   `json:"name"`
	Steps []string `json:"steps"`
}

var recipes = []recipe{
	{"Open a pull request and answer Copilot's review", []string{
		"`ghm pr create --fill --reviewer copilot`",
		"`ghm wait review --from copilot --timeout 9m`; on exit 124, run it again",
		"`ghm review comments --json id,path,line,body`",
		"Fix what the comments ask for, commit, and `git push`",
		"`ghm review resolve <thread-id>` for each thread you fixed",
	}},
	{"Fix a pull request", []string{
		"`ghm pr context --json`",
		"Fix the failures, conflicts and threads it lists, commit, and `git push`",
		"`ghm wait ci --timeout 9m`; on exit 124, run it again",
	}},
	{"Take in the base branch", []string{
		"`ghm pr sync --push`",
		"On exit 7, resolve the conflicts it lists, `git add` the files, and run `ghm pr sync --push` again",
		"`ghm wait ci --timeout 9m`; on exit 124, run it again",
	}},
	{"Fix a pull request in a stack", []string{
		"`ghm pr context --json`",
		"Fix what it lists and commit",
		"`ghm stack rebase`",
		"`ghm stack submit`",
	}},
}

var ghmSpan = regexp.MustCompile("`ghm ([^`]*)`")

// commandsIn are the paths of the commands that the `ghm ...` spans in text
// run, and ok reports whether root has every one.
func commandsIn(root *cobra.Command, text string) (paths []string, ok bool) {
	for _, m := range ghmSpan.FindAllStringSubmatch(text, -1) {
		c, _, err := root.Find(strings.Fields(m[1]))
		if err != nil || !c.Runnable() || c == root {
			return nil, false
		}
		paths = append(paths, commandName(c))
	}
	return paths, true
}

// recipesOf are the recipes that root can run.
func recipesOf(root *cobra.Command) []recipe {
	var out []recipe
	for _, r := range recipes {
		if _, ok := commandsIn(root, strings.Join(r.Steps, "\n")); ok {
			out = append(out, r)
		}
	}
	return out
}
