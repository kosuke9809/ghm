package commands

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/go-github/v93/github"
	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
	"github.com/kosuke9809/ghm/internal/stack"
)

func newStackUnstack(a *app) *cobra.Command {
	var local bool
	cmd := &cobra.Command{
		Use:     "unstack [<stack-number>]",
		Aliases: []string{"delete"},
		Short:   "Unstack a stack on GitHub and forget it here",
		Long: "Take the pull requests of the current stack, or of the stack with the number given, out of their stack on " +
			"GitHub, and forget the local stack. GitHub keeps the merged and queued ones in it. The pull requests and the " +
			"branches stay. With --local, only forget the local stack.\n\n" +
			"Exits 5 when there is no such stack; 9 when GitHub can take none out (kind unstack_refused).",
		Example:     "  ghm stack unstack --yes\n  ghm stack unstack 7 --yes\n  ghm stack unstack --local",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryIrreversible, asksLaterKey: ""},
	}
	out := output.BindObject(cmd, unstackedFields)
	cmd.Flags().BoolVar(&local, "local", false, "Only forget the local stack, and leave GitHub's")
	_ = cmd.Flags().SetAnnotation("local", categoryKey, []string{categoryLocalWrite})
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		number := 0
		if len(args) > 0 {
			var err error
			if number, err = strconv.Atoi(strings.TrimPrefix(args[0], "#")); err != nil || number < 1 {
				return output.UsageError(fmt.Sprintf("%q is not the number of a stack", args[0]), "")
			}
		}
		done, err := a.unstack(cmd.Context(), number, local)
		switch {
		case err != nil:
			return err
		case a.dryRun:
			return nil
		case out.JSON():
			return out.Print(a.io, done)
		}
		fmt.Fprint(a.io.Out, done)
		return nil
	}
	return cmd
}

// unstacked is what stack unstack did. remaining is nil when it did not ask
// GitHub.
type unstacked struct {
	number    int
	branches  []string
	remaining []int
	missing   bool
}

var unstackedFields = []output.Field[unstacked]{
	{Name: "number", Get: func(d unstacked) any {
		if d.number == 0 {
			return nil
		}
		return d.number
	}},
	{Name: "branches", Get: func(d unstacked) any { return append([]string{}, d.branches...) }},
	{Name: "remaining", Get: func(d unstacked) any { return d.remaining }},
}

func (d unstacked) String() string {
	var b strings.Builder
	switch {
	case d.missing: // the warning on stderr said so
	case len(d.remaining) > 0:
		fmt.Fprintf(&b, "unstacked #%d on GitHub, which keeps %v, merged or queued\n", d.number, d.remaining)
	case d.remaining != nil:
		fmt.Fprintf(&b, "unstacked #%d on GitHub\n", d.number)
	case d.number != 0:
		fmt.Fprintf(&b, "left stack #%d on GitHub as it is\n", d.number)
	}
	if d.branches != nil {
		fmt.Fprintf(&b, "forgot the local stack of %s\n", strings.Join(d.branches, ", "))
	}
	return b.String()
}

// unstack unstacks stack number, or without one the stack of the current
// branch, on GitHub unless local, and forgets the local stack.
func (a *app) unstack(ctx context.Context, number int, local bool) (unstacked, error) {
	store, err := openStacks(ctx)
	if err != nil {
		return unstacked{}, err
	}
	var done unstacked
	err = a.changeStacks(ctx, store, func(f *stack.File) error {
		done = unstacked{number: number}
		s := f.Numbered(number)
		if number == 0 {
			current, err := currentStackBranch(ctx)
			if err == nil {
				s, err = stackOf(f, current)
			}
			if err != nil {
				return err
			}
			done.number = s.Number
		}
		what := fmt.Sprintf("stack #%d on GitHub", done.number)
		switch {
		case s == nil && local:
			return &output.Error{Code: output.NotFound, Kind: "not_found",
				Message: fmt.Sprintf("no local stack has the number %d", number), Hint: "leave out --local to unstack it on GitHub"}
		case s != nil && (local || s.Number == 0):
			what = "the local stack " + stackName(s)
		case s != nil:
			what = fmt.Sprintf("stack #%d on GitHub, and forget the local stack %s", s.Number, s)
		}
		if err := a.consent("Unstack " + what + "."); err != nil {
			return err
		}
		if !local && done.number != 0 {
			if err := a.unstackOnGitHub(ctx, &done, s != nil); err != nil {
				return err
			}
		}
		if s != nil {
			done.branches = s.Names()
			f.Remove(s)
		}
		return nil
	})
	return done, err
}

// unstackOnGitHub unstacks done.number. When that stack is gone, it fails
// unless the local stack is still there to forget.
func (a *app) unstackOnGitHub(ctx context.Context, done *unstacked, tracked bool) error {
	base, c, err := a.baseClient(ctx, repo.Repo{})
	if err != nil {
		return err
	}
	a.log.Repo, a.log.Target = base.String(), fmt.Sprintf("stack #%d", done.number)
	r := request{Method: http.MethodPost, Path: fmt.Sprintf("repos/%s/stacks/%d/unstack", base, done.number),
		Header: http.Header{"X-Github-Api-Version": {asyncMergeVersion}}}
	var kept github.PullRequestStackMinimal
	_, err = a.retryConflict(ctx, func() (*github.Response, error) { return a.send(ctx, c, r, &kept) })
	switch {
	case isStatus(err, http.StatusNotFound) && tracked:
		done.missing = true
		fmt.Fprintf(a.io.Err, "warning: stack #%d is not on GitHub; forgetting the local stack\n", done.number)
		return nil
	case isStatus(err, http.StatusNotFound):
		return &output.Error{Code: output.NotFound, Kind: "not_found", Message: fmt.Sprintf("stack #%d is not on %s", done.number, base)}
	case isStatus(err, http.StatusUnprocessableEntity):
		return &output.Error{Code: output.Unmet, Kind: "unstack_refused", Message: "GitHub refused to unstack: " + apiMessage(err)}
	case err != nil:
		return err
	}
	done.remaining = []int{}
	for _, pr := range kept.PullRequests {
		done.remaining = append(done.remaining, pr.Number)
	}
	return nil
}
