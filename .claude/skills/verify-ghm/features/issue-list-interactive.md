# Go through issues on a screen

`ghm issue list -i` shows the listed issues on a full screen, where a person reads one, comments on it, and closes or reopens it.

## Driving it

It needs a terminal, so `ghm-verify run` only shows the refusal: `run issue-screen-refused -- issue list -i -R <repo>` gives exit `2`. Drive the rest in tmux with `send-keys` and `capture-pane`, against a throwaway repository `<repo>`. Never use a real issue.

- **Comment.** `Enter` on an issue, `c`, type, `Ctrl+S`, then `Down` `Enter`. GitHub has one new comment. `Ctrl+S` and `Enter` alone post nothing.
- **Close and reopen.** `x`, `Down`, `Enter`, and the same again. `gh api repos/<repo>/issues/<n>` agrees each time.
- **Draft.** Type a comment and press `Ctrl+C`. The shell says where the text is, and `c` on that issue brings it back.
- **Log.** Each write is its own line in the local log, such as `"target":"#7 comment"`.
- **Many comments.** With `-R cli/cli --state all --search "comments:>100"`, only read: an issue shows its last 100 comments and how many came earlier.
