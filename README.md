# ghm

git の資格情報（Git Credential Manager など）を使って、GitHub の日常操作をする CLI。人もエージェント（Claude Code など）も同じコマンドを使う。資格情報は表示も保存もしない。

仕様は GitHub の Issue にある。全体の順番は #28、共通の約束は #29。

## インストール

Linux と macOS（amd64・arm64）に入れられる。[Releases](https://github.com/kosuke9809/ghm/releases) の最新版を、チェックサムを確かめてから `~/.local/bin/ghm` に置く。

```sh
curl -fsSL https://raw.githubusercontent.com/kosuke9809/ghm/main/install.sh | sh
ghm --version
```

版を決めるには `| sh -s -- v0.1.0`、置き場所を変えるには `GHM_INSTALL_DIR=/usr/local/bin` を付ける。`~/.local/bin` が PATH に無ければ、スクリプトが知らせる。実行前に中身を読みたいときは、`install.sh` を先に保存して読む。

手で入れるなら、次のとおり。

```sh
VERSION=v0.1.0   # 最新は Releases を見る
OS=linux         # linux か darwin
ARCH=amd64       # amd64 か arm64
BASE=https://github.com/kosuke9809/ghm/releases/download/$VERSION
curl -fsSLO "$BASE/ghm_${VERSION}_${OS}_${ARCH}.tar.gz"
curl -fsSLO "$BASE/checksums.txt"
grep " ghm_${VERSION}_${OS}_${ARCH}.tar.gz\$" checksums.txt | sha256sum -c -   # macOS は shasum -a 256 -c -
tar -xzf "ghm_${VERSION}_${OS}_${ARCH}.tar.gz"
install -m 755 "ghm_${VERSION}_${OS}_${ARCH}/ghm" ~/.local/bin/ghm             # ~/.local/bin が PATH にあること
ghm --version
```

Go が入っていれば、`go install github.com/kosuke9809/ghm/cmd/ghm@latest` でも入る（この場合 `ghm --version` は `dev` と出る）。署名はまだない。チェックサムは、ダウンロードが壊れていないことだけを確かめる。

ghm は資格情報を自分では持たない。git の資格情報ヘルパー（Git Credential Manager など）が GitHub の資格情報を返す状態にして、`ghm doctor` で確かめる。

## リリースを作る

`v` で始まるタグ（`v0.1.0` など）を push すると、`.github/workflows/release.yml` が [GoReleaser](https://goreleaser.com)（設定は `.goreleaser.yaml`）で4つのバイナリと `checksums.txt` を作り、Release に載せる。手元で試すには `go run github.com/goreleaser/goreleaser/v2@latest release --snapshot --clean`（`dist/` に出る。何も公開しない）。

## ビルド

```sh
go build -o ghm ./cmd/ghm
```

## エージェントから使う

- `ghm agent-help` が、全コマンドの用途・フラグ・出力の形・終了コード・区分・gh との違いを1つの JSON で返す。1コマンド分は `ghm <command> --help --json`。
- `ghm skill export` が Claude Code 用の SKILL.md を出す。stderr には区分から作った許可設定の例が出る。ghm を更新したら作り直す。
- 終了コードは `ghm help exit-codes`、設定ファイルは `ghm help config`。

## コマンド

下の表はコマンドの定義から作る。コマンドを足したり説明を変えたりしたら、`make generate` で作り直す。

<!-- BEGIN commands -->
| Command | What it does | Category |
| --- | --- | --- |
| `ghm agent-help` | Describe every command in one JSON document, for agents | read |
| `ghm api` | Make an authenticated GitHub API request | irreversible; read without `--field`, `--input`, `--method`, `--raw-field` |
| `ghm branch clean` | Delete the local branches that are merged | irreversible |
| `ghm ci logs` | Show why the CI checks of a pull request failed | read |
| `ghm ci rerun` | Run the failed CI jobs of a pull request again | remote-write |
| `ghm ci status` | Show the CI checks of a pull request | read |
| `ghm ci watch` | Show the CI checks of a pull request until they have all finished | read |
| `ghm doctor` | Check git, the base repository, the credential and the GitHub API | read |
| `ghm issue comment` | Add a comment to an issue or pull request | remote-write |
| `ghm issue list` | List issues in the base repository | read |
| `ghm issue view` | Show an issue | read |
| `ghm pr checkout` | Check out a pull request in the local repository | local-write |
| `ghm pr checks` | Show the CI checks of a pull request | read |
| `ghm pr context` | Show all it takes to fix a pull request, in one bounded result | read |
| `ghm pr create` | Create a pull request, or return the open one for the branch | remote-write; read with `--web` |
| `ghm pr diff` | Show the changes in a pull request | read |
| `ghm pr list` | List pull requests in the base repository | read |
| `ghm pr merge` | Merge a pull request | irreversible |
| `ghm pr open` | Open a pull request in the browser | read |
| `ghm pr ready` | Mark a draft pull request as ready for review | remote-write |
| `ghm pr review` | Approve, request changes on, or comment on a pull request | remote-write |
| `ghm pr sync` | Take the base branch into the current branch's pull request, locally | local-write; remote-write with `--push` |
| `ghm pr update-branch` | Bring a pull request's branch up to date with its base branch, on GitHub | remote-write |
| `ghm pr view` | Show a pull request and whether it can merge | read |
| `ghm repo set-default` | Record the base repository for this git repository | local-write; read with `--view` |
| `ghm review comments` | List the unresolved review threads of a pull request | read |
| `ghm review reply` | Reply in a review thread | remote-write |
| `ghm review resolve` | Resolve a review thread | remote-write |
| `ghm run list` | List GitHub Actions runs, newest first | read |
| `ghm run rerun` | Run the failed jobs of a workflow run again | remote-write |
| `ghm run view` | Show a GitHub Actions run, its jobs and their logs | read |
| `ghm run watch` | Show the jobs of a GitHub Actions run until it has finished | read |
| `ghm search code` | Search code across GitHub | read |
| `ghm search issues` | Search issues across GitHub | read |
| `ghm search prs` | Search pull requests across GitHub | read |
| `ghm skill export` | Print a SKILL.md for Claude Code that teaches ghm | read |
| `ghm stack add` | Add a branch on top of the stack | local-write |
| `ghm stack checkout` | Check out a stack by stack number, pull request or branch | local-write |
| `ghm stack down` | Move down the stack, toward the trunk | local-write |
| `ghm stack init` | Start a stack of branches | local-write |
| `ghm stack merge` | Merge a stack up to a pull request | irreversible |
| `ghm stack push` | Push the branches of the stack | remote-write |
| `ghm stack rebase` | Rebase the stack's branches onto each other, without pushing | local-write |
| `ghm stack submit` | Push the stack and make its pull requests and GitHub stack | remote-write |
| `ghm stack sync` | Take the trunk's changes into the stack, and push every branch | remote-write |
| `ghm stack unstack` | Unstack a stack on GitHub and forget it here | irreversible; local-write with `--local` |
| `ghm stack up` | Move up the stack, away from the trunk | local-write |
| `ghm stack view` | Show the stack and the state of its pull requests | read |
| `ghm status` | Show the issues, pull requests and mentions that concern you, across repositories | read |
| `ghm wait ci` | Wait for the CI checks of a pull request to finish | read |
| `ghm wait mergeable` | Wait for a pull request to become mergeable | read |
| `ghm wait review` | Wait for someone to review a pull request | read |
| `ghm workflow run` | Run a workflow by creating a workflow_dispatch event | remote-write |
<!-- END commands -->
