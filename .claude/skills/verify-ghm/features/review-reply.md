# Reply to and resolve review threads

`ghm review reply` adds a reply to a review thread and prints the reply's URL. `ghm review resolve` marks a thread as resolved. Both take the `id` that `ghm review comments --json` prints, or the URL of any comment in the thread.

## Sub-features

- `review-dryrun` prints the one request each command would send, and sends nothing.
- `reply-real` adds the reply. It needs the user's consent for that specific write.
- `reply-to-reply` takes the URL of a reply and answers in the same thread.
- `resolve-real` resolves the thread through GraphQL, and adds a line to the local log. It needs the user's consent for that specific write.
- `resolve-again` succeeds for a resolved thread without a write.
- `review-bad-thread` exits 2 for something that isn't a thread, and 5 for a thread that doesn't exist.

## How to get to it (user POV)

- `ghm review comments <n> --json id,path,line,body`, then `ghm review reply <id> --body <text>` and `ghm review resolve <id>`
- `ghm review reply <comment-url> --body-file <file>`, with `-` for stdin
- `--dry-run`, `--json [fields]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes.
- A throwaway PR that you opened, with number `<n>` and at least one review comment. Add one with `gh api -X POST repos/kosuke9809/ghm/pulls/<n>/comments -f commit_id=<head sha> -f path=<file> -F line=<line> -f side=RIGHT -f body=<text>`. Never use someone else's PR.

- **Find the thread.** Run `run review-list -- review comments <n> --json`. `<thread>` is the `id` of an item, and `<reply-url>` is the `url` of its second comment, once it has one.
- **Dry-run.** Run `run reply-dryrun -- review reply <thread> --body x --dry-run --json`. You get one POST to `/repos/kosuke9809/ghm/pulls/<n>/comments/<id>/replies`, where `<id>` is the first comment's. Run `run resolve-dryrun -- review resolve <thread> --dry-run`. You get `POST /graphql` with a `resolveReviewThread` mutation and the thread's id. The local log doesn't change.
- **Reply.** Run `run reply-real -- review reply <thread> --body "From ghm"`. You get exit `0` and the URL `.../pull/<n>#discussion_r<id>`. The local log gains one line with target `#<n>` and status 201.
- **Reply to a reply.** Run `run reply-to-reply -- review reply <reply-url> --body y --json`. `threadId` is `<thread>`.
- **Resolve.** Run `run resolve-real -- review resolve <thread> --json id,isResolved`. You get `"isResolved":true`, and the local log gains one line with status 200. Read it back with `run resolve-readback -- review comments <n> --all --json id,isResolved`.
- **Resolve again.** Run the same command again. You get exit `0` and the same stdout, stderr says `the thread is already resolved`, and the local log doesn't change.
- **Not a thread.** Run `run review-bad-number -- review resolve <n> --json`. You get exit `2` with kind `usage`. Run `run review-bad-id -- review resolve PRRT_bogus --json`. You get exit `5` with kind `not_found`.

## Gotchas

- Leaving out `--dry-run` writes at once, and every `review reply` posts again. Nothing stops a duplicate.
- `--dry-run` still reads the thread, so it fails for one that doesn't exist. For a resolved thread, `review resolve --dry-run` prints `nothing to send`.
- ghm has no unresolve command. Use `gh api graphql` with `unresolveReviewThread` to undo a resolve.
- A thread id is global, but ghm refuses one from another repository than the base. It exits 2 and the hint says to pass `-R <thread repository>`; the write then goes to that repository.
