# Check out a pull request

`ghm pr checkout` fetches a pull request with git and switches to a local branch that pulls from it and pushes to it. It never overwrites uncommitted changes or ignored files. A local branch that exists already only moves forward, unless `--force` is given.

## Sub-features

- `pr-checkout` makes the local branch, and `git push`, `ghm pr view` and the other commands then go to the pull request.
- `pr-checkout-fork` does the same for a fork that no remote points at, and for a deleted fork through `refs/pull/N/head`.
- `pr-checkout-existing` moves an existing branch forward, leaves one that is ahead, and exits 9 for one that has diverged. `--force` resets it and prints the commit it was at.
- `pr-checkout-refused` exits 9 and changes nothing when uncommitted changes or ignored files are in the way, or when another worktree has the branch (`checked_out_elsewhere`), or when the branch follows another upstream (`branch_in_use`).
- `pr-checkout-dry-run` prints the git commands, and runs none of them.

## How to get to it (user POV)

- `ghm pr checkout {<number> | <url> | <branch>} [--branch name | --detach] [--force] [--dry-run] [--json fields]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. `run` works in the scratch clone, so the user's checkout stays as it is. Never run `pr checkout` outside a scratch clone.
- PR #10 is merged from `docs/rule-table`, at `23d131c`.

- **Dry run.** Run `run co-dry -- pr checkout 10 --branch v-10 --dry-run`. You get exit `0` and a `git fetch`, a `git switch` and three `git config` lines. `git branch --list v-10` in the clone prints nothing.
- **New branch.** Run `run co-new -- pr checkout 10 --branch v-10 --json`. You get exit `0` and `"action":"created"`. In the clone, `git rev-parse HEAD` is the printed `headRefOid`.
- **Found again.** Then run `run co-view -- pr view --json number`. You get `{"number":10}`, though the local branch has another name.
- **Again.** Run the checkout again. The action is `unchanged`.
- **Diverged.** In the clone, run `git reset --hard HEAD~1 && git commit --allow-empty -m mine`, then the checkout again. You get exit `9` with `"kind":"diverged"`, and HEAD is still your commit. With `--force` you get exit `0`, `"action":"reset"` and your commit as `previousOid`.
- **In the way.** In the clone, run `git switch main`, change `CLAUDE.md` without committing, and run the checkout with `--force`. You get exit `9` with `"kind":"checkout_refused"`, and your change is still there.
- **Fork.** Clone `https://github.com/octocat/Hello-World` into a new scratch directory, and run the run's `bin/ghm pr checkout 11841` there. Its fork is deleted. `git config branch.probe-2.merge` is `refs/pull/11841/head`, and `ghm pr view --json number` finds 11841.
- **Push.** This one writes to GitHub, so it needs the user's consent and a throwaway pull request. Check it out, commit, and run a plain `git push`. The pull request's `headRefOid` becomes your commit.

## Gotchas

- `--dry-run` does not fetch. When the pull request's commit is not in the clone yet, a note on stderr says that the run may still stop because the branch has diverged.
- With `--branch`, or for a fork's default branch, the local name differs from the pull request's. A plain `git push` then stops, and git prints the command to use instead.
- The local log does not change. Git's reflog has what a checkout did.
- Leaving a detached HEAD prints git's own message on stderr, which names commits that are on no branch.
