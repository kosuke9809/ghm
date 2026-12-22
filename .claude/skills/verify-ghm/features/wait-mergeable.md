# Wait for a mergeable pull request

`ghm wait mergeable` polls a PR until GitHub calls it `clean`, and prints one JSON object. It exits 0 when it is clean, 9 when waiting cannot help, and 124 at `--timeout`.

## Sub-features

- `mergeable-clean` exits 0 with `"state":"mergeable"`, at once when the PR has not changed for 30 seconds.
- `mergeable-after-push` never reports the commit before the push, nor the new one before its checks have appeared. This also holds for a wait that runs in another checkout.
- `mergeable-new-pr` does not report a new PR before its checks have appeared.
- `mergeable-fail` exits 9 with kind `ci_failed` as soon as one check failed, required or not.
- `mergeable-conflict` exits 9 with kind `conflict`.
- `mergeable-draft` exits 9 with kind `draft`, though GitHub calls the draft `clean`.
- `mergeable-closed` exits 9 with kind `closed` or `merged`.
- `mergeable-timeout` exits 124 with the state so far on stdout.
- `mergeable-progress` shows the checks and the time left on stderr, redrawn every second and erased at the end, only when stderr is a terminal. With `TERM=dumb` it prints a line for each change instead.

## How to get to it (user POV)

- `ghm wait mergeable [<number> | <url> | <branch>] --timeout <duration>`
- `--json`, `--jq`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. PR #9 is merged. PRs #15 (conflict) and #25 (no CI) are closed without merging.

- **Merged.** Run `run mergeable-merged -- wait mergeable 9 --timeout 1m --json`. You get exit `9` and kind `merged`.
- **Closed.** Run `run mergeable-closed -- wait mergeable 25 --timeout 1m --json`. You get exit `9`, kind `closed` and `"mergeable_state":"clean"`.
- **No `--timeout`.** Run `run mergeable-usage -- wait mergeable 9`. You get exit `2` and a message that names `timeout`.

The others need open PRs, so get the user's consent for throwaway ones first. Replace `.github/workflows/check.yml` in their branches with one short job (`sleep 15`, or `sleep 5; exit 1` to fail), or delete it for a PR with no CI.

- **Clean.** Once the checks have passed, run `run mergeable-clean -- wait mergeable <n> --timeout 1m --json`. You get exit `0` after about a second.
- **After a push.** In the run's clone, check out the branch of a PR that is clean, push an empty commit, and run `wait mergeable --timeout 3m --json` at once. `head_sha` must be the new commit, and `checks` must hold its checks.
- **The false clean.** After another push, start waits 0 to 6 seconds later, each with `--timeout 7s`, so that they end before the checks can. Every one must exit `124`. Start some of them in another clone. To know that the false `clean` was there, poll `gh api repos/{owner}/{repo}/pulls/<n> --jq .mergeable_state` meanwhile.
- **Fail, conflict, draft.** Run `wait mergeable <n> --timeout 3m --json` on a PR with a failing check, one that conflicts with `main`, and a draft with no CI. You get exit `9` and the kinds `ci_failed`, `conflict` and `draft`.
- **Timeout.** While the checks run, run `run mergeable-timeout -- wait mergeable <n> --timeout 5s --json`. You get exit `124` and `"state":"pending"`.

## Gotchas

- The new head shows `clean` for only 1 to 2 seconds, 1 to 4 seconds after the push. A single wait can miss it, so start several.
- `blocked` and `behind` can't be proved on this repo, because `main` has no branch protection. For `blocked`, find a PR with `gh pr list -R cli/cli --json number,mergeStateStatus,isDraft` and run `wait mergeable <n> -R cli/cli --timeout 3s --json`. If no check failed and it isn't a draft, you get exit `124` and `"mergeable_state":"blocked"`. `has_hooks` exists only on GitHub Enterprise Server.
- Any change to the PR, such as marking a draft ready, makes `clean` wait up to 30 seconds again.
- `run --tty` sends stderr to a file, so it never shows progress. To see `mergeable-progress`, run the binary itself under `script(1)`.
