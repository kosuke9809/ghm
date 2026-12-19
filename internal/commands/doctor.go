package commands

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kosuke9809/ghm/internal/auth"
	"github.com/kosuke9809/ghm/internal/ghclient"
	"github.com/kosuke9809/ghm/internal/output"
	"github.com/kosuke9809/ghm/internal/repo"
)

type check struct {
	name   string
	ok     bool
	detail string
}

var checkFields = []output.Field[check]{
	{Name: "check", Get: func(c check) any { return c.name }, Table: true},
	{Name: "ok", Get: func(c check) any { return c.ok }, Table: true},
	{Name: "detail", Get: func(c check) any { return c.detail }, Table: true},
}

func newDoctor(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check git, the base repository, the credential and the GitHub API",
		Long: "Check that git is installed, the base repository resolves, git can supply a credential " +
			"for github.com without prompting, and the GitHub API answers. The credential itself is never printed.\n\n" +
			"Exits 0 when every check passes, otherwise with the exit code of the first failure.",
		Example: "  ghm doctor\n" +
			"  ghm doctor -R owner/repo\n" +
			"  ghm doctor --json check,ok --jq '.[] | select(.ok | not) | .check'",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{categoryKey: categoryRead},
	}
	list := output.BindList(cmd, checkFields)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		checks, err := a.doctor(cmd.Context())
		if printErr := list.Print(a.io, checks); printErr != nil {
			return printErr
		}
		return err
	}
	return cmd
}

// doctor runs every check and returns the first failure among them.
func (a *app) doctor(ctx context.Context) ([]check, error) {
	var checks []check
	var first error
	record := func(name, detail string, err error) {
		if err != nil {
			detail = err.Error()
			if first == nil {
				first = err
			}
		}
		checks = append(checks, check{name, err == nil, detail})
	}

	version, err := exec.CommandContext(ctx, "git", "--version").Output()
	record("git", strings.TrimSpace(string(version)), err)

	base, err := repo.Base(ctx, a.repo)
	record("base repository", base.Owner+"/"+base.Name, err)

	user := account(ctx, base)
	record("credential helpers", helpers(ctx, user), nil)

	tok, err := auth.Fill(ctx, auth.Request{Host: "github.com", Username: user})
	record("credential", "git returned a credential for github.com", err)
	if err != nil {
		return append(checks, check{"api", false, "skipped: needs a credential"}), first
	}

	limits, err := a.rateLimit(ctx, tok)
	record("api", limits, err)
	return checks, first
}

func (a *app) rateLimit(ctx context.Context, tok auth.Token) (string, error) {
	c, err := ghclient.New(tok, a.cfg.ClientOptions...)
	if err != nil {
		return "", err
	}
	limits, _, err := c.RateLimit.Get(ctx)
	if err != nil {
		return "", err
	}
	core := limits.GetCore()
	if core == nil {
		return "reachable", nil
	}
	return fmt.Sprintf("reachable, %d of %d requests left, resets at %s",
		core.Remaining, core.Limit, core.Reset.UTC().Format(time.RFC3339)), nil
}

// helpers lists the credential helpers git runs for https://[user@]github.com,
// in order, and warns about those that keep the credential in plain text.
func helpers(ctx context.Context, user string) string {
	out, _ := exec.CommandContext(ctx, "git", "config", "--null", "--get-regexp", `^credential\.(.+\.)?helper$`).Output()
	var names []string
	for entry := range strings.SplitSeq(string(out), "\x00") {
		key, value, ok := strings.Cut(entry, "\n")
		pattern := strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(key, "credential."), "helper"), ".")
		switch {
		case !ok || !appliesToGitHub(pattern, user):
		case value == "":
			names = nil
		default:
			names = append(names, value)
		}
	}
	if len(names) == 0 {
		return "none configured for https://github.com"
	}

	detail := strings.Join(names, ", ")
	isStore := func(h string) bool {
		first, _, _ := strings.Cut(strings.TrimSpace(h), " ")
		return first == "store" || strings.Contains(h, "credential-store")
	}
	if slices.ContainsFunc(names, isStore) {
		detail += "; warning: store keeps the credential unencrypted in a plain text file"
	}
	if slices.ContainsFunc(names, func(h string) bool { return strings.Contains(h, "manager") }) {
		store := os.Getenv("GCM_CREDENTIAL_STORE")
		if store == "" {
			out, _ := exec.CommandContext(ctx, "git", "config", "--get-urlmatch", "credential.credentialStore", "https://github.com").Output()
			store = strings.TrimSpace(string(out))
		}
		if store == "plaintext" {
			detail += "; warning: Git Credential Manager keeps the credential unencrypted (credentialStore=plaintext)"
		}
	}
	return detail
}

// appliesToGitHub reports whether a credential.<pattern>.helper entry applies
// to https://[user@]github.com under git's URL matching: an empty pattern
// matches, a scheme must be https, a user must equal user, a path never
// matches, and a "*" host label matches any one label.
func appliesToGitHub(pattern, user string) bool {
	if pattern == "" {
		return true
	}
	rest := pattern
	if scheme, after, ok := strings.Cut(rest, "://"); ok {
		if !strings.EqualFold(scheme, "https") {
			return false
		}
		rest = after
	}
	host, path, _ := strings.Cut(rest, "/")
	if path != "" {
		return false
	}
	if i := strings.LastIndex(host, "@"); i >= 0 {
		if host[:i] != user {
			return false
		}
		host = host[i+1:]
	}
	return slices.EqualFunc(strings.Split(strings.ToLower(host), "."), []string{"github", "com"},
		func(got, want string) bool { return got == want || got == "*" })
}

// account is the user@ of the remote that points at base, so that git is asked
// for the account that remote's URL names.
func account(ctx context.Context, base repo.Repo) string {
	remotes, _ := repo.Remotes(ctx)
	for _, r := range remotes {
		if r.Host == base.Host && strings.EqualFold(r.Owner, base.Owner) && strings.EqualFold(r.Repo, base.Name) && r.Username != "" {
			return r.Username
		}
	}
	return ""
}
