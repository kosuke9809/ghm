package commands

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/kosuke9809/ghm/internal/repo"
)

// operation is one step that --dry-run holds back: a request or a gitCommand.
// It marshals as one of the plan's operations.
type operation interface {
	// print prints the step for a person to read.
	print(w io.Writer) error
}

func (r request) print(w io.Writer) error {
	fmt.Fprintln(w, r.Method, r.Path)
	if r.Body == nil {
		return nil
	}
	return writeJSON(w, r.Body, "  ")
}

// gitCommand is a git command to run. Note says what the command does not.
type gitCommand struct {
	Command []string `json:"command"`
	Note    string   `json:"note,omitempty"`
}

// print prints c as a line for a shell, with the note as a comment.
func (c gitCommand) print(w io.Writer) error {
	line := shellLine(c.Command...)
	if c.Note != "" {
		line += "  # " + c.Note
	}
	_, err := fmt.Fprintln(w, line)
	return err
}

// git runs a git command that changes the repository, or with --dry-run adds
// it to the plan.
func (a *app) git(ctx context.Context, args ...string) (string, error) {
	if a.dryRun {
		a.plan = append(a.plan, gitCommand{Command: append([]string{"git"}, args...)})
		return "", nil
	}
	if a.unconfirmed {
		return "", errUnconfirmed
	}
	return repo.Run(ctx, args...)
}

// printPlan prints the plan, as {"operations":[...]} when asJSON is set, with
// a "summary" when there is one.
func (a *app) printPlan(asJSON bool) error {
	if asJSON {
		return writeJSON(a.io.Out, struct {
			Operations []operation  `json:"operations"`
			Summary    fmt.Stringer `json:"summary,omitempty"`
		}{append([]operation{}, a.plan...), a.planSummary}, "")
	}
	if a.planSummary != nil {
		fmt.Fprintln(a.io.Out, a.planSummary)
	}
	if len(a.plan) == 0 {
		fmt.Fprintln(a.io.Out, cmp.Or(a.idle, "nothing to send"))
	}
	for _, op := range a.plan {
		if err := op.print(a.io.Out); err != nil {
			return err
		}
	}
	return nil
}

// shellLine is a command that a shell runs with exactly words.
func shellLine(words ...string) string {
	quoted := make([]string, len(words))
	for i, word := range words {
		quoted[i] = shellQuote(word)
	}
	return strings.Join(quoted, " ")
}

var shellSafe = regexp.MustCompile(`^[\w@%+=:,./-]+$`)

// shellQuote makes s one word for a shell. The name of a pull request's
// branch is its author's choice, and $(...) is a valid one.
func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
