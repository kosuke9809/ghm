package commands

import (
	"bufio"
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

func newRepo(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "repo",
		Short:   "Manage the base repository",
		Example: "  ghm repo set-default owner/repo\n  ghm repo set-default --view",
	}
	cmd.AddCommand(newSetDefault(a))
	return cmd
}

func newSetDefault(a *app) *cobra.Command {
	var view, unset, dryRun bool
	cmd := &cobra.Command{
		Use:   "set-default [<owner/repo>]",
		Short: "Record the base repository for this git repository",
		Long: "Record the base repository, the repository ghm reads and writes pull requests and issues in, " +
			"as git config ghm.base-repo of this git repository.\n\n" +
			"With a repository, check that it exists on GitHub, then record it. Without one, choose among " +
			"the GitHub remotes; that needs a terminal.",
		Example: "  ghm repo set-default owner/repo\n" +
			"  ghm repo set-default owner/repo --dry-run\n" +
			"  ghm repo set-default --view\n" +
			"  ghm repo set-default --unset",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryLocalWrite},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			target := a.repo
			if len(args) == 1 {
				if target != "" {
					return output.UsageError("pass the repository as an argument or with -R, not both", "")
				}
				target = args[0]
			}
			switch {
			case (view || unset) && target != "":
				return output.UsageError("--view and --unset take no repository", "")
			case view:
				return a.viewDefault(ctx)
			case unset:
				return a.unsetDefault(ctx, dryRun)
			}
			r, err := a.pickDefault(ctx, target)
			if err != nil {
				return err
			}
			if dryRun {
				fmt.Fprintf(a.io.Out, "would set git config ghm.base-repo to %s\n", r)
				return nil
			}
			if err := repo.SetConfiguredBase(ctx, r); err != nil {
				return err
			}
			fmt.Fprintf(a.io.Out, "base repository set to %s\n", r)
			return nil
		},
	}
	cmd.Flags().BoolVar(&view, "view", false, "Print the recorded base repository")
	cmd.Flags().BoolVar(&unset, "unset", false, "Remove the recorded base repository")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print what would change without changing it")
	_ = cmd.Flags().SetAnnotation("view", categoryKey, []string{categoryRead})
	cmd.MarkFlagsMutuallyExclusive("view", "unset")
	return cmd
}

func (a *app) viewDefault(ctx context.Context) error {
	configured, err := repo.ConfiguredBase(ctx)
	if err != nil {
		return err
	}
	if configured == "" {
		fmt.Fprintln(a.io.Err, "no base repository is recorded; run `ghm repo set-default owner/repo` to record one")
		return nil
	}
	fmt.Fprintln(a.io.Out, configured)
	return nil
}

func (a *app) unsetDefault(ctx context.Context, dryRun bool) error {
	if dryRun {
		fmt.Fprintln(a.io.Out, "would unset git config ghm.base-repo")
		return nil
	}
	removed, err := repo.UnsetConfiguredBase(ctx)
	if err != nil {
		return err
	}
	if removed {
		fmt.Fprintln(a.io.Out, "base repository unset")
	} else {
		fmt.Fprintln(a.io.Out, "no base repository was recorded")
	}
	return nil
}

// pickDefault checks that target exists on GitHub, or without a target asks
// which GitHub remote to use.
func (a *app) pickDefault(ctx context.Context, target string) (repo.Repo, error) {
	if target == "" {
		return a.chooseRemote(ctx)
	}
	r, err := repo.Parse(target)
	if err != nil {
		return repo.Repo{}, err
	}
	c, err := a.client(ctx, r)
	if err != nil {
		return repo.Repo{}, err
	}
	if _, _, err := c.Repositories.Get(ctx, r.Owner, r.Name); err != nil {
		return repo.Repo{}, err
	}
	return r, nil
}

func (a *app) chooseRemote(ctx context.Context) (repo.Repo, error) {
	if !a.io.Interactive {
		return repo.Repo{}, output.UsageError("no repository given, and stdin is not a terminal to choose one",
			"run `ghm repo set-default owner/repo`, or pass -R owner/repo to each command")
	}
	remotes, err := repo.Remotes(ctx)
	if err != nil {
		return repo.Repo{}, err
	}
	candidates := repo.GitHubRemotes(remotes)
	if len(candidates) == 0 {
		return repo.Repo{}, repo.ErrNoGitHubRemote
	}
	fmt.Fprintln(a.io.Err, "Which repository should ghm use as the base repository?")
	for i, r := range candidates {
		fmt.Fprintf(a.io.Err, "  %d. %s/%s (%s)\n", i+1, r.Owner, r.Repo, r.Name)
	}
	fmt.Fprint(a.io.Err, "Number: ")
	line, _ := bufio.NewReader(a.io.In).ReadString('\n')
	n, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || n < 1 || n > len(candidates) {
		return repo.Repo{}, output.UsageError(fmt.Sprintf("invalid choice %q", strings.TrimSpace(line)),
			fmt.Sprintf("enter a number from 1 to %d", len(candidates)))
	}
	c := candidates[n-1]
	return repo.Repo{Host: c.Host, Owner: c.Owner, Name: c.Repo}, nil
}
