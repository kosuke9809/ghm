# Create a pull request

`ghm pr create` opens a PR from a pushed branch. It returns the existing open PR instead of opening a duplicate, and it shows its plan without writing under `--dry-run`.

## Sub-features

- `create-dryrun` prints the planned operations, including the Copilot review request and the `Closes #N` lines, and sends no write.
- `create-unpushed` stops with exit 2 and the `git push -u` hint when the branch isn't on the work repository.
- `create-existing` returns the open PR with `existing: true` and lists mismatches. A different `--base` exits 9.
- `create-real` creates the PR. It needs the user's consent for that specific write.

## How to get to it (user POV)

- `ghm pr create --fill` or `--title/--body` on the current branch
- `ghm pr create --head <branch>` for another branch
- `--dry-run`, `--json`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes.
- For `create-unpushed`, the checkout's branch isn't on origin, or it has commits that aren't pushed.
- For `create-existing`, an open PR exists from a pushed branch. Check with `gh pr list`. If there isn't one, report this step as unreachable.

- **Unpushed branch.** Run `run pr-create-unpushed -- pr create --fill --dry-run`. You get exit `2`, and stderr says `branch "<b>" is not on kosuke9809/ghm` with the hint ``run `git push -u origin <b>` first``.
- **Dry-run plan.** Run `run pr-create-dryrun -- pr create --head main --title verify --body x --reviewer copilot --closes 1 --dry-run --json`. You get exit `0`, and stdout is `{"operations":[{"method":"POST","path":"/repos/kosuke9809/ghm/pulls",...,"body":"x\n\nCloses #1"...},{"method":"POST","path":"/repos/kosuke9809/ghm/pulls/{number}/copilot-code-review"}]}`. The local log doesn't change, and `gh pr list --state all --json number --jq length` gives the same count before and after.
- **Existing PR.** Run `run pr-create-existing -- pr create --head <open-pr-branch> --title other --json number,existing,mismatches`, without `--dry-run`. You get exit `0`, `existing: true` and `mismatches` with `title`, and no write is sent, so the local log doesn't change. With `--dry-run` the same run prints only `{"operations":[]}` on stdout and the existing PR and the difference on stderr.

## Gotchas

- Leaving out `--dry-run` sends the POST even without a TTY and without `--yes`, because `pr create` is in the remote-write category, not the irreversible one. A run on 2026-12-19 did this with `--head main`. GitHub refused it with 422 (no commits between main and main). ghm now exits 2 with kind `validation_failed` for any 422.
- `{number}` in the dry-run plan is a placeholder, because the PR doesn't exist yet.
- `--jq` isn't applied to the dry-run plan.
- `--web` opens the user's browser. Don't use it.
