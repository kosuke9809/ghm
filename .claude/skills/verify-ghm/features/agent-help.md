# Help for agents

`ghm agent-help` prints one JSON document about every command: what it does, its flags, its category and those of its flags, and what it is in gh. `ghm <command> --help --json` prints the same document for one command, or the commands of a group, and adds the fields of its `--json`, what its exit codes mean and what each flag does. `ghm help config` shows the config files and every key. None of them reads GitHub or the repository.

## Sub-features

- `agent-help` lists every command once, with `schema_version`, the exit codes, the categories, gh's exit codes and the recipes whose commands all exist.
- `help-json` gives one command, or a group's commands, in full, and takes `--jq`.
- `help-config` shows an example that sets every key.

## How to get to it (user POV)

- `ghm agent-help [--json [fields]] [--jq expression]`
- `ghm <command> --help --json [--jq expression]`, also `-h`, and on a group or the root
- `ghm help config`

## Driving it with ghm-verify

Preconditions: the doctor check passes. No network is needed, but the run uses the clone anyway.

- **Everything.** Run `$S run agent-help -- agent-help`. You get exit `0` and one JSON object on stdout. Its `commands` has every command that `ghm --help` and its groups list, and fewer than 30,000 bytes in all. None has `fields` or `exits`.
- **One command.** Run `$S run help-json -- pr create --help --json --jq '.commands[0].flags[0]'`. You get exit `0` and the first flag with what it does: `-a, --assignee login  Assign people by their login. Use "@me" to self-assign.`
- **Fields and exits.** Run `$S run help-json-full -- wait ci --help --json --jq '.commands[0] | {fields, exits}'`. You get both, and `exits` says when it exits `124`.
- **A group.** Run `$S run help-json-group -- wait -h --json --jq '[.commands[].command]'`. You get `["wait ci","wait event","wait mergeable","wait review"]`.
- **Root.** `ghm --help --json` prints the same bytes as `ghm agent-help`.
- **Config.** Run `$S run help-config -- help config`. Save its indented lines, without the two leading spaces, as `<run>/config/ghm/config.yml`. Then `$S run config-example -- wait review 1 --from copilot --timeout 1s --json` gets past the config and exits `124`. With a key that does not exist, such as `pr: {bogus: 1}`, the same run exits `2` with kind `invalid_config`. Delete the file afterwards. `doctor` does not read the config, so it proves nothing here.

## Gotchas

- `--help` that is the value of a flag, as in `pr create --title --help --json`, is a title, not a request for help. That run creates a pull request; use `--dry-run` if you try it.
- `agent-help` names a command only when this ghm has it. A recipe whose commands are not all built is left out, and `stack submit` never appears before `ghm stack submit` exists.
