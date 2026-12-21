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

Afterwards, unstack with `ghm stack unstack <stack> --yes`, close your PRs, and delete your branches.

## Gotchas

- None of these commands log anything locally, since they write to no GitHub: the local log never changes. Check `.git/ghm/stacks.json` and `git branch` instead.
- `view` asks GitHub for the PRs by branch, or by the number that `checkout` recorded. A branch with only closed PRs shows the newest one.
- A stack made with `init` has no number on GitHub, so `view` shows none. `checkout` records the number of the stack it takes.
- Stacks and PRs share one number sequence. A bare number is tried as a stack first, then as a PR of a local stack, then as a PR of a stack on GitHub.

## Rebase and sync

`ghm stack rebase` puts each branch of a stack back on the one below it, and the lowest on the trunk, in one `git rebase --interactive`. Its todo list picks each branch's own commits and moves the branch refs with `update-ref`, so every branch moves or none does. It writes to the clone only. `ghm stack sync` reads the stack on GitHub, fetches, rebases the same way, and pushes every branch with `--force-with-lease`. It is remote-write: a push or an unstack adds one line to the local log.

### Sub-features

- `stack-rebase` fetches the trunk and the branches, moves the local trunk on to the remote's when it can, and rebases from the lowest branch that is off the one below it. Only the commits after where a branch was built move, so the old commits of an amended or squash-merged lower branch stay behind. `--downstack` and `--upstack` stop or start at the current branch (or `<branch>`), and `--no-trunk` leaves the lowest branch where it is and fetches nothing.
- `stack-rebase-stop`: a conflict exits 7 `conflict` with `files` and `branch`, and leaves git in its rebase. `--continue` finishes every branch, and `--abort` puts every branch back. While it is stopped, `stack rebase` and `stack sync` exit 9 `operation_in_progress`. `--continue` or `--abort` with no stack rebase exits 9 `no_rebase`.
- `stack-rebase-refuse`: 9 `uncommitted_changes`, and 9 `checked_out_elsewhere` for a branch to move that another worktree has.
- `stack-sync-remote`: a branch takes the remote's commits (`pulled`) when the remote moved it on, or when GitHub rebased it and the local one has nothing of its own. When both have changes of their own, sync exits 9 `branch_diverged` and changes nothing, and rebase warns and keeps the local branch. Sync never pushes over commits that only the remote has.
- `stack-sync-github`: sync takes in the branches that GitHub's stack has on top. When each side has branches that the other lacks, it asks 1, 2 or 3 at a terminal, and exits 9 `stack_diverged` without one. `--prefer remote` takes GitHub's stack, and `--prefer local` unstacks it on GitHub and stops there. Merged branches are skipped, and `--prune` deletes them here.
- `stack-sync-conflict`: on a conflict, sync gives up the rebase, so every branch of the stack is back and nothing is pushed, and exits 7 with a hint to run `stack rebase`.
- `--dry-run` prints the fetch, the trunk's `update-ref`, the todo list, the push and `git branch -D`, and runs none of them. It fetches nothing, so when the remote has commits that are not here, it warns and plans no push of those branches.

### How to get to it (user POV)

- `ghm stack rebase [<branch>] [--upstack | --downstack] [--no-trunk] [--accept-base-change] [--remote <name>]`
- `ghm stack rebase --continue`, `ghm stack rebase --abort`
- `ghm stack sync [--prune] [--prefer remote|local] [--accept-base-change] [--no-atomic] [--remote <name>]`

### Driving it with ghm-verify

Preconditions:

- The same as above. `stack rebase` needs no GitHub: build a stack on a local `main` that is behind `origin/main` (`git branch main <older commit>`, then `git branch -u origin/main main`).
- `stack sync` needs a trunk that you can move, and that is never `main`. Push `proto/<you>-trunk` from `origin/main`, then `proto/<you>-a` and `-b` on it with a commit each, open draft PRs titled `proto:` (the first one based on the trunk), stack them on GitHub, and run `stack checkout <stack>`.
- To push "from elsewhere", use a detached worktree: `git worktree add --detach <dir> origin/<branch>`, commit there, and `git push origin HEAD:refs/heads/<branch>`. That push moves the clone's remote-tracking ref too. Put it back with `git update-ref refs/remotes/origin/<branch> <old>` to see what sync's own fetch does.

- **Rebase.** `stack init v-a v-b v-c -b main`, a commit on each, then amend `v-a`. `stack rebase --dry-run` prints the fetch, an `update-ref` of `main`, and `git rebase --interactive --onto main` with `pick` and `update-ref` lines, and no ref changes. `stack rebase --json` gives `"rebased":["v-a","v-b","v-c"]`, `main` is at `origin/main`, and the old commit of `v-a` is not in `v-c`. Under `--tty`, a second run prints `every branch of main ← v-a ← v-b ← v-c is on the one below it`.
- **Conflict.** Commit on `v-a` a change to `v-b`'s file, and run `stack rebase --json` from `v-b`. It exits `7` `conflict` with `"files"` and `"branch":"v-b"`, and `git status` shows the interactive rebase. `stack rebase` exits `9` `operation_in_progress`, and `--abort` puts all three branches back. Run it again, resolve, `git add`, and `--continue`: `"rebased":["v-b","v-c"]`. Another `--continue` exits `9` `no_rebase`.
- **Range and refusals.** From `v-b`, `--downstack` leaves `v-c` behind, and `--upstack` then moves it. A changed file exits `9` `uncommitted_changes`, and after `git worktree add <dir> v-b`, `9` `checked_out_elsewhere`. `--no-trunk --dry-run` prints no fetch.
- **Sync.** Push a commit to the trunk from elsewhere. `stack sync --dry-run` prints the fetch, the trunk's `update-ref`, the todo list, and `git push --quiet --atomic --force-with-lease=...` of both branches. `stack sync --json` puts both in `rebased` and `pushed`, `git ls-remote` matches the local branches, and the local log gets one line whose `target` is `<branch>@<sha>` for each branch.
- **The remote moved a branch.** Push a commit to `-b` from elsewhere: `stack sync --json` gives `"pulled":["proto/<you>-b"]` and pushes nothing. Then commit on `-b` here and on GitHub. `stack sync` exits `9` `branch_diverged`, and no branch changes. `stack rebase` warns and keeps `-b`. After `git pull --rebase origin proto/<you>-b`, sync pushes `-b` only.
- **Conflict in sync.** Push a trunk commit that changes `-a`'s file. `stack sync` exits `7` with `... every branch of the stack is back as it was, and nothing was pushed`, and GitHub's branches stay. `stack rebase`, resolve, `--continue`, and `stack sync` pushes both.
- **GitHub's stack.** Push `-c` on `-b`, open its PR, and add it to the stack. Run `stack add proto/<you>-local` first. `stack sync --json` exits `9` `stack_diverged` with `local` and `remote`, and `stacks.json` stays. `--tty` asks 1, 2 or 3, gets no answer and exits `2`. `--prefer remote` makes `-c` and leaves `-local` out of the stack.
- **Merged.** `pr merge <a> --squash --yes` merges into the throwaway trunk, and GitHub rebases `-b` and `-c` onto it. `stack sync --prune --json` gives `"pulled"` with both, nothing pushed, and `"pruned":["proto/<you>-a"]`. Then push to `-c` from elsewhere, and make the clone lose that commit: `git update-ref` the remote-tracking ref back, remove the worktree, and run `git reflog expire --expire-unreachable=now --all` and `git gc --prune=now`. `stack sync --dry-run` warns `... not fetched here ...` and plans no push of `-c`.
- **Unstack.** Take `-c` out of `stacks.json` by hand, and run `stack add proto/<you>-local2`. `stack sync --prefer local --dry-run` prints `POST /repos/kosuke9809/ghm/stacks/<stack>/unstack`. Without `--dry-run`, you get `"unstacked":true`, the stack in `stacks.json` loses its number, `GET .../stacks/<stack>` has `"open":false`, and the local log gets `target` `stack #<stack>`.

Afterwards close your PRs, and delete your branches, the throwaway trunk among them.

### Gotchas

- GitHub refuses to change the base of a PR in a stack (`Cannot change the base branch because the pull request is part of a stack`). So you can't drive `base_changed` and `--accept-base-change` live; the tests cover them.
- `gh pr merge` refuses a PR in a stack. Use `ghm pr merge`, which uses the asynchronous merge API.
- Sync pushes every branch of the stack, a branch without a PR too, such as one made with `stack add`.
- After a conflict, the local trunk stays moved on to the remote's. Only the stack's branches go back.
