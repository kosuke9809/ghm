# Comment on an issue

`ghm issue comment` adds a comment to an issue, or to the conversation of a pull request, and prints the comment's URL. It shows the request without sending it under `--dry-run`.

## Sub-features

- `comment-dryrun` prints the one POST it would send, and sends nothing.
- `comment-real` adds the comment. It needs the user's consent for that specific write.
- `comment-pr` takes a pull request's number or URL, as `gh issue comment` does.
- `comment-nobody` exits 2 and names `--body` when there is no body and no terminal.
- `comment-missing` exits 5 for a number that doesn't exist.

## How to get to it (user POV)

- `ghm issue comment {<number> | <url>} --body <text>`
- `--body-file <file>`, with `-` for stdin
- `ghm issue comment <number>` at a terminal, which asks for one line
- `--dry-run`, `--json [fields]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes.
- For `comment-real` and `comment-pr`, a throwaway PR that you opened, with number `<n>`. Never use a real issue or someone else's PR.

- **Dry-run.** Run `run issue-comment-dryrun -- issue comment <n> --body x --dry-run --json`. You get exit `0`, and stdout is `{"operations":[{"method":"POST","path":"/repos/kosuke9809/ghm/issues/<n>/comments","body":{"body":"x"}}]}`. The local log doesn't change.
- **Real comment.** Run `run issue-comment-real -- issue comment <n> --body "From ghm"`. You get exit `0`, and stdout is the URL `.../pull/<n>#issuecomment-<id>`. The local log gains one line with target `#<n>`, status 201 and the same URL. Read it back with `run issue-comment-readback -- pr view <n> --json comments`.
- **URL and JSON.** Run `run issue-comment-url -- issue comment https://github.com/kosuke9809/ghm/pull/<n> --body y --json`. You get one object with `id`, `url`, `author`, `body` and `createdAt`. `id` is the one `pr view --json comments` shows for that comment.
- **No body.** Run `run issue-comment-nobody -- issue comment <n> --json`. You get exit `2`, and stderr says `--body is required when stdin is not a terminal`.
- **Missing.** Run `run issue-comment-missing -- issue comment 99999 --body x --json`. You get exit `5` with kind `not_found`. This is a write that GitHub refused, so the local log gains a line with status 404.

## Gotchas

- Leaving out `--dry-run` posts at once, and every run posts again. Nothing stops a duplicate.
- `--dry-run` doesn't check that the issue exists.
- `run` closes stdin, so `--body-file -` reads an empty body and exits 2. To prove it, run the binary in `<run>/bin` with a pipe and the same `XDG_*` variables.
- Under `--tty` the prompt `Body: ` reads end of file and the command exits 2.
