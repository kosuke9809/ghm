# Show a pull request's changes

`ghm pr diff` prints a pull request's diff the way gh does. Piped, it is byte for byte what GitHub sends. At a terminal it is colored, and control characters show as `^X`.

## Sub-features

- `pr-diff` prints the unified diff, and `--patch` prints one patch per commit.
- `pr-diff-names` lists the changed files, one per line, with `--name-only`.
- `pr-diff-color` colors the diff at a terminal, or as `--color {always|never|auto}` says.
- `pr-diff-too-large` exits 1 when GitHub refuses to make the diff, and says how to read the changes instead.

## How to get to it (user POV)

- `ghm pr diff [<number> | <url> | <branch>] [--patch | --name-only] [--color when]`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes. PR #10 is merged, and adds 10 lines to `CLAUDE.md` alone.

- **Diff.** Run `run pr-diff -- pr diff 10`. You get exit `0`, and stdout is the same as `gh pr diff 10`. It has no escape sequence.
- **Patch.** Run `run pr-diff-patch -- pr diff 12 --patch`. stdout is the same as `gh pr diff 12 --patch`, and has a `From <sha>` line for each commit.
- **Names.** Run `run pr-diff-names -- pr diff 10 --name-only`. stdout is `CLAUDE.md` alone.
- **Color.** Run `run pr-diff-tty --tty -- pr diff 10`. The added lines are green. With `--color never` there is no escape sequence, and without `--tty`, `--color always` brings the color back.
- **Too large.** Run `run pr-diff-too-large -- pr diff https://github.com/microsoft/TypeScript/pull/65909`. You get exit `1`, no stdout, and a stderr that gives GitHub's reason and two commands. The same command with `--name-only` exits `0` and lists 161 files.
- **Missing.** Run `run pr-diff-missing -- pr diff 99999`. You get exit `5`.

## Gotchas

- There is no `--json`, as in gh, so errors are always text. For files as JSON, use `ghm api repos/{owner}/{repo}/pulls/N/files`.
- `NO_COLOR` in your environment turns the color off at a terminal.
- GitHub lists at most 3000 files of a pull request. `--name-only` warns on stderr when it reaches that.
