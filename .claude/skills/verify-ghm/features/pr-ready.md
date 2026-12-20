# Mark a pull request ready

`ghm pr ready` takes a PR out of draft, and `--undo` turns it back into one. It prints the PR's URL. It uses GraphQL, because the REST API can't change the draft state.

## Sub-features

- `ready-dryrun` prints the one mutation and sends nothing.
- `ready-real` and `undo-real` change the state and add a line to the local log. They need the user's consent for that specific write.
- `ready-again` and `undo-again` succeed without a write when the PR is in the wanted state already.
- `ready-merged` exits 9 for a merged or closed PR.

## How to get to it (user POV)

- `ghm pr ready [<number> | <url> | <branch>]`, with `--undo` to go back to a draft
- `--dry-run`, `--json [fields]` with the fields of `ghm pr list`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes.
- A throwaway draft PR that you opened, with number `<n>`. Never use someone else's PR.

- **Dry-run.** Run `run ready-dryrun -- pr ready <n> --dry-run`. You get `POST /graphql` with a `markPullRequestReadyForReview` mutation. The local log doesn't change.
- **Ready.** Run `run ready-real -- pr ready <n>`. You get exit `0` and the PR's URL, and the local log gains one line with status 200. Read it back with `run ready-readback -- pr view <n> --json isDraft`, which prints `false`.
- **Ready again.** Run `run ready-again -- pr ready <n> --json number,isDraft`. You get exit `0` and `"isDraft":false`, stderr says `already ready for review`, and the local log doesn't change.
- **Undo.** Run `run undo-real -- pr ready <n> --undo --json number,isDraft`, then `run undo-again -- pr ready <n> --undo`. Both exit `0`. Only the first adds a line to the local log.
- **Merged.** Run `run ready-merged -- pr ready 1 --dry-run --json`. You get exit `9` with kind `merged`.

## Gotchas

- Leaving out `--dry-run` writes at once. Marking a PR ready notifies its code owners and requested reviewers.
- `--undo` exits 9 with kind `drafts_unavailable` where GitHub's plan has no drafts. ghm reads that from `planFeatures.draftPullRequests`. `kosuke9809/ghm` has drafts, so only the tests cover it.
