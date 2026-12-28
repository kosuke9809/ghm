# Wait for CI

`ghm wait ci` polls the checks of a PR's head commit until they finish, and prints one JSON object. It exits 0 when they passed or there are none, 8 once one failed (without waiting for `--grace`), 9 when the PR has conflicts, and 124 at `--timeout`.

## Sub-features

- `wait-pass` exits 0 with `"state":"passed"`, at once when the PR has not changed for `--grace`.
- `wait-pass-early` does not exit 0 when a fast workflow has passed before the checks of another appear.
- `wait-fail` exits 8 with `"state":"failed"`, even while other checks run.
- `wait-no-checks` exits 0 with `"state":"none"` and `"no_checks":true` once `--grace` has passed.
- `wait-conflict` exits 9 with kind `conflict`.
- `wait-timeout` exits 124 with the state so far on stdout, and a hint to run the same command again.
- `wait-after-push` reports on the pushed commit, not on the one before it, whether the old head passed or failed. A pass or a failure holds to this in another checkout too, and with `-R` outside a repository.
- `wait-events` ends within seconds of CI, with a `gh` that has `gh event listen` in PATH, and leaves no `gh event listen` running. With an older `gh`, or none, it ends at its next look.
- `wait-same-checks` lists the same checks as `gh pr checks`, with and without `--required`.
- `wait-progress` shows the checks and the time left on stderr, redrawn every second and erased at the end, only when stderr is a terminal. With `TERM=dumb` it prints a line for each state change instead.

## How to get to it (user POV)

- `ghm wait ci [<number> | <url> | <branch>] --timeout <duration>`
- `--grace`, `--required`, `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. PR #9 is merged with two passing checks. PRs #15 (conflict), #24 (a failed check) and #25 (no CI) are closed without merging, and GitHub still answers for them.

- **Pass.** Run `run wait-pass -- wait ci 9 --timeout 1m --json state,checks`. You get exit `0`, `"state":"passed"` and two checks.
- **Fail.** Run `run wait-fail -- wait ci 24 --timeout 1m --json state,checks`. You get exit `8` and kind `ci_failed`.
- **No checks.** Run `run wait-no-checks -- wait ci 25 --timeout 1m --json`. You get exit `0` and `"no_checks":true` after about 30 seconds.
- **Timeout.** Run `run wait-timeout -- wait ci 25 --timeout 5s --json`. You get exit `124`, `"no_checks":false` and kind `timeout` after about 5 seconds.
- **Conflict.** Run `run wait-conflict -- wait ci 15 --timeout 1m --json`. You get exit `9` and kind `conflict`.
- **No `--timeout`.** Run `run wait-usage -- wait ci 9`. You get exit `2` and a message that names `timeout`.

## Gotchas

- `wait-after-push` needs a throwaway PR, so get the user's consent first. In the run's clone, check out the PR's branch, push an empty commit, and run `wait ci --timeout 5m --json` at once. `head_sha` must be the new commit. GitHub shows the old head for about a second, so a wait that starts later proves nothing. Then do the same on a PR whose old head passed, with waits from outside the clone: start several over the first second, each with `-R kosuke9809/ghm --timeout 7s`. Every one must exit `124` on the new commit.
- `wait-pass-early` needs a throwaway PR too. Give its branch one workflow on `push` that runs `true`, and one on `pull_request` that runs `sleep 15; exit 1`. Once the first has passed, open the PR and run `wait ci <n> --timeout 3m --json` at once. It must exit `8`.
- `--required` can't be proved on this repo, because `main` requires no checks. Compare `wait ci <n> -R cli/cli --required --json checks` with `gh pr checks <n> -R cli/cli --required`.
- `run --tty` sends stderr to a file, so it never shows progress. To see `wait-progress`, run the binary itself under `script(1)`.
