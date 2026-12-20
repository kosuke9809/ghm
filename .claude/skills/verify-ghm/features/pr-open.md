# Open a pull request in the browser

`ghm pr open` opens a pull request's page in the browser, exactly as `ghm pr view --web` does.

## Sub-features

- `pr-open` opens a pull request by number, URL or branch, or the one for the current branch.

## How to get to it (user POV)

- `ghm pr open [<number> | <url> | <branch>]`
- `ghm pr view --web [<number> | <url> | <branch>]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. PR #10 is merged from `docs/rule-table`.
- `$BROWSER` names a stand-in, so that the user's browser stays closed. Make one that writes down the URL:

```sh
printf '#!/bin/sh\necho "$@" >> /tmp/ghm-opened\n' > /tmp/ghm-browser && chmod +x /tmp/ghm-browser
```

- **By number.** Run `BROWSER=/tmp/ghm-browser $S run pr-open -- pr open 10`. You get exit `0`, no stdout, stderr `Opening <url> in your browser.`, and `/tmp/ghm-opened` has `https://github.com/kosuke9809/ghm/pull/10`.
- **By branch.** Run the same with `pr open docs/rule-table`. The URL is the same.

## Gotchas

- Never run it without the stand-in. It opens the user's browser.
- It does not check that the number exists. GitHub's page says so.
