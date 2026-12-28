// Package commands defines ghm's cobra commands.
package commands

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/audit"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
)

// The ghm.category annotation on a command, and on a flag that changes it,
// records what the command may change. agent-help publishes it.
const (
	categoryKey = "ghm.category"
	// categoryUnflaggedKey is the category of a command run with none of its
	// flags that have a category.
	categoryUnflaggedKey = "ghm.category.unflagged"
	categoryRead         = "read"
	categoryLocalWrite   = "local-write"
	categoryRemoteWrite  = "remote-write"
	categoryIrreversible = "irreversible"
)

type Config struct {
	Version       string
	ClientOptions []ghclient.Option
	// Browse opens a URL. Nil opens the system browser.
	Browse func(url string) error
	// Clock is what wait measures time with. Nil is the system clock.
	Clock Clock
	// Listen tells when the pull request at url changes, as events.Listen does.
	// Nil leaves wait to look at its intervals.
	Listen func(ctx context.Context, url string, timeout time.Duration, changed func())
	// LogHost reaches the host that GitHub keeps job logs on, without the
	// credential. Nil is http.DefaultTransport.
	LogHost http.RoundTripper
}

type app struct {
	io          output.IO
	cfg         Config
	repo        string
	dryRun, yes bool
	// unconfirmed is set while an irreversible run still needs a yes.
	unconfirmed bool
	lines       *bufio.Reader
	// plan holds the operations --dry-run kept from running, and planSummary,
	// when set, what they add up to.
	plan        []operation
	planSummary fmt.Stringer
	// idle is what --dry-run says when there is nothing to do. A command that
	// only runs git sets it then, or else no plan prints.
	idle string
	// log is what the run changed. Commands fill in the repository, target
	// and URL; it is recorded when wrote is set.
	log   audit.Entry
	wrote bool
	// argv is what ghm was run with.
	argv []string
	// told is set once a person has read why the command fails, so that the
	// error need not say it again.
	told bool
}

// Run runs ghm with args, prints any error to io.Err, and returns the exit
// code.
func Run(ctx context.Context, io output.IO, args []string, cfg Config) output.ExitCode {
	if cfg.Clock == nil {
		cfg.Clock = systemClock{}
	}
	io.Now = cfg.Clock.Now
	a := &app{io: io.Guard(), cfg: cfg}
	return a.execute(ctx, newRoot(a), args)
}

func (a *app) execute(ctx context.Context, root *cobra.Command, argv []string) output.ExitCode {
	a.argv = argv
	args := argv
	if cmd, _, err := root.Find(args); err == nil {
		args = output.JSONArgs(cmd, args)
	}
	root.SetArgs(args)
	asJSON := output.WantsJSON(args)
	if help := helpAsked(args); help != nil {
		return a.printHelp(help)
	}
	cmd, err := root.ExecuteContextC(ctx)
	var failure *output.Error
	if err != nil {
		failure = classify(cmd, err)
	}
	if a.wrote {
		a.warnUnlogged(a.record(failure))
	}
	if err == nil && a.dryRun && (len(a.plan) > 0 || a.idle != "" || sendsRequests(invocationCategory(cmd))) {
		err = a.printPlan(asJSON)
		if err != nil {
			failure = output.Classify(err)
		}
	}
	if failure == nil {
		return output.OK
	}
	if !a.told {
		output.PrintError(a.io.Err, failure, asJSON)
	}
	return failure.Code
}

// sendsRequests reports whether a command in category cat changes GitHub,
// so that --dry-run prints the requests it would send.
func sendsRequests(cat string) bool {
	return cat == categoryRemoteWrite || cat == categoryIrreversible
}

func newRoot(a *app) *cobra.Command {
	root := &cobra.Command{
		Use:               "ghm",
		Short:             "Work with GitHub using the credential git already has",
		Example:           "  ghm doctor\n  ghm repo set-default owner/repo\n  ghm pr list --author @me\n  ghm help exit-codes",
		Version:           a.cfg.Version,
		SilenceErrors:     true,
		SilenceUsage:      true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error { return a.confirm(cmd) },
	}
	root.SetVersionTemplate(fmt.Sprintf("ghm version {{.Version}}\nschema_version %d\n", output.SchemaVersion))
	root.SetIn(a.io.In)
	root.SetOut(a.io.Out)
	root.SetErr(a.io.Err)
	root.AddCommand(newAgentHelp(a), newSkill(a), configTopic())
	root.PersistentFlags().StringVarP(&a.repo, "repo", "R", "", "Select the base repository as `[HOST/]OWNER/REPO`")
	root.AddCommand(newDoctor(a), newRepo(a), newPR(a), newIssue(a), newCI(a), newWait(a), newEvent(a), newReview(a), newSearch(a), newStatus(a), newRun(a), newBranch(a), newWorkflow(a), newStack(a), newAPI(a), exitCodesTopic())
	guardWrites(a, root)
	markRunErrors(root)
	return root
}

func exitCodesTopic() *cobra.Command {
	var b strings.Builder
	fmt.Fprintf(&b, "ghm exits with one of these codes (schema_version %d):\n\n", output.SchemaVersion)
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	for _, c := range output.ExitCodes {
		fmt.Fprintf(tw, "  %d\t%s\n", c.Code, c.Meaning)
	}
	tw.Flush()
	b.WriteString("\nWith --json, an error goes to stderr as\n" +
		`{"error":{"code":4,"kind":"sso_required","message":"...","hint":"...",...}}` + "\n" +
		"where kind is finer than the code and extra fields depend on the kind.\n")
	return &cobra.Command{Use: "exit-codes", Short: "Exit codes and what they mean", Long: b.String()}
}

// runError marks an error returned by a command's RunE. Anything else cobra
// returns is a rejected command line.
type runError struct{ err error }

func (e runError) Error() string { return e.err.Error() }
func (e runError) Unwrap() error { return e.err }

func markRunErrors(c *cobra.Command) {
	if run := c.RunE; run != nil {
		c.RunE = func(cmd *cobra.Command, args []string) error {
			if err := run(cmd, args); err != nil {
				return runError{err}
			}
			return nil
		}
	}
	for _, sub := range c.Commands() {
		markRunErrors(sub)
	}
}

func classify(cmd *cobra.Command, err error) *output.Error {
	_, ran := errors.AsType[runError](err)
	_, classified := errors.AsType[*output.Error](err)
	if ran || classified {
		return output.Classify(err)
	}
	return output.UsageError(err.Error(), "see `"+cmd.CommandPath()+" --help`")
}
