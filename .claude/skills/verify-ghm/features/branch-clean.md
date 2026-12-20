# Delete merged local branches

`ghm branch clean` deletes the local branches that are merged, and prints the command that brings each one back. It changes nothing on GitHub.

## Sub-features

- `branch-clean-squash` finds a squash or rebase merge through the merged pull request, also when GitHub has commits that the clone lacks.
- `branch-clean-default` finds a branch whose commits the fetched default branch has.
- `branch-clean-kept` keeps a merged branch that got new commits, is the current branch, or is in use in another worktree (also one that is rebasing or bisecting it), and says why.
- `branch-clean-dry-run` prints the git commands, and runs none of them.
- `branch-clean-consent` exits 2 without `--yes` when there is no terminal.

## How to get to it (user POV)

- `ghm branch clean [--dry-run] [--yes] [--json fields]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. `run` works in the scratch clone, which has its own branches. Never run `branch clean` without `--dry-run` in the user's checkout or in one of its worktrees, because they share their branches.
- PR #73 is merged from `feat/review-reply`, at `89dcb04`. In the clone, run `git fetch origin refs/pull/73/head && git branch feat/review-reply FETCH_HEAD`.

- **Consent.** Run `run clean-ask -- branch clean`. You get exit `2`, and the branch is still there.
- **Dry run.** Run `run clean-dry -- branch clean --dry-run`. You get exit `0` and `git branch -D -- feat/review-reply` with a comment that names the pull request and the commit. The local log does not change.
- **New commits.** In the clone, run `git switch feat/review-reply && git commit --allow-empty -m mine && git switch -`. Then run `run clean-new -- branch clean --yes --json branch,action,reason`. You get `"action":"kept"` and `"reason":"new_commits"`.
- **Delete.** In the clone, run `git branch -f feat/review-reply FETCH_HEAD`, then `run clean-yes -- branch clean --yes`. The output has the full commit and a `git branch` command. `git branch --list feat/review-reply` prints nothing, and the local log has one new line with `feat/review-reply@89dcb04…` as its target.
- **Back.** Run the printed `git branch` command in the clone. The branch is at `89dcb04` again.
- **Other worktree.** In the clone, run `git worktree add ../wt feat/review-reply`, then `branch clean --yes` again. The branch is kept, and the output names the worktree.
- **Squash merge.** All of this repository's pull requests are merged with merge commits, so this one needs the user's consent and a throwaway pull request into a throwaway base. Squash-merge it, delete its branch on GitHub, and run `branch clean --dry-run` in a clone that has its branch. The plan names the pull request.

## Gotchas

- ghm does not fetch. A branch that was merged without a pull request counts only once `git fetch` has brought the default branch.
- A new branch without a commit of its own is in the default branch too, so it goes.
- Commits that are not in the merged pull request keep a branch, even when they are pushed.
