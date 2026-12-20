# GitHub Actions runs

`ghm run list` and `ghm run view` show GitHub Actions runs under gh's names for flags and JSON fields. `run view --log-failed` shows the whole log of each failed job. `run rerun` is in [Run failed CI jobs again](./ci-rerun.md), and `run watch` in [Watch CI checks](./ci-watch.md).

## Sub-features

- `run-list` lists the newest 20 runs, and filters by workflow, branch, commit, event, status, user and date.
- `run-list-workflow` takes a workflow's name, file name or ID, and exits 5 when there is none.
- `run-view` shows a run, its jobs, and the steps at which they failed.
- `run-view-json` has the fields and values of `gh run view --json`.
- `run-view-log-failed` shows the whole logs of the failed jobs only.
- `run-view-job` shows one job, and with `--log` its whole log.

## How to get to it (user POV)

- `ghm run list`, with `--limit`, `--workflow`, `--branch`, `--commit`, `--event`, `--status`, `--user` and `--created`
- `ghm run view [<run-id>] [--job <job-id>]`, with `--log` and `--log-failed`
- `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. Run `50494828572` belongs to PR #16 and has two failed jobs. Run `50475333770` belongs to PR #9 and passed. GitHub deletes its logs after 90 days. From 2027-03-19 on, the log recipes exit `5` with kind `log_expired`.

- **List.** Run `run run-list -- run list --workflow check.yml --status failure --limit 3 --json databaseId,workflowName,conclusion`. You get exit `0` and three objects with `"workflowName":"check"` and `"conclusion":"failure"`.
- **No such workflow.** Run `run run-list-workflow -- run list --workflow nope`. You get exit `5`.
- **View.** Run `run run-view -- run view 50494828572`. You get exit `0` and two `job:` lines that end in `failed at Run make check`.
- **Same as gh.** Run `run run-view-json -- run view 50494828572 --json`. Compare it with `gh run view 50494828572 --json` and the same fields. After sorting the keys, both are identical.
- **Failed logs.** Run `run run-view-log-failed -- run view 50494828572 --log-failed`. You get exit `0` and more than 400 lines.
- **Nothing failed.** Run `run run-view-passed -- run view 50475333770 --log-failed`. You get exit `0` and `no failed jobs`.

## Gotchas

- `--json` can't be combined with `--log` or `--log-failed`. It exits 2. For logs as JSON, use `ci logs --full --json`.
- `run view --log` and `--log-failed` exit `10` with kind `pending` when the run has not finished and has no job log yet.
- `--log-failed` also shows the logs of cancelled jobs.
- GitHub answers an unknown `--status` with an empty list, so ghm checks the value itself.
