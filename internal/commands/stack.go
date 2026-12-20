package commands

import "github.com/spf13/cobra"

func newStack(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "stack",
		Short:   "Work with GitHub stacks of pull requests",
		Example: "  ghm stack merge 42 --squash --dry-run\n  ghm stack merge 42 --squash --yes",
	}
	cmd.AddCommand(newStackMerge(a))
	return cmd
}
