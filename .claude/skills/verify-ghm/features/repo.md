# Set the base repository

`ghm repo set-default` records the base repository, the one ghm reads and writes pull requests and issues in, as `git config ghm.base-repo` of the git repository. It is a local-write command and changes nothing on GitHub.

## Sub-features

- `repo-set` checks that the named repository exists on GitHub, records it, and prints `base repository set to <owner/repo>`.
- `repo-unknown` exits 5 for a repository GitHub doesn't have, and records nothing.
- `repo-choose` without a name chooses among the GitHub remotes, which needs a terminal.
- `repo-no-terminal` exits 2 without a name and without a terminal, and the hint names the command to run.

## How to get to it (user POV)

- `ghm repo set-default [<owner/repo>]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. `run` works in the scratch clone, so the setting goes to the clone's git config and never to the user's checkout.

- **Set.** Run `run setdef -- repo set-default kosuke9809/ghm`. You get exit `0` and `base repository set to kosuke9809/ghm`. `git -C <run>/repo config --get ghm.base-repo` prints `kosuke9809/ghm`.
- **Unknown.** Run `run setdef-bad -- repo set-default nosuch-owner-xyz/nosuch-repo-xyz`. You get exit `5` and a stderr that names the 404.
- **No terminal.** Run `run setdef-notty -- repo set-default`. You get exit `2`, and stderr says that no repository was given and stdin is not a terminal. The hint names `ghm repo set-default owner/repo` and `-R`.

## Gotchas

- `repo-choose` needs a terminal and a choice, so it isn't proved with `run`. Under `run --tty`, which answers nothing, you see the prompt `Which repository should ghm use as the base repository?` and its numbered list, and exit `2` with `invalid choice ""`.
