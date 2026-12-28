# Wait for anything to happen on a pull request

`ghm wait event` waits until something happens on a PR, and prints it with what it says as one JSON object. It exits 0 when something happened, and 124 at `--timeout`.

## Sub-features

- `event-kinds` tells of a comment, a review with its line comments, a change of state, a push, CI that finished, and a conflict.
- `event-before` does not tell of what happened before the wait began.
- `event-since` goes on from the `since` of the last wait, and tells of nothing twice.
- `event-only` waits for the kinds in `--only` alone.
- `event-timeout` exits 124 with an empty `events` and the `--since` to go on with.
- `event-fast` ends within seconds with a `gh` that has `gh event listen` in PATH, and at its next look without one.

## How to get to it (user POV)

- `ghm wait event [<number> | <url> | <branch>] --timeout <duration>`
- `--only`, `--since`, `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. To see an event, use an open PR in a repository of your own, and comment on it from another shell while the command waits.

- **Timeout.** Run `run event-timeout -- wait event 9 --timeout 5s --json`. You get exit `124`, `"events":[]` and a hint with `--since`.
- **Since.** Run `run event-since -- wait event 9 --timeout 1m --since 2026-01-02T15:04:05Z --only state --json`. You get exit `0` and a `state` event `merged`, if PR #9 was merged after that time.
- **Bad kind.** Run `run event-usage -- wait event 9 --timeout 1m --only reviews`. You get exit `2` and the list of kinds.
