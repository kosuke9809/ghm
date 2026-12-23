# Create an issue

`ghm issue create` creates an issue and prints its URL. When you have an open issue with the same title and body, it returns that one.

## Driving it with ghm-verify

Preconditions: the doctor check passes, and you may write to a throwaway repository `<repo>`. Never create issues in a real one.

- **Dry-run.** Run `run issue-create-dryrun -- issue create -R <repo> --title x --label bug --dry-run --json`. You get exit `0` and one POST to `/repos/<repo>/issues`. The local log doesn't change.
- **Create, then again.** Run `run issue-create-real -- issue create -R <repo> --title "<unique>" --body same --json` twice in a row. The first has `existing: false`, the second the same `number` with `existing: true`. Count the issues with that title through `gh api`: there is one.
- **Unknown label.** `issue create -R <repo> --title x --label tpyo --json` exits `5` with kind `label_not_found`. There is no new issue and no label `tpyo`.

## Gotchas

- The REST list of issues lacks a new one for 2 to 7 seconds. Look with GraphQL, or by number.
- A lost answer is hard to cause on real GitHub. `TestIssueCreateMakesOneIssueWhateverGitHubAnswers` covers it.
