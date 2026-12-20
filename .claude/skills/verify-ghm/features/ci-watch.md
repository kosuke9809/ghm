# Watch CI checks

`ghm ci watch` shows a PR's checks until they have all finished. `ghm pr checks --watch` and `ghm ci status --watch` are the same command. `ghm run watch <run-id>` does it for one GitHub Actions run. All of them only read.

## Sub-features

- `watch-finished` prints the checks and exits at once for a PR that is done, with the exit codes of `ci status`.
- `watch-until-done` goes on after a failure until every check has finished, and for 30 seconds after a push.
- `watch-fail-fast` stops at the first failed check of the newest commit.
- `watch-changes` writes one line to stderr for each check whose state changed, and no escape sequences, when it is not drawing live (stdout is not a terminal, or `--json` is set).
- `watch-json` prints only the last state as JSON. Without a terminal, stderr has nothing but the JSON error.
- `watch-tty` redraws the checks on the alternate screen, leaves the last state on the normal one, and gives the screen back on Ctrl+C.
- `watch-run` follows a run by its ID and goes by the run's conclusion.

## How to get to it (user POV)

- `ghm ci watch [<number> | <url> | <branch>]`
- `ghm pr checks --watch`, `ghm ci status --watch`
- `ghm run watch [<run-id>]`
- `--interval`, `--fail-fast`, `--required`, `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. PR #9 passed. PRs #15 (conflict) and #16 (two failed jobs in one run) are closed without merging.

- **Passed.** Run `run watch-finished -- pr checks 9 --watch`. You get exit `0`, a table with two checks, and two lines with `pass check / check` on stderr.
- **Failed.** Run `run watch-failed -- ci watch 16 --json name,bucket`. You get exit `8`, two objects with `"bucket":"fail"`, and only the JSON error on stderr.
- **Conflict.** Run `run watch-conflict -- ci watch 15`. You get exit `9` and a message that names the conflict.
- **One run.** Run `run watch-run -- run watch 50494828572 --exit-status`. You get exit `8` and two lines with `fail check / check`.
- **Terminal.** Run `run watch-tty --tty -- ci watch 16`. The output starts by entering the alternate screen (`ESC[?1049h`) and leaves it (`ESC[?1049l`) before the table.
- **No `--watch`.** Run `run watch-usage -- pr checks 9 --interval 5`. You get exit `2` and a message that names `--watch`.
- **While CI runs.** This needs a push, so only do it on a throwaway PR of your own with a fast failing job and a slow passing one. Run `run watch-until-done -- ci watch <number> --interval 3` right after the push. You get exit `8`, a `fail` line before the `pass` line of the slow job, and the last line only once that job has finished.

## Gotchas

- `run watch` takes a run ID, as in gh, and not a PR number. `run watch 16` exits 5.
- `ci watch` has no time limit. Give your own shell one when you drive a PR whose CI can hang.
- The first lines after a push can lack the workflow's name, because GitHub lists a check before its run.
