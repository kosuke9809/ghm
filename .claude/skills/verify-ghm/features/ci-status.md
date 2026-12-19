# CI status

`ghm ci status` (alias `ghm pr checks`) shows the latest run of each check on a PR's head commit. Its exit code says whether CI passed (0), failed (8) or hasn't finished (10).

## Sub-features

- `ci-pass` exits 0 when every check passed.
- `ci-alias` gives the same result through `pr checks`.
- `ci-json` gives `name`, `bucket` and `link`.
- `ci-pending` exits 10 while a check is still running.
- `ci-fail` exits 8 when a check failed or was cancelled.

## How to get to it (user POV)

- `ghm ci status [<number> | <url> | <branch>]`
- `ghm pr checks [...]`
- `--required`, `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. PR #9 has two checks, `check (ubuntu-latest)` and `check (macos-latest)`, and both passed.

- **Pass.** Run `run ci-status-9 -- ci status 9 --json name,bucket`. You get exit `0` and two objects with `"bucket":"pass"`.
- **Alias.** Run `run pr-checks-9 -- pr checks 9 --json name,bucket`. The stdout is the same as for `ci-status-9`.
- **Failed bucket only.** Run `run ci-status-fail-filter -- ci status 9 --json name,bucket --jq '.[] | select(.bucket == "fail")'`. You get exit `0` and empty stdout.

## Gotchas

- `ci-pending` and `ci-fail` need a PR whose CI is running or has failed. Merged PRs don't have one. Report them as unreachable rather than making one up.
- Without an argument, ghm uses the PR whose head is the current branch of the clone. A branch with no PR exits 5.
