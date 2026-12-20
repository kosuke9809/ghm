# Take the base branch into a pull request locally

`ghm pr sync` fetches the base branch of the current branch's pull request and merges it into the branch, or rebases the branch on it. It pushes only with `--push`. A conflict stays in the working tree, and running `pr sync` again goes on from there.

## Sub-features

- `pr-sync-merge` merges the base, and leaves the pull request as it is.
- `pr-sync-rebase` rebases with `--rebase` or `pr.sync: rebase`, and prints the commit that the branch was at.
- `pr-sync-conflict` exits 7 and lists the files. After `git add`, the next run commits the merge or continues the rebase.
- `pr-sync-push` pushes the branch, after a rebase with `--force-with-lease` and the commit that the pull request was at.
- `pr-sync-refused` exits 9 and changes nothing for changes in the way, commits that the branch lacks, another operation in progress, a closed pull request, and a stack.
- `pr-sync-dry-run` prints the git commands, and runs none of them.

## How to get to it (user POV)

- `ghm pr sync [--rebase] [--push] [--dry-run] [--json fields]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. `run` works in the scratch clone, so the user's checkout stays as it is. Never run `pr sync` outside a scratch clone.
- Every step but the refusals needs an open pull request of your own, because a merged one is refused. Get the user's consent, and make throwaway branches: a base `B`, and a pull request into it from a branch `H` that changes a line of a file. Call the file `F`.

- **Refusals.** These only read. In the clone, check out the branch of a merged pull request, such as with `run sync-co -- pr checkout 73`, and run `run sync-merged -- pr sync --json`. You get exit `9` with `"kind":"not_open"`. For a branch whose pull request is in a GitHub stack, you get `"kind":"in_stack"`.
- **Dry run.** Push a commit to `B` that changes another file. In the clone, check out `H`, and run `run sync-dry -- pr sync --push --dry-run`. You get exit `0` and a `git fetch`, a `git merge` and a `git push`. `git status` and `git log` are as before.
- **Merge.** Run `run sync-merge -- pr sync`. You get exit `0`, and HEAD is a merge of `B`. The pull request's `headRefOid` is still the old one, and the local log does not change.
- **Conflict.** Push a commit to `B` that changes the same line of `F`, and run `run sync-conflict -- pr sync --push --json`. You get exit `7` with `F` in `files`, and `git status` in the clone shows it as `UU`. Nothing is pushed.
- **Not resolved.** Run the same command again. You get the same answer. Run `git add` on `F` with the conflict markers still in it, and run it once more. You get exit `7`, and the message names the markers.
- **Go on.** Resolve `F`, `git add` it, and run `run sync-go-on -- pr sync --push --json`. You get exit `0` with `"action":"merged","pushed":true`. The pull request's `headRefOid` becomes the printed one within some seconds, and the local log has one new line.
- **Committed by hand.** Make another conflict, resolve it, and run `git commit` yourself. `pr sync --push` gives `"action":"unchanged","pushed":true`.
- **Rebase.** Do the conflict steps with `--rebase` on another pull request. In the step that goes on, `--rebase` is not needed. The history has no merge commit, and the pull request has the new commits.
- **Commits that you lack.** Push a commit to `H` from another clone, and run `pr sync`. You get exit `9` with `"kind":"behind"` and a `git pull` command.

## Gotchas

- `--dry-run` does not fetch, so it cannot tell whether a conflict will come. Its plan has the base commit that GitHub told.
- After `git rebase --continue` by hand, pushing needs `--rebase`. Without it ghm exits 9 with `"kind":"rewritten"`, because it forces a push only after a rebase.
- A rebase that you started yourself is not continued, because it can stop for edits that are still to come. A merge of the base that you started is.
- Git overwrites ignored files without a word when the base has a file of that name. ghm exits 9 with `"kind":"files_in_the_way"` before it starts.
