# Run failed CI jobs again

`ghm ci rerun` asks GitHub to run the failed and cancelled jobs of a PR's head commit again. `ghm run rerun <run-id> --failed` does the same for one GitHub Actions run. Both write to GitHub, so they have `--dry-run` and add a line to the local log.

## Sub-features

- `rerun-dry-run` prints one `POST .../rerun-failed-jobs` for each run with a failed job, and sends nothing.
- `rerun-failed` makes GitHub run only the failed and cancelled jobs, and the jobs that need them, as a new attempt.
- `rerun-none` exits 0 with `no failed checks`.
- `rerun-running` exits 10 with kind `run_in_progress`, because GitHub refuses until the whole run has finished.
- `rerun-external` exits 9 with kind `not_actions` when only checks of other services failed.
- `rerun-refused` exits 9 with kind `rerun_refused` and GitHub's reason.
- `rerun-run-id` takes a run ID, and exits 2 without `--failed`.

## How to get to it (user POV)

- `ghm ci rerun [<number> | <url> | <branch>]`
- `ghm run rerun [<run-id>] --failed`
- `--dry-run`, `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. PR #9 passed. PR #16 has one run with two failed jobs, and is closed without merging.

- **Dry run.** Run `run rerun-dry-run -- ci rerun 16 --dry-run`. You get exit `0`, the one line `POST /repos/kosuke9809/ghm/actions/runs/50494828572/rerun-failed-jobs`, and no new line in the local log.
- **Run ID.** Run `run rerun-run-id -- run rerun 50494828572 --failed --dry-run`. You get the same line. Without `--failed`, you get exit `2`.
- **Nothing failed.** Run `run rerun-none -- ci rerun 9`. You get exit `0` and `no failed checks`.
- **Other services only.** Run `run rerun-external -- ci rerun 4456 -R google/go-github --dry-run`. You get exit `9` and a message that names `cla/google`.
- **For real.** This is a write. Only do it on a throwaway PR of your own with a failed job, never on #16. Run `run rerun-failed -- ci rerun <number> --json`. You get exit `0` and `"requested":true`. The local log has one new line with the run ID and status `201`. Read it back with `gh api repos/kosuke9809/ghm/actions/runs/<run-id> --jq .run_attempt`, which is `2`.
- **Still running.** On that PR, while one job of the run still runs and another has failed, run `run rerun-running -- ci rerun <number>`. You get exit `10` and a message that the run has not finished.

## Gotchas

- For about a second after a rerun, GitHub's check lists lack the rerun jobs. `ci status` can then exit 0. `wait ci` can't, because it also looks at the run.
- `rerun-refused` needs a run that is over a month old, in a repository you may write to. Don't try it on someone else's. Report it as unreachable.
