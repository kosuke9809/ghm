# Stacks of branches

`ghm stack init`, `add`, `view`, `up`, `down` and `checkout` keep stacks of branches in the clone: each branch is built on the one below it, and the bottom one on the trunk. The stacks are in `$(git rev-parse --git-common-dir)/ghm/stacks.json`, so every worktree of the clone sees them, and one command at a time changes them under `stacks.lock`. `checkout` takes a stack from GitHub's stacks of pull requests. These commands write to the clone only, never to GitHub.

## Sub-features

- `stack-init` makes the branches that are missing from the one below them, takes those that exist, switches to the top, and turns on `rerere.enabled` and `rerere.autoupdate` in the local git config. It exits 9 `already_stacked` for a branch in a stack already, and 2 for the trunk as a branch or with no branches and no terminal.
- `stack-add` puts a new branch on top, run from the top branch. With `-m` it commits too, and `-A`/`-u` stage first. Without a name, `-m` gives a name like `12-21-add_the_login_endpoint`. When the top branch has no commits of its own, the commit goes there instead. It exits 9 `not_on_top` and `nothing_to_commit`.
- `stack-move` is `up [n]` and `down [n]`. They skip merged branches, stop at the ends, and `down` stops at the bottom branch, not the trunk. Another worktree's branch exits 9 `checked_out_elsewhere`, and `--print-path` prints that worktree instead.
- `stack-view` shows the branches from the top down with their PRs, drafts, merged branches and `needs a rebase`, as text, `--short`, or `--json` with gh stack's names. It writes nothing. `number` is null for a stack that is only local.
- `stack-checkout` takes a stack number, a PR number, `#number`, URL or branch. It fetches and makes the branches of the stack's open PRs, records the stack with its number, and switches to the branch named, or to the top. It takes in branches that GitHub has on top of the local stack, and exits 9 `stack_diverged` when each side has branches the other lacks. A branch of a local stack switches without asking GitHub.
- `stack-lock`: a command that changes the stacks waits up to 5 seconds for another one, then exits 9 `locked`.
- `--dry-run` prints the git commands and the stacks it would write, and runs none of them.

## How to get to it (user POV)

- `ghm stack init [<branch>...] [-b <trunk>]`
- `ghm stack add [<branch>] [-A | -u] [-m <message>]`
- `ghm stack up [<n>]`, `ghm stack down [<n>]`, both with `--print-path`
- `ghm stack view [-s | --json fields]`
- `ghm stack checkout {<stack-number> | <pr-number> | <pr-url> | <branch>} [--print-path]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. Run every command through `run`, in the scratch clone: they create and switch branches.
- The clone's `origin/HEAD` points at the branch it was cloned from, not at `main`. Run `git -C <run>/repo remote set-head origin main` first, or pass `-b main`.
- `checkout` and `view` with PRs need a stack on GitHub. Push throwaway branches `proto/<you>-a` (from `origin/main`) and `proto/<you>-b` (from `-a`) with a commit each, open draft PRs titled `proto:` for them, the second one based on the first, and make a stack: `gh api -X POST -H 'X-GitHub-Api-Version: 2026-03-10' repos/kosuke9809/ghm/stacks --input - <<<'{"pull_requests":[<a>,<b>]}'`, which prints its number.

- **Init.** `run init -- stack init v-a v-b --json` exits `0` with `"created":["v-a","v-b"]`, `"branch":"v-b"` and `"rerereEnabled":true`. `git config --local rerere.enabled` is `true`, and `.git/ghm/` holds `stacks.json` and `stacks.lock`. The same with `--dry-run` first prints `git branch`, `git config` and `git switch` lines and `main ← v-a ← v-b`, and makes nothing. `stack init v-a` again exits `9` `already_stacked`, `stack init main` exits `2`, and `--tty -- stack init` asks for a name, gets no answer and exits `2`.
- **Add.** On `v-b`, write a file and run `stack add -A -m "first change" --json`: `"action":"committed"` on `v-b`. Write another and run `stack add -A -m "Add the login endpoint!" --json`: `"action":"created"` on `<MM-DD>-add_the_login_endpoint`. `stack add -u -m x` with nothing changed exits `9` `nothing_to_commit`, and `stack add v-x` on `v-a` exits `9` `not_on_top`.
- **Move.** From `v-a`, `stack up --json` gives `"moved":1`, `stack up 9` stops at the top, `stack up` there prints `already at the top`, and `stack down 5` stops at `v-a`. `stack up x` exits `2`.
- **View.** `stack view --json` has gh stack's fields and `"number":null`, and `--tty -- stack view` draws the branches down to `└ main`.
- **Checkout.** `stack checkout <stack> --dry-run` prints a `git fetch` of the trunk and both heads, two `git branch --track` lines and the stack. Without it, you get `"number":<stack>` and both branches in `created`, and `git branch -vv` shows them following `origin`. Again, it only switches. `stack checkout <a>`, the URL of `<b>`, and `proto/<you>-a` each exit `0`. `stack view` then shows `stack #<stack>`, the page `https://github.com/kosuke9809/ghm/stack/<stack>`, and each PR as a draft. A commit on `-a` marks `-b` `needs a rebase`.
- **Missing.** `stack checkout <a merged PR in no stack>` and `stack checkout 99999` exit `5` `not_found`.
- **Another worktree.** `git worktree add <dir> proto/<you>-b`, then `stack checkout <b>` and `stack up` from `-a` exit `9` `checked_out_elsewhere`, and with `--print-path` they print `<dir>`.
- **GitHub ahead, and diverged.** On the top, `stack add proto/<you>-local`. Push `proto/<you>-c` on top of `-b`, open its PR, and add it: `POST .../stacks/<stack>/add` with `{"pull_requests":[<c>]}`. `stack checkout <stack>` exits `9` `stack_diverged`, naming both lists, and `stacks.json` stays as it was. Take `proto/<you>-local` out of `stacks.json` by hand, and the same command prints `took 1 branch of stack #<stack> from GitHub` and makes `proto/<you>-c`.
- **Lock.** Run `flock .git/ghm/stacks.lock sleep 9 &` in the clone and then `stack add w-b --json`. You get exit `9` `locked` after 5 seconds, and no branch.

Afterwards, unstack with `gh api -X POST -H 'X-GitHub-Api-Version: 2026-03-10' repos/kosuke9809/ghm/stacks/<stack>/unstack`, close your PRs, and delete your branches.

## Gotchas

- None of these commands log anything locally, since they write to no GitHub: the local log never changes. Check `.git/ghm/stacks.json` and `git branch` instead.
- `view` asks GitHub for the PRs by branch, or by the number that `checkout` recorded. A branch with only closed PRs shows the newest one.
- A stack made with `init` has no number on GitHub, so `view` shows none. `checkout` records the number of the stack it takes.
- Stacks and PRs share one number sequence. A bare number is tried as a stack first, then as a PR of a local stack, then as a PR of a stack on GitHub.
