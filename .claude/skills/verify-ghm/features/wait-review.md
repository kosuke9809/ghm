# Wait for a review

`ghm wait review --from <who>` polls a PR's reviews until `<who>` has submitted one since the wait began, and prints one JSON object. It exits 0 when everyone waited for has reviewed, 9 as soon as one requested changes, 2 when there is no one to wait for, 5 when no one has that name, and 124 at `--timeout`.

## Sub-features

- `review-org` exits 5 for an organization login, because an organization can't review.
- `review-arrives` exits 0 with `"state":"reviewed"`, and the review's `reviewers[].url`.
- `review-old` doesn't count a review from before the wait.
- `review-reply` keeps waiting after a reply to a thread, which GitHub records as a `COMMENTED` review with an empty body.
- `review-draft` counts a draft from before the wait once it's submitted.
- `review-changes` exits 9 with kind `changes_requested`.
- `review-requested` waits for everyone whose review is requested at the start, and drops who is withdrawn.
- `review-nobody` exits 2 with kind `no_reviewers` and a hint to pass `--from <login>`.
- `review-unknown` exits 5 at once for a name that is no user or bot.
- `review-timeout` exits 124 with the state so far on stdout, and a hint to run the same command again with `--since`. The JSON field `since` has the same value.
- `review-since` counts a review submitted at `--since` or later, so a rerun misses nothing from between the two runs.
- `review-since-bad` exits 2 for a `--since` that isn't RFC 3339, or is in the future on GitHub's clock.

## How to get to it (user POV)

- `ghm wait review [<number> | <url> | <branch>] --from <who> --timeout <duration>`, where `<who>` is a login, `copilot`, an alias from `review_bots` in the config, or `requested`
- `--since <time>`, `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. PR #9 is merged, and no one is asked to review it.

- **Timeout.** Run `run review-timeout -- wait review 9 --from copilot --timeout 5s --json`. You get exit `124`, `"state":"waiting"` and kind `timeout` after about 5 seconds. `since` is the UTC time at which the command started, and the hint ends in `--since <that time> to keep waiting`.
- **Rerun.** Run `run review-since -- wait review 9 --from copilot --timeout 5s --json --since <since from the run before>`. You get exit `124` with the same `since` and the same hint.
- **Bad `--since`.** Run `run review-since-bad -- wait review 9 --from copilot --timeout 1m --json --since yesterday`, and again with `--since 2099-01-01T00:00:00Z`. You get exit `2` both times, with no stdout.
- **No one to wait for.** Run `run review-nobody -- wait review 9 --from requested --timeout 1m --json`. You get exit `2` and kind `no_reviewers` at once.
- **Unknown name.** Run `run review-unknown -- wait review 9 --from no-such-user-ghm-xyz-123 --timeout 1m --json`. You get exit `5` and kind `not_found` at once.
- **Organization.** Run `run review-org -- wait review 9 --from github --timeout 1m --json`. You get the same as for an unknown name, because an organization can't review.
- **Requested.** Find an open PR with `gh api 'repos/cli/cli/pulls?per_page=100' --jq '.[] | select(.requested_reviewers != []) | .number'`, then run `run review-requested -- wait review <n> -R cli/cli --from requested --timeout 12s --json`. `reviewers` lists the same logins as the PR's `requested_reviewers`.

## Gotchas

- `review-reply` and `review-draft` need a throwaway PR, so get the user's consent first. Its author can review it with `COMMENT` only, so wait with `--from <your login>`. Make a thread with `POST pulls/<n>/comments` before the wait, and reply to it during the wait: the wait goes on. Make a draft with `POST pulls/<n>/reviews` without `event` before the wait, and submit it with `POST pulls/<n>/reviews/<id>/events` during the wait: the wait ends with exit `0`.
- `review-since` with a review needs the same kind of PR. Let a wait time out, submit a review with `POST pulls/<n>/reviews` and `event=COMMENT`, and rerun with the `since` of the first run: exit `0` at once. Rerun without `--since` too, which exits `124`, or the proof shows nothing.
- Without `--since`, a review submitted before the wait's first look is old. Run the binary itself under `script(1)`, and review once it prints `<login> waiting`.
- One account can't prove `review-changes`, another person's review, a withdrawn request or a skipped team on this repo, and Copilot can't be used here. Say that only the tests cover them.
- GitHub answers `GET /users/Copilot` with 404, and `copilot-pull-request-reviewer` without `[bot]` is an unrelated organization. Don't look Copilot up by either name.
