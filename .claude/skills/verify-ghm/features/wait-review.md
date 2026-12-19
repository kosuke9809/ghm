# Wait for a review

`ghm wait review --from <who>` polls a PR's reviews until `<who>` has submitted one since the wait began, and prints one JSON object. It exits 0 when everyone waited for has reviewed, 9 as soon as one requested changes, 2 when there is no one to wait for, 5 when no one has that name, and 124 at `--timeout`.

## Sub-features

- `review-arrives` exits 0 with `"state":"reviewed"`, and the review's `url`.
- `review-old` doesn't count a review from before the wait.
- `review-reply` keeps waiting after a reply to a thread, which GitHub records as a `COMMENTED` review with an empty body.
- `review-draft` counts a draft from before the wait once it's submitted.
- `review-changes` exits 9 with kind `changes_requested`.
- `review-requested` waits for everyone whose review is requested at the start, and drops who is withdrawn.
- `review-nobody` exits 2 with kind `no_reviewers` and a hint to pass `--from <login>`.
- `review-unknown` exits 5 at once for a name that is no user or bot.
- `review-timeout` exits 124 with the state so far on stdout, and a hint to run the same command again.

## How to get to it (user POV)

- `ghm wait review [<number> | <url> | <branch>] --from <who> --timeout <duration>`, where `<who>` is a login, `copilot`, an alias from `review_bots` in the config, or `requested`
- `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. PR #9 is merged, and no one is asked to review it.

- **Timeout.** Run `run review-timeout -- wait review 9 --from copilot --timeout 5s --json`. You get exit `124`, `"state":"waiting"` and kind `timeout` after about 5 seconds.
- **No one to wait for.** Run `run review-nobody -- wait review 9 --from requested --timeout 1m --json`. You get exit `2` and kind `no_reviewers` at once.
- **Unknown name.** Run `run review-unknown -- wait review 9 --from no-such-user-ghm-xyz-123 --timeout 1m --json`. You get exit `5` and kind `not_found` at once.
- **Organization.** Run `run review-org -- wait review 9 --from github --timeout 1m --json`. You get the same as for an unknown name, because an organization can't review.
- **Requested.** Find an open PR with `gh api 'repos/cli/cli/pulls?per_page=100' --jq '.[] | select(.requested_reviewers != []) | .number'`, then run `run review-requested -- wait review <n> -R cli/cli --from requested --timeout 12s --json`. `reviewers` lists the same logins as the PR's `requested_reviewers`.

## Gotchas

- `review-reply` and `review-draft` need a throwaway PR, so get the user's consent first. Its author can review it with `COMMENT` only, so wait with `--from <your login>`. Make a thread with `POST pulls/<n>/comments` before the wait, and reply to it during the wait: the wait goes on. Make a draft with `POST pulls/<n>/reviews` without `event` before the wait, and submit it with `POST pulls/<n>/reviews/<id>/events` during the wait: the wait ends with exit `0`.
- A review submitted before the wait's first look is old. Run the binary itself under `script(1)`, and review once it prints `<login> waiting`.
- One account can't prove `review-changes`, another person's review, a withdrawn request or a skipped team on this repo, and Copilot can't be used here. Say that only the tests cover them.
- GitHub answers `GET /users/Copilot` with 404, and `copilot-pull-request-reviewer` without `[bot]` is an unrelated organization. Don't look Copilot up by either name.
