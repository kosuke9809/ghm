# Review a pull request

`ghm pr review` submits one review (`--approve`, `--request-changes` or `--comment`) and prints its URL. The review names the commit that was the PR's head when ghm started, and stderr shows that commit.

## Sub-features

- `review-incomplete` exits 2 before any request when the kind or a needed body is missing.
- `review-dryrun` prints the one request, with its `commit_id`, and sends nothing.
- `review-real` submits the review and adds a line to the local log. It needs the user's consent for that specific write.
- `review-own` exits 2 for `--approve` and `--request-changes` on your own PR, without a write.
- `review-ask` asks for the kind and the body at a terminal.

## How to get to it (user POV)

- `ghm pr review [<number> | <url> | <branch>]` with `--approve`, `--request-changes` or `--comment`, and `--body <text>` or `--body-file <file>`
- The short flags `-a`, `-r`, `-c`, `-b` and `-F`
- `--dry-run`, `--json [fields]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes.
- A throwaway PR that you opened, with number `<n>` and head `<sha>`. Never use someone else's PR.

- **Incomplete.** Run `run review-none -- pr review <n>`, then `run review-nobody -- pr review <n> --comment`. Both exit `2` and name the missing flag.
- **Dry-run.** Run `run review-dryrun -- pr review <n> --comment --body x --dry-run --json`. You get one POST to `/repos/kosuke9809/ghm/pulls/<n>/reviews` with `"commit_id":"<sha>"`. The local log doesn't change.
- **Real.** Run `run review-real -- pr review <n> --comment --body "From ghm"`. You get exit `0`, the URL `.../pull/<n>#pullrequestreview-<id>` on stdout and `<sha>` on stderr. The local log gains one line with target `#<n>` and status 200. Read it back with `gh api repos/kosuke9809/ghm/pulls/<n>/reviews --jq '.[-1]|[.state,.commit_id]'`.
- **Your own PR.** Run `run review-own -- pr review <n> --approve --json`. You get exit `2` with kind `own_pull_request`, and the local log doesn't change.
- **Ask.** Run `run review-ask --tty -- pr review <n>`. You get the three kinds and `Number:`. Nothing answers, so it exits `2`.

## Gotchas

- Leaving out `--dry-run` writes at once, and every run submits another review. GitHub can dismiss an approval, but it can't delete a submitted review.
- An approval can't be proved live with one account, because GitHub refuses it on your own PR. The tests cover it.
- A push between reading the changes and running ghm is part of the review. Compare the commit ghm prints with the one you read.
