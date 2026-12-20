# Run a workflow

`ghm workflow run` starts a GitHub Actions workflow that has a `workflow_dispatch` trigger, and prints the URL of the run. It shows the request without sending it under `--dry-run`.

## Sub-features

- `workflow-dryrun` prints the one POST it would send, with the workflow's ID and the default branch filled in, and sends nothing.
- `workflow-selector` takes the workflow's file name, path, ID or name. The name ignores case.
- `workflow-inputs` sends `-f`, `-F` and `--json` inputs as strings.
- `workflow-json` reads the inputs from stdin. `--json` takes no fields here, unlike everywhere else in ghm.
- `workflow-missing` exits 5 for a workflow that the repository doesn't have.
- `workflow-refused` exits 2 with GitHub's reason when the workflow has no `workflow_dispatch` trigger or the ref doesn't exist.
- `workflow-real` starts a run. It needs the user's consent for that specific write.

## How to get to it (user POV)

- `ghm workflow run {<workflow-id> | <workflow-name> | <file>}`
- `--ref <branch or tag>`, `-f key=value`, `-F key=@file`
- `echo '{"key":"value"}' | ghm workflow run <file> --json`
- `--dry-run`

## Driving it with ghm-verify

Preconditions:

- The doctor check passes.
- `check.yml` on the default branch has no `workflow_dispatch` trigger. Check with `grep workflow_dispatch .github/workflows/check.yml` before `workflow-refused`, because that recipe sends a real request.
- For `workflow-real`, a workflow with the trigger on the default branch. This repository has none.

- **Dry-run.** Run `run workflow-dryrun -- workflow run check.yml --dry-run`. You get exit `0`, and stdout is `POST /repos/kosuke9809/ghm/actions/workflows/<id>/dispatches` with the body `{"ref": "main", "return_run_details": true}`. The local log doesn't change.
- **Selectors.** Run it again with `<id>`, `CHECK` and `.github/workflows/check.yml` in place of `check.yml`. You get the same path each time.
- **Inputs.** Run `run workflow-inputs -- workflow run check.yml -f a=1 -F b=true --dry-run`. The body has `"inputs": {"a": "1", "b": "true"}`.
- **Fields after --json.** Run `run workflow-json-fields -- workflow run check.yml --json url --dry-run`. You get exit `2`, and stderr is a JSON error that says `--json takes no fields here`.
- **Nothing on stdin.** Run `run workflow-json-empty -- workflow run check.yml --json --dry-run`. You get exit `2`, because `run` closes stdin.
- **Missing.** Run `run workflow-missing -- workflow run nope.yml`. You get exit `5`, and the local log doesn't change.
- **No trigger.** Run `run workflow-notrigger -- workflow run check.yml`. You get exit `2`, and stderr says `Workflow does not have 'workflow_dispatch' trigger`. This is a write that GitHub refused, so the local log gains a line with target `check.yml@main` and status 422.
- **Unknown ref.** Run `run workflow-noref -- workflow run check.yml --ref no-such-ref`. You get exit `2`, and stderr says `No ref found for: no-such-ref`. The local log gains a line.
- **Real run.** Run `run workflow-real -- workflow run <file>`. You get exit `0`, and stdout is `https://github.com/<owner>/<repo>/actions/runs/<run-id>`. Read it back with `run workflow-readback -- run view <run-id> --json event,headBranch`, which shows `workflow_dispatch` and the ref.

## Gotchas

- Leaving out `--dry-run` starts a run at once, and every call starts another one.
- `--dry-run` doesn't check the trigger, the ref or the inputs. Only GitHub does, when it gets the request.
- `run` closes stdin. To prove `--json` with inputs, pipe into the binary in `<run>/bin` with the same `XDG_*` variables.
- GitHub also lists workflows whose file was only ever on another branch, such as those of deleted throwaway branches, so a name can match one of them. Two active workflows with the same name exit 2 and list their files.
