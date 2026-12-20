package commands

import "github.com/spf13/cobra"

func configTopic() *cobra.Command {
	return &cobra.Command{
		Use:   "config",
		Short: "The config files and their keys",
		Long: "ghm reads ~/.config/ghm/config.yml, or $XDG_CONFIG_HOME/ghm/config.yml when that is set, and then " +
			".ghm.yml at the top of the repository, whose keys win. A file that is missing sets nothing. Neither " +
			"holds a credential, an account or a host: those come from git.\n\n" +
			"Every key, with an example:\n\n" +
			"  pr:\n" +
			"    template: .github/pull_request_template.md  # the body of pr create without --body, --body-file or --fill\n" +
			"    reviewers: [alice, my-org/backend]          # added to the --reviewer of pr create\n" +
			"    labels: [needs-review]                      # added to the --label of pr create\n" +
			"    sync: rebase                                # how the base branch is taken in: merge (the default) or rebase\n" +
			"  review_bots:                                  # aliases for the --from of wait review\n" +
			"    copilot: [Copilot, \"copilot-pull-request-reviewer[bot]\"]\n\n" +
			"An unknown key, or a value of the wrong type, exits 2 with kind invalid_config.",
	}
}
