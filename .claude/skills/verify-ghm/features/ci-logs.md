# CI logs

`ghm ci logs` shows, for each failed or cancelled check on a PR's head commit, the part of the log that says why it failed. `--full` shows the whole log of each failed job. GitHub keeps the logs on another host, at a signed URL. ghm downloads them without the credential and never prints that URL's query.

## Sub-features

- `logs-test` shows failed tests, their messages, and the failed package.
- `logs-lint` shows an `##[error]` line and the three lines before it.
- `logs-tail` shows the last 50 lines of the step when the log has no known marker.
- `logs-full` prints the whole log, without timestamps and escape sequences.
- `logs-no-step` shows GitHub's annotations for a job that ended before it ran a step.
- `logs-none` exits 0 when no check failed, and 10 when some are still pending.
- `logs-external` lists a failed check of another service with its `details_url` and exits 0.
- `logs-expired` exits 5 with kind `log_expired`.
- `logs-redirect` exits 1 with kind `redirect_refused` when `ghm api` is redirected to the log host, and shows no signature.

## How to get to it (user POV)

- `ghm ci logs [<number> | <url> | <branch>]`
- `--full`, `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. PRs #16 (failed test), #17 (lint) and #21 (format) are closed without merging, and each has two failed jobs. PR #9 passed. GitHub deletes logs after 90 days. From 2027-03-19 on, #16, #17 and #21 prove `logs-expired` instead, and the other recipes need a new failing PR.

- **Failed test.** Run `run logs-test -- ci logs 16 --json name,failed_steps,log`. You get exit `0` and two objects. Each `log` has 24 lines, starts with `--- FAIL: TestCIStatusRequiredShowsAndJudgesOnlyRequiredChecks`, and has `ci_test.go:112`.
- **Lint.** Run `run logs-lint -- ci logs 17 --json --jq '.[].log'`. You get exit `0` and `##[error]internal/audit/audit.go:53:10:` twice.
- **No known marker.** Run `run logs-tail -- ci logs 21`. You get exit `0`, and the output has the line `-func Dir()  (string,error) {`.
- **Whole log.** Run `run logs-full -- ci logs 16 --full --json --jq '.[] | .log | split("\n") | length'`. You get exit `0` and two numbers above 200.
- **No step ran.** Run `run logs-no-step -- ci logs 66 --json --jq '.[] | select(.failed_steps == []) | .note, .log'`. You get exit `0`, a note that GitHub has no log for this job, and `Canceling since a higher priority waiting request for proto-logs exists`.
- **No failed check.** Run `run logs-none -- ci logs 9`. You get exit `0` and `no failed checks`.
- **Signed redirect.** Run `run logs-redirect -- api repos/kosuke9809/ghm/actions/jobs/155799752617/logs`. You get exit `1`. The stderr names a host under `blob.core.windows.net` and has no `?` and no `sig=`.

## Gotchas

- This repository has no checks from other services. Prove `logs-external` read-only on a public repository with `-R`, on a PR whose only failed check is one, such as a coverage status.
- A pending check without a failure (exit `10`) needs a PR whose CI is running. Don't make one up. Report it as unreachable.
- A job whose `strategy.matrix` can't be evaluated has no check run, so neither `ci logs` nor `ci status` shows it, and neither does `gh pr checks`.
- Never save the raw output of `gh api -i .../actions/jobs/<id>/logs` as evidence. Its `Location` header has the signature.
