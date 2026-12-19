package commands

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
)

func newPROpen(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "open [<number> | <url> | <branch>]",
		Short: "Open a pull request in the browser",
		Long: "Open a pull request in the browser, as `ghm pr view --web` does: the one in $BROWSER, or else the system's.\n\n" +
			"Without an argument, open the pull request whose head is the current branch, preferring an open one.",
		Example: "  ghm pr open\n" +
			"  ghm pr open 123\n" +
			"  ghm pr open my-branch",
		Args:        cobra.MaximumNArgs(1),
		Annotations: map[string]string{categoryKey: categoryRead},
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := a.resolvePR(cmd.Context(), optionalArg(args))
			if err != nil {
				return err
			}
			return a.browsePR(cmd.Context(), t)
		},
	}
}

func (a *app) browsePR(ctx context.Context, t prTarget) error {
	return a.browse(ctx, fmt.Sprintf("https://github.com/%s/pull/%d", t.base, t.number))
}
