package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
	"github.com/kosuke9809/ghm/internal/stack"
)

func newStackView(a *app) *cobra.Command {
	var short bool
	cmd := &cobra.Command{
		Use:   "view",
		Short: "Show the stack and the state of its pull requests",
		Long: "Show the stack of the current branch, top first: each branch with its pull request, and its last commit. The " +
			"pull request is the one recorded for the branch, or else the newest one from it, an open one first. A branch " +
			"that the branch below it has moved away from needs a rebase.\n\n" +
			"Exits 5 when the current branch is in no stack.",
		Example: "  ghm stack view\n  ghm stack view --short\n" +
			"  ghm stack view --json branches --jq '.branches[] | select(.needsRebase) | .name'",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	out := output.BindObject(cmd, stackViewFields)
	cmd.Flags().BoolVarP(&short, "short", "s", false, "Print one line for each branch")
	cmd.MarkFlagsMutuallyExclusive("short", "json")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		v, err := a.viewStack(cmd.Context())
		switch {
		case err != nil:
			return err
		case out.JSON():
			return out.Print(a.io, v)
		case short:
			v.printShort(a.io.Out)
		default:
			v.print(a.io.Out, a.cfg.Clock.Now())
		}
		return nil
	}
	return cmd
}

type stackView struct {
	stack    stack.Stack
	base     repo.Repo
	current  string
	branches []viewBranch
}

// viewBranch is a branch as stack view --json shows it, with the names that
// gh stack view --json gives.
type viewBranch struct {
	Name        string  `json:"name"`
	Head        string  `json:"head,omitempty"`
	Base        string  `json:"base,omitempty"`
	IsCurrent   bool    `json:"isCurrent"`
	IsMerged    bool    `json:"isMerged"`
	IsQueued    bool    `json:"isQueued"`
	NeedsRebase bool    `json:"needsRebase"`
	PR          *viewPR `json:"pr,omitempty"`
	tip         repo.Tip
}

// stackNumber is the number of the stack on GitHub, or null for a stack that
// is only local.
func stackNumber(s stack.Stack) any {
	if s.Number == 0 {
		return nil
	}
	return s.Number
}

var stackViewFields = []output.Field[stackView]{
	{Name: "number", Get: func(v stackView) any { return stackNumber(v.stack) }},
	{Name: "trunk", Get: func(v stackView) any { return v.stack.Trunk }},
	{Name: "currentBranch", Get: func(v stackView) any { return v.current }},
	{Name: "branches", Get: func(v stackView) any { return v.branches }},
}

func (a *app) viewStack(ctx context.Context) (stackView, error) {
	store, err := openStacks(ctx)
	if err != nil {
		return stackView{}, err
	}
	f, err := store.Read()
	if err != nil {
		return stackView{}, err
	}
	current, err := currentStackBranch(ctx)
	if err != nil {
		return stackView{}, err
	}
	s, err := stackOf(f, current)
	if err != nil {
		return stackView{}, err
	}
	v := stackView{stack: *s, current: current}
	v.stack.Branches = slices.Clone(s.Branches)
	tips, err := repo.Tips(ctx, append(s.Names(), s.Trunk))
	if err != nil {
		return stackView{}, err
	}
	var prs map[string]stackPR
	if v.base, prs, err = a.stackPRs(ctx, &v.stack); err != nil {
		return stackView{}, err
	}
	for i := range v.stack.Branches {
		b := &v.stack.Branches[i]
		pr, ok := prs[b.Name]
		b.Merged = b.Merged || ok && pr.State == "MERGED"
		vb := viewBranch{Name: b.Name, Head: tips[b.Name].OID, Base: b.Base, IsCurrent: b.Name == current, IsMerged: b.Merged,
			IsQueued: ok && pr.IsInMergeQueue, tip: tips[b.Name]}
		if ok {
			vb.PR = &pr.viewPR
		}
		if below := tips[v.stack.Below(i)].OID; !b.Merged && vb.Head != "" && below != "" {
			vb.NeedsRebase = !repo.IsAncestor(ctx, below, vb.Head)
		}
		v.branches = append(v.branches, vb)
	}
	return v, nil
}

// stackPR is the pull request of a branch of a stack, as GraphQL gives it.
type stackPR struct {
	viewPR
	IsInMergeQueue bool   `json:"isInMergeQueue"`
	ID             string `json:"id"`
	BaseRefName    string `json:"baseRefName"`
	HeadRefOid     string `json:"headRefOid"`
}

// viewPR is a pull request as stack view --json shows it.
type viewPR struct {
	Number  int    `json:"number"`
	URL     string `json:"url"`
	State   string `json:"state"`
	IsDraft bool   `json:"isDraft"`
}

const stackPRFields = "number url state isDraft isInMergeQueue id baseRefName headRefOid"

// stackPRs finds the pull request of each branch of s on the base repository:
// the one recorded for it, or else the newest one from it, an open one first,
// as gh does for a branch. Without a GitHub remote there are none.
func (a *app) stackPRs(ctx context.Context, s *stack.Stack) (repo.Repo, map[string]stackPR, error) {
	base, c, err := a.baseClient(ctx, repo.Repo{})
	if errors.Is(err, repo.ErrNoGitHubRemote) {
		return repo.Repo{}, nil, nil
	}
	if err != nil {
		return repo.Repo{}, nil, err
	}
	vars := map[string]any{"owner": base.Owner, "repo": base.Name}
	params, fields := "", ""
	for i, b := range s.Branches {
		alias := fmt.Sprintf("b%d", i)
		if b.PullRequest > 0 {
			fields += fmt.Sprintf(" %s:pullRequest(number:%d){%s}", alias, b.PullRequest, stackPRFields)
			continue
		}
		vars[alias] = b.Name
		params += ",$" + alias + ":String!"
		fields += " " + alias + ":pullRequests(headRefName:$" + alias +
			",first:10,orderBy:{field:CREATED_AT,direction:DESC}){nodes{" + stackPRFields + "}}"
	}
	data, err := aliased(ctx, c, params, fields, vars)
	if err != nil {
		return base, nil, err
	}
	prs := map[string]stackPR{}
	for i, b := range s.Branches {
		raw := data[fmt.Sprintf("b%d", i)]
		var found []stackPR
		if b.PullRequest > 0 {
			var pr *stackPR
			err = json.Unmarshal(raw, &pr)
			if pr != nil {
				found = append(found, *pr)
			}
		} else {
			var list connection[stackPR]
			err = json.Unmarshal(raw, &list)
			found = list.Nodes
		}
		if err != nil {
			return base, nil, err
		}
		if j := slices.IndexFunc(found, func(pr stackPR) bool { return pr.State == "OPEN" }); j >= 0 {
			prs[b.Name] = found[j]
		} else if len(found) > 0 {
			prs[b.Name] = found[0]
		}
	}
	return base, prs, nil
}

// prText is the pull request of b for a person to read.
func (b viewBranch) prText() string {
	if b.PR == nil {
		return ""
	}
	state := strings.ToLower(b.PR.State)
	switch {
	case b.IsQueued:
		state = "queued"
	case b.PR.IsDraft && b.PR.State == "OPEN":
		state = "draft"
	}
	return fmt.Sprintf("#%d %s", b.PR.Number, state)
}

func (v stackView) print(w io.Writer, now time.Time) {
	if v.stack.Number > 0 {
		fmt.Fprintf(w, "stack #%d", v.stack.Number)
		if v.base != (repo.Repo{}) {
			fmt.Fprintf(w, "  https://github.com/%s/stack/%d", v.base, v.stack.Number)
		}
		fmt.Fprint(w, "\n\n")
	}
	for i := len(v.branches) - 1; i >= 0; i-- {
		b := v.branches[i]
		line := []string{"○", b.Name}
		if b.IsCurrent {
			line = []string{"●", b.Name + " (current)"}
		}
		for _, part := range []string{b.prText(), rebaseText(b)} {
			if part != "" {
				line = append(line, part)
			}
		}
		if b.PR != nil {
			line = append(line, " "+output.OneLine(b.PR.URL))
		}
		fmt.Fprintln(w, strings.Join(line, " "))
		if b.tip.OID != "" {
			fmt.Fprintf(w, "│ %.7s · %s\n│ %s\n", b.tip.OID, ago(now, b.tip.Time), output.OneLine(b.tip.Subject))
		} else {
			fmt.Fprintln(w, "│ no such branch here")
		}
		fmt.Fprintln(w, "│")
	}
	fmt.Fprintf(w, "└ %s\n", v.stack.Trunk)
}

func rebaseText(b viewBranch) string {
	if b.NeedsRebase {
		return "· needs a rebase"
	}
	return ""
}

// printShort prints a line for each branch, as gh stack view --short does:
// ✓ for a merged pull request, ◎ for a queued one, ⚠ for a branch that needs a
// rebase, and ○ for an open pull request.
func (v stackView) printShort(w io.Writer) {
	if v.stack.Number > 0 {
		fmt.Fprintf(w, "stack #%d\n", v.stack.Number)
	}
	for i := len(v.branches) - 1; i >= 0; i-- {
		b := v.branches[i]
		line := "├ " + b.Name
		if b.IsCurrent {
			line = "» " + b.Name
		}
		switch {
		case b.IsMerged:
			line += " ✓"
		case b.IsQueued:
			line += " ◎"
		case b.NeedsRebase:
			line += " ⚠"
		case b.PR != nil:
			line += " ○"
		}
		if b.PR != nil {
			line += fmt.Sprintf(" #%d", b.PR.Number)
		}
		if b.IsCurrent {
			line += " (current)"
		}
		fmt.Fprintln(w, line)
	}
	fmt.Fprintf(w, "└ %s\n", v.stack.Trunk)
}

// ago is how long before now t was, for a person to read.
func ago(now, t time.Time) string {
	d := now.Sub(t)
	for _, unit := range []struct {
		name string
		size time.Duration
	}{{"month", 30 * 24 * time.Hour}, {"day", 24 * time.Hour}, {"hour", time.Hour}, {"minute", time.Minute}} {
		if n := int(d / unit.size); n >= 1 {
			if n > 1 {
				return fmt.Sprintf("%d %ss ago", n, unit.name)
			}
			return "1 " + unit.name + " ago"
		}
	}
	return "just now"
}
