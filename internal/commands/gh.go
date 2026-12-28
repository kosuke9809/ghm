package commands

// ghCommand is what a ghm command is in gh.
type ghCommand struct {
	// name is the gh command that does the same, or "" when gh has none.
	name string
	// note is how ghm differs, or "" when it does the same with the same
	// flags.
	note string
}

const pushNote = "Leases on what the clone last saw, without fetching."

const checksExit = "Exits 8, not 1, when a check failed, and 10, not 8, while one is pending."

// ghCommands holds every command of ghm, by its path without "ghm". A
// command that is not built yet is never shown.
var ghCommands = map[string]ghCommand{
	"agent-help":       {},
	"api":              {"api", "Runs without --yes only when it reads. Sends the credential to api.github.com and uploads.github.com only, and refuses an Authorization header."},
	"branch clean":     {},
	"ci logs":          {"run view --log-failed", "Prints only the part of each failed job's log that says why."},
	"ci rerun":         {"run rerun --failed", "Takes a pull request instead of a run ID."},
	"ci status":        {"pr checks", checksExit},
	"ci watch":         {"pr checks --watch", "Exits 8, not 1, when a check failed."},
	"doctor":           {},
	"issue close":      {"issue close", "Posts --comment on a closed issue too."},
	"issue comment":    {"issue comment", ""},
	"issue create":     {"issue create", "Returns your open issue with the same title and body instead."},
	"issue edit":       {"issue edit", "Takes one issue."},
	"issue list":       {"issue list", "Lists 20 by default, not 30."},
	"issue reopen":     {"issue reopen", ""},
	"issue view":       {"issue view", ""},
	"pr checkout":      {"pr checkout", ""},
	"pr checks":        {"pr checks", checksExit},
	"pr context":       {},
	"pr create":        {"pr create", "Returns the open pull request of the branch instead of failing."},
	"pr diff":          {"pr diff", ""},
	"pr list":          {"pr list", "Lists 20 by default, not 30."},
	"pr merge":         {"pr merge", "Needs --yes without a terminal."},
	"pr open":          {"pr view --web", ""},
	"pr ready":         {"pr ready", ""},
	"pr review":        {"pr review", "Reviews the head commit that ghm read, not the one that is the head when the review arrives."},
	"pr sync":          {"", "gh pr update-branch works on GitHub, this in the clone."},
	"pr update-branch": {"pr update-branch", ""},
	"pr view":          {"pr view", ""},
	"repo set-default": {"repo set-default", "Keeps its choice in git config ghm.base-repo, apart from gh's."},
	"review comments":  {},
	"review reply":     {},
	"review resolve":   {},
	"run list":         {"run list", ""},
	"run rerun":        {"run rerun", "Takes only --failed. Without a run ID, uses the pull request of the current branch."},
	"run view":         {"run view", ""},
	"run watch":        {"run watch", "Exits 8, not 1, when the run failed, as if --exit-status were always given."},
	"search code":      {"search code", "Lists 20 by default, not 30."},
	"search issues":    {"search issues", "Lists 20 by default, not 30."},
	"search prs":       {"search prs", "Lists 20 by default, not 30."},
	"skill export":     {},
	"stack add":        {"stack add", ""},
	"stack checkout":   {"stack checkout", ""},
	"stack down":       {"stack down", ""},
	"stack init":       {"stack init", "Turns on rerere without asking."},
	"stack merge":      {"stack merge", "Takes a pull request or stack number, not the current stack, and a method."},
	"stack push":       {"stack push", pushNote},
	"stack rebase":     {"stack rebase", ""},
	"stack submit":     {"stack submit", pushNote + " Never opens an editor."},
	"stack sync":       {"stack sync", "Exits 9, not 0, when the stacks diverge without a terminal; --prefer is ghm's."},
	"stack unstack":    {"stack unstack", ""},
	"stack up":         {"stack up", ""},
	"stack view":       {"stack view", ""},
	"status":           {"status", ""},
	"wait ci":          {},
	"wait event":       {"event listen", "Prints what was said too."},
	"wait mergeable":   {},
	"wait review":      {},
	"workflow run":     {"workflow run", ""},
}

// ghExitCodes are gh's exit codes, and gh stack's while ghm has a stack
// command, with ghm's code for the same.
func ghExitCodes(hasStack bool) map[string]string {
	codes := map[string]string{
		"gh 1 (failed)":                  "1 when unclassified, else the code of the cause",
		"gh 2 (cancelled)":               "2",
		"gh 4 (authentication required)": "3",
		"gh pr checks 8 (pending)":       "10",
	}
	if hasStack {
		for gh, ghm := range map[string]string{
			"gh stack 2 (not in a stack)":          "5",
			"gh stack 3 (rebase conflict)":         "7",
			"gh stack 4 (API failure)":             "3, 4, 5 or 6, by cause",
			"gh stack 5 (invalid arguments)":       "2",
			"gh stack 6 (disambiguation required)": "2",
			"gh stack 7 (rebase in progress)":      "9",
			"gh stack 8 (stack locked)":            "9",
			"gh stack 9 (stacked PRs not enabled)": "9",
		} {
			codes[gh] = ghm
		}
	}
	return codes
}
