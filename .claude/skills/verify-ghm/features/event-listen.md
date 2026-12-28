# Listen to the events of a pull request

`ghm event listen` runs `gh event listen` with the same flags and prints what it prints, a line of JSON for each event. It exits 0 after the first event, 124 at `--timeout`, and 9 without a `gh` that can listen.

## Sub-features

- `listen-first` ends after the first event.
- `listen-follow` prints each event as it comes until it is stopped, and leaves no `gh event listen` running.
- `listen-timeout` exits 124.
- `listen-old-gh` exits 9 with kind `gh_required`, and names `ghm wait event`.

## How to get to it (user POV)

- `ghm event listen --resource <url> --event <type>`
- `--subscription`, `--count`, `--follow`, `--timeout`, `--jq`, `--template`

## Driving it with ghm-verify

Preconditions:

- `gh` 2.105 or later is in PATH and logged in. Use an open PR in a repository of your own, and comment on it from another shell.

- **Timeout.** Run `run listen-timeout -- event listen --resource <url> --event com.github.pull_request.comment.created.v1 --timeout 2s`. You get exit `124` and nothing on stdout.
- **No flags.** Run `run listen-usage -- event listen`. You get exit `1` and gh's message.
