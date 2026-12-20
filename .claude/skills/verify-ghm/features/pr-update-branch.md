# Update a pull request branch

`ghm pr update-branch` has GitHub merge the base branch into a PR's branch, or with `--rebase` put the branch on top of the base branch. It prints the PR's URL. GitHub works in the background, and stderr names the `ghm wait ci` command to follow with.

## Sub-features

- `update-dryrun` prints the one request, with the head commit it covers, and sends nothing.
- `update-merge` and `update-rebase` update the branch and add a line to the local log. They need the user's consent for that specific write.
- `update-again` succeeds right after an update, with status `up_to_date`.
- `update-current` succeeds for a branch that isn't behind, without a write.
- `update-conflict` exits 7.
- `update-merged` exits 9 for a merged or closed PR.

## How to get to it (user POV)

- `ghm pr update-branch [<number> | <url> | <branch>]`, with `--rebase` to rebase instead of merge
- `--dry-run`, `--json [fields]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes.
- Throwaway PRs that you opened, based on a throwaway branch that you then pushed a commit to. Don't base them on `main`, because `main` would have to move. `<behind>` and `<behind2>` add a file each, `<current>` starts from the new commit, and `<conflict>` changes the line that the new commit changes. Never use someone else's PR.

- **Dry-run.** Run `run update-dryrun -- pr update-branch <behind> --dry-run`. You get a PUT to `/repos/kosuke9809/ghm/pulls/<behind>/update-branch` with `expected_head_sha`. With `--rebase` you get `POST /graphql` with `updateMethod:REBASE`. The local log doesn't change.
- **Merge, then again.** Run `run update-merge -- pr update-branch <behind>`, and right after it `run update-again -- pr update-branch <behind> --json status`. Both exit `0`. The first adds a line with status 202 to the local log. The second prints `"status":"up_to_date"`.
- **Read it back.** Run `run update-wait -- wait ci <behind> --timeout 5s --json head_sha`. `head_sha` is the new commit, and `gh api repos/kosuke9809/ghm/commits/<head_sha> --jq '.parents|length'` prints 2.
- **Rebase.** Run `run update-rebase -- pr update-branch <behind2> --rebase --json`. You get exit `0` and `"status":"updating"`. The new head has one parent.
- **Up to date.** Run `run update-current -- pr update-branch <current>`. You get exit `0`, stderr says `already up to date`, and the local log doesn't change.
- **Conflict.** Run `run update-conflict -- pr update-branch <conflict> --json`, and again with `--rebase`. Both exit `7` with kind `conflict`. The local log doesn't change, unless the base branch has just moved: GitHub then doesn't know of the conflict yet, so ghm sends the request, and the refusal adds a line.
- **Merged.** Run `run update-merged -- pr update-branch 1 --dry-run --json`. You get exit `9` with kind `merged`.

## Gotchas

- Leaving out `--dry-run` writes at once, and the new commit starts CI. `[skip ci]` in the PR's own commits doesn't cover a merge commit that GitHub makes.
- For about a second after an update, the PR still shows the old head. ghm reads the branch itself for that reason. A second run in that second sends a request that GitHub refuses as up to date, so the local log gains a line with status 422.
- A rebase can conflict where a merge doesn't, and only GitHub can tell. That run exits 7 too, but it adds a line to the local log.
- A fork that doesn't let maintainers edit needs a second account, so only the tests cover it.
