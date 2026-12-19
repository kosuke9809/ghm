# GCM認証で動くGitHub CLI 仕様（改訂版）

2026年12月19日 · @上畠康輔

初版の仕様に、設計の詰め（35項目）で決まったことを反映した版。用語は [GLOSSARY.md](../GLOSSARY.md) に合わせる。

## 目的と背景

git の資格情報（主に Git Credential Manager、以下 GCM）を使い、人とエージェント（Claude Code など）が同じ1本の Go コマンドで GitHub の日常操作をできるようにする。

- 想定する環境: gh を使えない、またはトークンを手元に置きたくない環境。gh はトークンを画面やファイルに出力できるため、使わない方針のところがある。
- そうした環境では、GCM からトークンを取り出して用途ごとにスクリプトを書くことになりがちで、毎回スクリプトを作る手間がかかる。
- このCLIは git からその都度資格情報を読み、外に出さずに GitHub API を呼ぶ。人は普段の開発で、エージェントは Bash から同じコマンドを使う。
- コマンド名（バイナリ名）は `ghm`。

## 作りの約束

資格情報は毎回 git から読んでメモリだけに置き、どこにも残さない。出力は人向けと JSON の2通り。書き込みは区分に応じた確認を通し、記録を残す。

### 実装と配布

- Go、1バイナリ。GitHub Releases で配布する。置き場所・チェックサムや署名・対応OS・プラグインの配布場所は実装の後で決める。
- CLIの骨組みは cobra。API は [go-github](https://github.com/google/go-github) を使う。v93.0.0（2026-12-19時点の master）にはスタックAPI（ListStacks・CreateStack・GetStack・AddToStack・Unstack）と非同期マージ（MergeAsync・GetMergeAsyncResult）が入っている。
- go-github に無い操作は生の REST 呼び出しにする。確認できた範囲では Copilot レビュー依頼（`POST /repos/{owner}/{repo}/pulls/{n}/copilot-code-review`）が該当する。
- REST にない操作だけ GraphQL を使う。レビュースレッドが解決済みかどうか（`reviewThreads.isResolved`）と、スレッドの解決（`resolveReviewThread`）が該当する。GraphQL クライアントをライブラリにするか生のクエリにするかは実装のときに決める。
- `X-GitHub-Api-Version` はスタックと非同期マージで `2026-03-10` を送る。go-github の既定は `2022-11-28` なので、クライアント生成時に指定する。

### 認証

1. コマンドを実行するたびに `git credential fill` を呼ぶ。入力は `protocol=https`、`host=github.com`、それに後述のアカウント指定。
2. 資格情報ヘルパーの種類は問わない（GCM、osxkeychain、libsecret、store など）。名前に GCM とあるが、目的は「トークンを手元に出さない」ことで、GCM に限ることではない。平文で保存するヘルパーを使っているときは `doctor` が警告する。
3. 常に非対話で呼ぶ。`GCM_INTERACTIVE=never` と `GIT_TERMINAL_PROMPT=0` を付け、GCM のブラウザログインや入力ダイアログを出さない。資格情報が取れなければ終了コード3で止め、ログインの方法（例: `git fetch` を一度実行する）を案内する。
4. 返ってきた `password` をトークンとしてメモリにだけ置き、HTTP クライアントに渡す。
5. 保存しない。表示しない。環境変数に入れない。ログ・デバッグ出力・エラー文・`--dry-run` の表示に出さない。HTTP ダンプでは `Authorization` ヘッダーを伏せる。
6. `git credential approve` と `reject` は呼ばない。401 が返っても保存済みの資格情報を消さず、終了コード3で再ログインを案内する。権限の足りないトークンや一時的な401で、ユーザーの資格情報を壊さないため。
7. login・token・auth 系のコマンドは作らない。
8. アカウントは ghm 独自の設定を持たず、git に従う。remote URL の `user@` と、git の `credential.https://github.com.username` を `git credential fill` に渡す。どちらも無ければヘルパーの既定に任せる。こうすると `git push` と ghm が必ず同じアカウントで動く。
9. ホストは対象リポジトリの remote URL から決める。対象は `github.com`（GitHub Enterprise Cloud を含む）だけで、それ以外のホストならエラーにする。GitHub Enterprise Server は将来対応するときに、ホストの設定も合わせて考える。
10. 資格情報を送る先は `api.github.com` と `uploads.github.com` だけ。`ghm api` に別のホストの完全なURLを渡したり、`--header` で `Authorization` を指定したりすると、終了コード2で止める。

### 対象リポジトリ

- 対象リポジトリは gh と同じ順で探す。remote の `upstream`、`github`、`origin` の順に見る。
- どれを対象リポジトリにするかは `git config ghm.base-repo` に記録する。決まっていないとき、TTY なら選ばせる。非TTY ならエラー（終了コード2）にして、「`ghm repo set-default owner/repo` を実行するか、`-R` を付けてください」と出す。
- gh と同じ `-R/--repo owner/repo` で、その場で指定することもできる。
- 作業リポジトリ（push する先）は、ブランチの upstream の remote から決める。

### 出力

- 人向けは表形式。`--json` を付けると機械向けの JSON になる。
- `--json` は gh と同じく項目リストを任意で取る。`--json` だけなら全項目、`--json number,title` なら指定した項目だけを出す。`--fields` は作らない。
- `--jq` で gh と同じ jq 式も使える（Go の jq ライブラリで実装）。
- 一覧の既定件数は少なめ（例: 20件）。`--limit` で増やす。
- 結果は stdout、エラーと進捗は stderr。
- `--json` を付けたときは、エラーも stderr に JSON で出す。形は `{"error": {"code": 4, "kind": "sso_required", "message": "...", "hint": "...", ...}}`。`kind` は終了コードより細かい分類（`sso_required`、`missing_scope`、`rate_limited`、`locked` など）で、場面に応じて `org` などの項目を足す。

### 出力の版

- JSON の形（エラーの JSON も含む）と終了コード表は、整数の「出力の版」で管理する。ghm 本体のバージョンとは別に持つ。
- 版を上げるのは、項目の削除・改名・意味の変更、終了コードの変更のときだけ。項目の追加では上げない。
- 版は出力ごとには入れず、`agent-help` と `ghm --version` に `schema_version` として出す。

### 区分

各コマンドは次の4つの区分のどれか1つに入る。区分は agent-help に載せ、確認の要否と Claude Code の許可設定はこれで決まる。

| 区分 | 意味 | 確認 | フックでの自動許可 |
| --- | --- | --- | --- |
| 読むだけ | 手元にもリモートにも何も変えない | 不要 | する |
| 手元だけ書く | 手元のリポジトリだけを変え、git で元に戻せる | 不要 | しない（通常の確認） |
| リモートに書く | GitHub 上を変えるが、後から取り消しや修正ができる | 不要 | しない（通常の確認） |
| 戻せない | 元に戻せない、または影響を見通せない | `--yes` 必須 | しない（通常の確認） |

- フラグによって区分が変わるコマンドがある（`pr sync --push`、`stack unstack --local` など）。agent-help にはフラグごとの区分も載せる。

### 安全

- 標準入力が TTY でないときは質問しない。足りない値があればエラーで止まり、どのフラグが要るかを返す。
- 「戻せない」操作は `--yes` が無いと実行しない。TTY なら確認を出し、非TTY なら終了コード2で止める。
- `ghm api` は「戻せない」に入るが、GET（gh と同じく、`--method`・`-f/--field`・`-F/--raw-field`・`--input` のどれも無いとき）は `--yes` 無しで実行できる。それ以外のメソッドは `--yes` 必須。
- 書き込み系（手元だけ書く・リモートに書く・戻せない）は全部 `--dry-run` を持つ。送るリクエストやする操作の中身を表示して終わる。
- 手元ログ: 「リモートに書く」と「戻せない」の操作（`api` は GET 以外）を実行のたびに1行ずつ残す。中身は日時・リポジトリ・コマンド・対象（PR番号など）・結果（HTTP ステータス、作成・変更したもののURL）。トークンは残さない。`--dry-run` は残さない。「手元だけ書く」は git の reflog に残るので残さない。置き場所は `~/.local/state/ghm/` で JSONL 形式、30日で消す。
- 終了コードは用途ごとに分ける（終了コード表を参照）。

### 分かりやすいエラー

- SSO 許可切れ: 403 で SSO のヘッダーが付いたら、どの組織の SSO 許可が要るかを出す（`kind: "sso_required"`）。
- 権限不足: 403・404 で、トークンに足りない権限の候補を出す（`kind: "missing_scope"`）。
- API 上限: 残り回数と回復時刻を出す。一次・二次レート制限とも、最大60秒待って再試行し、それでも回復しなければ終了コード6で終わる（`kind: "rate_limited"`）。

### 冪等

- `pr create`: 同じブランチから開いている既存PRがあれば、作らずに既存PRを返す（終了コード0、JSON に `existing: true`）。gh はこの場合エラーで止まるが、エージェントがやり直しても安全なように ghm は既存PRを返す。
  - 既存PRの内容は更新しない。指定した内容と違う項目（食い違い）は `mismatches: ["title", "draft", ...]` に入れ、stderr に警告を出す。
  - base が食い違うときだけは、取り違えの危険が大きいので終了コード9にする。
  - 既存PRを返すとき、指定したレビュアーとラベルのうち、まだ付いていないものだけを付け直す。
- `review reply`・`issue comment` の二重投稿は防がない（繰り返せばそのまま投稿される）。

## コマンド一覧

入れるコマンドは下の表の通り。「区分」は前の節の4つ。「段階」は最初に作る範囲の提案（第1弾 / 第2弾 / 第3弾）。

| グループ | コマンド | 内容 | 区分 | 段階 |
| --- | --- | --- | --- | --- |
| pr | create | テンプレート適用、レビュアー・ラベル、`--closes` で Issue 紐付け（gh にない独自フラグ）、`--reviewer copilot` で Copilot にレビュー依頼。既存PRがあればそれを返す | リモートに書く | 第1弾 |
| pr | list | 自分・担当・状態で絞り込み | 読むだけ | 第1弾 |
| pr | view | 詳細とマージ可否（mergeable、必須チェック、レビュー状態） | 読むだけ | 第1弾 |
| pr | open | ブラウザで PR を開く（`ghm pr view --web` でも同じ） | 読むだけ | 第2弾 |
| pr | checkout | PR のブランチを手元に取得 | 手元だけ書く | 第2弾 |
| pr | diff | 差分を表示 | 読むだけ | 第2弾 |
| pr | merge | マージ。スタックのPRは非同期マージAPIを使う | 戻せない | 第2弾 |
| pr | review | approve / request-changes / comment を送る | リモートに書く | 第2弾 |
| pr | ready | ドラフトをレビュー可能にする | リモートに書く | 第2弾 |
| pr | context | 説明・差分・未解決コメント・落ちたCIのログ要点・コンフリクト箇所を1つの JSON にまとめる | 読むだけ | 第2弾 |
| pr | sync | ベースを手元で取り込む。コンフリクト時は止めてファイル一覧を返す | 手元だけ書く（`--push` 付きはリモートに書く） | 第2弾 |
| pr | update-branch | gh と同じく、サーバー側でベースを取り込む | リモートに書く | 第2弾 |
| ci | status | PR やブランチのチェック状態（`ghm pr checks` でも同じ） | 読むだけ | 第1弾 |
| ci | logs | 失敗したテスト名とエラー部分だけ抜き出す（ログ全体は `--full`、または `ghm run view --log-failed`） | 読むだけ | 第2弾 |
| ci | watch | 終わるまで表示を更新し続ける（人向け。`ghm run watch`・`ghm pr checks --watch` でも同じ） | 読むだけ | 第2弾 |
| ci | rerun | 失敗したジョブを再実行（`ghm run rerun --failed` でも同じ） | リモートに書く | 第2弾 |
| workflow | run | workflow_dispatch で起動 | リモートに書く | 第2弾 |
| review | comments | 未解決のレビューコメント一覧 | 読むだけ | 第1弾 |
| review | reply | コメントに返信 | リモートに書く | 第2弾 |
| review | resolve | スレッドを解決済みにする | リモートに書く | 第2弾 |
| issue | list | 担当・メンション・ラベル・マイルストーンで絞り込み | 読むだけ | 第1弾 |
| issue | view | Issue の詳細 | 読むだけ | 第1弾 |
| issue | comment | コメントを書く | リモートに書く | 第2弾 |
| wait | ci | CI が終わるまで待つ | 読むだけ | 第2弾 |
| wait | review | `--from` で指定した相手のレビューを待つ（ボット別名・ユーザー名・requested） | 読むだけ | 第2弾 |
| wait | mergeable | マージ可能になるまで待つ | 読むだけ | 第2弾 |
| stack | init | 新しいスタックを始める | 手元だけ書く | 第3弾 |
| stack | add | スタックの上に新しいブランチを積む | 手元だけ書く | 第3弾 |
| stack | submit | 各ブランチを push し、PR を作って GitHub のスタックにまとめる | リモートに書く | 第3弾 |
| stack | sync | トランクの変更をスタック全体に取り込み、push する | リモートに書く | 第3弾 |
| stack | rebase | スタック全体をまとめて付け替える（push しない） | 手元だけ書く | 第3弾 |
| stack | view | スタックの並びと各PRの状態 | 読むだけ | 第3弾 |
| stack | up / down | 上下のブランチへ移動 | 手元だけ書く | 第3弾 |
| stack | checkout | スタック番号・PR番号・ブランチ名でスタックを手元に取得 | 手元だけ書く | 第3弾 |
| stack | push | スタックの全ブランチを push する（PR は作らない） | リモートに書く | 第3弾 |
| stack | unstack | GitHub のスタックを解き、手元の記録も消す | リモートに書く（`--local` は手元だけ書く） | 第3弾 |
| stack | merge | 指定PRまでをまとめてマージ（非同期マージ） | 戻せない | 第3弾 |
| repo | set-default | 対象リポジトリを記録する（`--view`、`--unset`） | 手元だけ書く | 第1弾 |
| status | （単独） | リポジトリ横断で自分に関係する PR・Issue・レビュー依頼 | 読むだけ | 第2弾 |
| search | （単独） | PR・Issue・コードの検索（search prs / issues / code） | 読むだけ | 第2弾 |
| release | create | リリースを作る | 戻せない | 第3弾 |
| api | （単独） | 任意の REST 呼び出し。メソッド制限なし（逃げ道）。GET は `--yes` 不要 | 戻せない | 第1弾 |
| branch | clean | マージ済みのローカルブランチを消す | 戻せない | 第2弾 |
| doctor | （単独） | 資格情報が取れるか（どのヘルパーから取ったか）、remote、対象リポジトリ、API 残り回数を確認（トークンは表示しない） | 読むだけ | 第1弾 |
| help / agent-help / skill export | — | 「エージェント向け機能」の節を参照 | 読むだけ | 第1弾（help）/ 第2弾（他） |

### コマンドごとの細かい挙動

#### pr create

- 手元のブランチを push しない。作業リポジトリに同じ名前のブランチが無い、または手元より遅れているときは終了コード2で止め、「先に `git push -u <remote> <branch>` を実行してください」と出す。gh の非TTY時と同じ挙動。
- PR はできたが、レビュアー・ラベルなどの付与に失敗したときは、終了コード0で PR を返す。JSON に `warnings: [{"step": "reviewer", "error": "..."}]` を入れ、stderr に警告を出す。もう一度 `pr create` を実行すれば、足りないものだけを付け直す（冪等の節を参照）。

#### pr sync

- 既定は merge で取り込む（強制 push が要らず、レビュー中のコメント位置も崩れにくいため。gh の `pr update-branch` の既定とも同じ）。`--rebase` で切り替えられ、`.ghm.yml` の `pr.sync: rebase` でリポジトリごとの既定も変えられる。
- 既定では手元で取り込むだけで push しない。`--push` を付けると、取り込んだあとに push する（rebase したときは `--force-with-lease`）。エージェントは、コンフリクトを解いたあとに `--push` を付けてもう一度呼ぶ。
- コンフリクトしたら止めて、コンフリクトしたファイルの一覧を返す（終了コード7）。解消は Claude Code に任せる。
- スタックのブランチでは使えない。`stack sync` を使うよう案内する。

#### pr context

- エージェントのコンテキストを使い切らないよう、出力に上限を設ける。
- 差分は既定でファイル一覧とファイルごとの変更行数だけ。`--diff` で本文を入れる。
- CI のログの要点は、失敗1件につき既定で最大50行。
- 省いた部分は `truncated: ["diff", ...]` に書き、どのコマンドで全部取れるかも入れる。
- head のコミット（sha）、`mergeable_state`、ログの抜粋ごとのジョブの URL も入れる。どのコミットの結果かと、続きをどこで読めるかが、この出力だけで分かるようにするため。
- matrix のジョブが同じ内容で失敗したときは、抜粋を1つにまとめてジョブ名を並べる。同じログを繰り返して上限を使わないため。

#### ci status / ci logs

- `ci status` は、成功なら0、失敗なら8、まだ終わっていない（未完了）なら10を返す。未完了のときは「待つなら `ghm wait ci`」と案内する。
- `ci logs` と `ci rerun` の対象は GitHub Actions だけ。Actions 以外のチェックしか失敗していないときは、名前・結果・`details_url` を並べて終了コード0にし、「ログは外部サービスにあります」と出す。全文は `--full` で出す。
- 抜き出すのは、失敗したステップの中の次の行。どれにも当たらなければ、そのステップの最後の50行（`go: downloading` の行は除く）を出す。
  - `##[error]` の行と、その前の3行
  - `--- FAIL:`・`panic:`・`# <パッケージ>` で始まるかたまり（それぞれ最大20行）
  - `FAIL\t<パッケージ>` と `make: ***` の行（必ず入れる）
- Actions のログの API は、`blob.core.windows.net` の下の、毎回変わるホストへリダイレクトする。資格情報を送る先は GitHub の API ホストだけなので、リダイレクト先は資格情報を持たない別のクライアントで取る。

#### branch clean

- 次のどちらかに当てはまるブランチをマージ済みとみなす。squash マージや rebase マージも拾うため、GitHub 上のPRの状態も見る。
  - GitHub 上で、そのブランチを head とするPRがマージ済み
  - `git branch --merged` に含まれる
- 今いるブランチ、既定のブランチ、まだ push されていないコミットがあるブランチは消さない。
- `--dry-run` で消す対象を出す。

### スタックの実装メモ

スタックのサブコマンド名・フラグ・挙動は [gh-stack](https://docs.github.com/en/pull-requests/reference/stacked-prs-cli-commands) に合わせる。違うのは、非TTYのときの扱いと終了コードだけ。

- サーバー側は GitHub 公式のスタックPRを使う。REST: `GET/POST /repos/{owner}/{repo}/stacks`、`GET /stacks/{stack_number}`、`POST /stacks/{stack_number}/add`、`POST /stacks/{stack_number}/unstack`（[REST docs](https://docs.github.com/en/rest/pulls/stacks)）。
- スタックを変更できるのは REST だけ。GraphQL は読むだけ（[APIとWebhook](https://docs.github.com/en/pull-requests/reference/stacked-pull-requests-apis-and-webhooks)）。
- スタックのPRは非同期マージAPIでしかマージできない。`PUT /repos/{owner}/{repo}/pulls/{n}/merge-async` で依頼し、返った番号で `GET .../merge-async/{uuid}` をポーリングする。指定PRまでの全PRがまとめてマージされる（[changelog](https://github.blog/changelog/2026-10-01-github-async-merge-api-generally-available)）。
- add と unstack は他の更新と重なると409を返す。短い待ちを入れて再試行する。

#### 手元のスタックの保存

- 手元のスタックは `$(git rev-parse --git-common-dir)/ghm/` に保存する。gh-stack と同じく git の共通ディレクトリに置くので、どの worktree からでも同じスタックが見える。gh-stack の状態ファイルは形式が公開されていないので、読み書きできる互換は作らない。
- 同時に実行されないようロックをかける。ロックが取れなければ数秒待ち、それでも取れなければ終了コード9（`kind: "locked"`）で終わる。
- `stack init` は、gh-stack と同じく `git rerere` を有効にする（リポジトリの設定 `--local` に限る）。有効にしたことを出力に出す。

#### 手元のスタックと GitHub のスタックが食い違うとき

- 正本はブランチによって分かれる。submit 済みのブランチの並びは GitHub のスタック、まだ submit していない上側のブランチは手元のスタックが正本。
- GitHub のスタックが手元より先に進んでいるだけ（手元の並びが GitHub 側の先頭部分になっている）なら、足りない分を手元に自動で足す。
- どちらも相手の先頭部分になっていない（分岐している）とき:
  - TTY なら、gh-stack と同じ3つの選択肢を出す。GitHub 側を正にする／GitHub のスタックを解いて手元を残す／やめる。
  - 非TTY なら終了コード9で止める。ghm 独自の `--prefer remote|local` で選べる。gh-stack はこの場合に成功扱い（0）で中断するが、エージェントが成功と誤解するので合わせない。

#### sync / submit / rebase / merge

- `stack sync`: fetch し、GitHub のスタックと突き合わせ、トランクを進め、トランクが進んだときだけ rebase し、全ブランチを atomic に push する（rebase したときは `--force-with-lease`）。PR は作らない。コンフリクトしたら全ブランチを元の状態に戻し、終了コード7で「`ghm stack rebase` で解いてください」と出す。フラグは `--remote`、`--prune`、`--accept-base-change`、`--no-atomic`。
- `stack submit`: 全ブランチを atomic に push し、PR を作るか更新し、GitHub のスタックを作るか既存のものに足す。フラグは `--auto`（PR をドラフトで作る）、`--open`（レビュー可能で作る）、`--remote`、`--no-atomic`。
- `stack rebase`: スタック全体を `git rebase --update-refs` でまとめて付け替える。push はしない。フラグは `--upstack`、`--downstack`、`--no-trunk`、`--accept-base-change`、`--continue`、`--abort`、`--remote`。
- `stack merge`: 指定したPRまでを、全部マージするか1つもしないかで扱う（非同期マージAPI）。`--yes` 必須。フラグは `--merge`、`--squash`、`--rebase`。
- `stack push`: 全ブランチを atomic に push する。ブランチごとに `--force-with-lease` で確かめる。PR は作らない。
- `stack unstack`: GitHub のスタックを解き、手元の記録も消す。`--local` なら手元の記録だけを消す。

### 入れないもの・後回し

- 入れない: secret、variable、repo create / delete、auth 系、stack alias。
- 後回し: エイリアス、MCP サーバーモード、stack modify、stack link・switch・top・bottom・trunk。

## gh との互換性

ghm は gh の完全な置き換えを目指さず、重なる部分は gh・gh-stack と同じ書き方、足した部分は独自にする。gh を覚えている人も、gh の書き方を知っているエージェントも、説明なしで打てるようにするため。ログイン系や拡張機能の仕組みは持たないので、gh の代わりにそのまま使える形にはしない。迷ったら gh・gh-stack の挙動に合わせる。

### 合わせる所

pr・issue・release・search・api・workflow run・status・repo set-default は、サブコマンド名・主なフラグ・`--json` の項目名を gh と同じにする。`--json` に項目リストを渡す書き方も gh と同じ。フラグ名は [gh のマニュアル](https://cli.github.com/manual/gh_help_reference)で確かめた。

| ghm のコマンド | gh と同じにするフラグ | ghm だけの違い |
| --- | --- | --- |
| （共通） | `-R/--repo` `--json [fields]` `--jq` | `--json` 指定時はエラーも JSON |
| pr create | `--title` `--body` `--body-file` `--base` `--head` `--draft` `--fill` `--reviewer` `--label` `--assignee` `--milestone` `--template` `--dry-run` `--web` | `--closes`（独自）。`--reviewer copilot` は Copilot レビュー依頼APIで依頼する。既存PRがあればエラーにせず返す。付与の失敗は警告にとどめる |
| pr list | `--state` `--author` `--assignee` `--label` `--base` `--head` `--search` `--limit` | 既定件数は gh（30件）より少なめ |
| pr view | `--comments` `--web` | マージ可否を表示に含める |
| pr checkout | `--branch` `--detach` `--force` | なし |
| pr diff | `--name-only` `--patch` `--color` | なし |
| pr merge | `--merge` `--squash` `--rebase` `--delete-branch` `--auto` `--subject` `--body` | `--yes` 必須。スタックのPRは非同期マージ |
| pr review | `--approve` `--request-changes` `--comment` `--body` `--body-file` | なし |
| pr ready | `--undo` | なし |
| pr update-branch | `--rebase` | なし |
| pr checks | `--watch` `--interval` `--required` `--fail-fast` | `ghm ci status`・`ci watch` と同じもの。終了コードは ghm の表に従う |
| issue list | `--assignee` `--mention` `--label` `--milestone` `--state` `--author` `--search` `--limit` | 既定件数は少なめ |
| issue view | `--comments` | なし |
| issue comment | `--body` `--body-file` | なし |
| release create | タグの引数、`--title` `--notes` `--notes-file` `--generate-notes` `--draft` `--prerelease` `--target` | `--yes` 必須 |
| search prs / issues / code | `--repo` `--owner` `--limit` と各条件のフラグ | commits / repos は同じ形で後から足せる |
| api | エンドポイントの引数、`--method` `--field` `--raw-field` `--header` `--paginate` `--input` | GET 以外は `--yes` 必須。GitHub 以外のホストと `Authorization` の上書きは不可 |
| workflow run | ワークフローの引数、`--ref` `--field` `--raw-field` `--json`（入力を JSON で標準入力から渡す） | なし |
| status | `--org` `--exclude` | gh status と同じく、リポジトリ横断の自分関連一覧 |
| repo set-default | リポジトリの引数、`--view` `--unset` | なし |

### gh と名前がずれている所

- CI: gh は `run` と `pr checks` で扱う。ghm は `ghm ci` を本体にし、次も同じものとして受ける。
  - `ghm pr checks` → `ci status`（`--watch` を付けると `ci watch`）
  - `ghm run list`・`ghm run view` → 実行の一覧と詳細
  - `ghm run view --log-failed` → gh と同じく失敗ジョブのログ全体。要点だけ欲しいときは `ci logs`
  - `ghm run watch` → `ci watch`
  - `ghm run rerun --failed` → `ci rerun`
- ベースの取り込み: gh の `pr update-branch` はサーバー側で取り込む。ghm の `pr sync` は手元で取り込み、コンフリクトで止まる別物として扱う。gh と同じ `pr update-branch` も入れる。
- スタック: gh-stack と同じサブコマンド名（init・add・view・submit・sync・rebase・merge・up・down・checkout・unstack・push）とフラグにする。

### 合わせない所

- 作らない: auth・extension・config・secret・variable・repo create / delete。
- ghm 独自: `wait`、`pr context`、`pr sync`、`review comments / reply / resolve`、`agent-help`、`doctor`、`branch clean`、`skill export`、`stack sync` などの `--prefer`。gh にないので名前とフラグは自由に決める。
- `pr create` で既存PRがあるとき、gh はエラーで止まるが、ghm は既存PRを返す。
- 終了コード: ghm 独自の表を使う。gh 本体と gh-stack は同じ番号に別の意味を当てている（4: 認証が必要 と APIの失敗、8: pr checks が実行中 と ロック中）ため、両方に合わせることはできず、片方に合わせるともう片方を知っているエージェントが誤解する。gh・gh-stack の番号との対応は agent-help とスキルに書く。

## エージェント向け機能

Claude Code が迷わず安全に使えるよう、使い方の説明・待ち合わせ・失敗の要点を機械が読める形で出す。

### ヘルプ

- 人向け: `--help` に例を付ける。トピックヘルプ `help config`・`help exit-codes` を持つ。README とコマンド一覧は cobra の定義から自動生成する。
- `agent-help`: 全コマンドの短い JSON を1回で返す。項目は用途・フラグ・出力の形・終了コード・区分（フラグごとの区分を含む）・gh / gh-stack との違い。`schema_version` も入れる。
- `<cmd> --help --json`: 1コマンド分の同じ JSON。
- レシピ: よくある手順を並べて出す。例は次の2つ。
  1. `pr create` → `wait review --from copilot` → `review comments` → 修正 → `review resolve`
  2. `pr context` → 修正 → `pr sync` → `stack submit`
- `skill export`: Claude Code 用の SKILL.md を生成する。区分から許可設定の例も一緒に出す。

### 待ち合わせ（wait）

- `wait ci`・`wait review --from <相手>`・`wait mergeable` の3つ。
- ポーリングは ETag の条件付きリクエストを使う。304 はレート制限の回数に数えられないため（条件付き GET を300回送っても、使用回数は増えなかった）。ETag は URL・`Accept`・クエリの組ごとに違うので、URL ごとに持つ。
- GraphQL には ETag が無いので、ポーリングには REST だけを使う。
- 間隔は短く始めて延ばす（10秒から、10秒ずつ延ばして最大60秒）。`--timeout` を越えては眠らず、時間切れになった時点でもう一度だけ確かめる。
- `--timeout` は必須。成功・失敗・時間切れで終了コードを分ける。時間切れ（124）でも、最後に見た状態を stdout に出す。応答の無いリクエストは15秒で打ち切るので、終わるのは `--timeout` より少し遅れることがある。
- 通信の失敗と 5xx は、`--timeout` まで再試行する。401・403・404 は待っても変わらないので、すぐに止める。API 上限は終了コード6で止める。
- 進み具合は、stderr が端末のときだけ、状態が変わるたびに1行出す。端末でなければ何も出さない。エージェントのコンテキストを使わず、`--json` のエラーと混ざらないようにするため。

#### wait ci

- 状態は「まだ無い・未完了・成功・失敗・コンフリクト」の5つ（JSON の `state` は `none`・`pending`・`passed`・`failed`・`conflict`）。成功は0、失敗は8、コンフリクトは9、時間切れは124で終わる。
- JSON は1つのオブジェクトで、`number`・`state`・`head_sha`・`checks`（`ci status --json` の1件と同じ形の配列）・`no_checks`・`elapsed_seconds` を出す。
- 1つでも失敗したら、残りを待たずに終わる。`ci status` も未完了より失敗を優先するので、同じチェックに同じ終了コードを返せる。早く直し始められる利点もある。gh の `pr checks --watch` は、`--fail-fast` を付けたときだけこう動く。
- チェックが現れるまでの猶予を設ける（既定30秒、`--grace` で変更）。猶予の間にチェックが1つも現れなければ、終了コード0で `no_checks: true` を返す。CI の無いリポジトリや、push 直後でまだチェックが現れないときに、`--timeout` まで待ち続けないため。チェックは PR の作成や push の2.5〜6秒後に現れたので、30秒で足りる。
- コンフリクトしている PR では、GitHub が CI を始めない。待っても結果は出ないので、終了コード9（`kind: "conflict"`）で終わる。
- 見るのはチェックラン（check run）とコミットのステータスだけ。他のアプリの check suite は、`queued` のままずっと終わらないことがある。
- GitHub が自分で動かす実行（`event` が `dynamic`。Copilot のレビューや Dependabot の更新など）は、REST には出るが PR のチェックには出ない。`ci status` とそろえて除く。例外はコードスキャン（`dynamic/github-code-scanning/`）で、これは PR のチェックに出るので数える。公開リポジトリ6つの126件で確かめた。
- `needs` のあるジョブのチェックランは、前のジョブが終わるまで現れない。あるチェックが全部終わっていても、そのコミットの Actions の実行（workflow run）が終わるまでは未完了とする。`--required` でも同じ。
- ステータスが1つも無いとき、まとめのステータス（combined status）は `pending` になる。まとめの値は使わず、ステータスが無いものとして扱う。
- `--required` の意味は `ci status` と同じ。どのチェックが必須かは GraphQL の `isRequired` でしか正確に分からないので、ここだけ GraphQL を使い、知らないチェックが現れたときだけ聞く。
- push の後の約1秒は、`GET /pulls/{n}` が前の head を返す。PR の head が今のブランチの push 先なら、手元の remote-tracking ref の sha と一致するまで、その結果を使わない。ほかの人が後から push すると一致しないままになるので、猶予を過ぎたら GitHub の head を使う。
- 待っている間に head が変わったら、新しい head のチェックに切り替え、猶予も数え直す。

#### wait review

- `--from` に渡せるのは、設定のボット別名（例: `copilot`）、ユーザー名、`requested`（依頼中のレビュアー全員）。
  - `requested` は、待ち始めた時点で依頼されているレビュアー全員が何らかのレビュー（承認・変更要求・コメント）を出したら終わる（終了コード0）。
  - 1人でも変更要求を出したら、その時点で終了コード9で終わる。
  - 途中で依頼が取り消された人は待つ対象から外す。途中で追加された人は対象に入れない。
  - 誰にも依頼していないときは終了コード2で止め、「`--from <ユーザー名>` を付けてください」と案内する。チームへの依頼は、誰のレビューで終わるのか決められないので待たず、警告を出す。
- 数えるのは、待ち始めた後に出されたレビューだけ。
- 本文の無い COMMENTED のレビューでは終わらない。スレッドへの返信も、この形のレビューとして記録されるため。
- レビュアーはログイン名ではなく数字の id で照らし合わせる。Copilot は、依頼では `Copilot`、レビューでは `copilot-pull-request-reviewer[bot]` と名前が違うが、id はどちらも 175728472 になる。

#### wait mergeable

- 成功は `mergeable_state` が `clean` のときだけ。`unstable`（必須でないチェックが未完了か失敗）は待ち続ける。
- チェックが失敗で終わったら終了コード9、`dirty`（コンフリクト）も終了コード9で終わる。
- push や PR の作成の直後は、チェックが現れるまでの1〜2秒だけ `clean` になる。この間の `clean` を成功とみなさない。

#### 時間切れと呼び直し

- Claude Code は Bash の時間上限より短い `--timeout` で呼び、時間切れ（終了コード124）ならもう一度 `wait` を呼ぶ。この手順をスキルに書く。

### 失敗の要点

- `ci logs` は失敗したテスト名とエラー部分だけを抜き出す（コマンドごとの細かい挙動を参照）。
- `pr context` は1回の呼び出しで PR を直すのに要る情報を、上限付きでまとめて返す。
- `--json` 指定時は、エラーも stderr に JSON で返す（出力の節を参照）。

### 入力と冪等

- 非TTY では質問しない。足りない値はエラーにして、どのフラグが要るかを返す。
- 「戻せない」操作は `--yes` 必須（`api` の GET を除く）。
- 同じ操作の再実行で重複を作らない（`pr create` は既存PRを返す）。

## ディレクトリ構成

認証・リポジトリ判定・API クライアント・コマンド・出力を別パッケージに分け、コマンドは小さな interface 越しに API を呼ぶ。

```
.
├── cmd/ghm/main.go          # エントリポイント
├── internal/
│   ├── auth/                # git credential fill で資格情報を読む（非対話、approve/reject しない）
│   ├── repo/                # git remote とブランチから対象リポジトリ・作業リポジトリ・現在のブランチを判定
│   ├── ghclient/            # 使う操作だけの小さな interface と、go-github／生 REST／GraphQL の実装
│   ├── commands/            # cobra のコマンド定義（pr, ci, review, issue, wait, stack …）
│   ├── output/              # 表・--json・--jq・エラー表示（JSON エラーを含む）
│   ├── config/              # 設定ファイルの読み込み
│   ├── audit/               # 手元ログ
│   └── stack/               # 手元のスタックの保存とロック
├── docs/                    # 仕様と、自動生成の README・コマンド一覧
└── skill/                   # skill export の雛形
```

- `ghclient` の interface はコマンドが実際に使うメソッドだけを持つ。テストは `httptest` で GitHub API の応答を返すサーバーを立てて行う。
- `config/`・`audit/`・`stack/` はブリーフの構成（auth, repo, ghclient, commands, output）に足したもの。

## 設定ファイル

設定ファイルに置くのは、PR の既定（テンプレート・レビュアー・ラベル・`pr sync` の取り込み方）と、レビューボットの別名だけ。トークン、アカウント、ホストは置かない（アカウントとホストは git の設定と remote から決める）。形式は YAML で、置き場所は `~/.config/ghm/config.yml`。リポジトリごとの上書きはリポジトリ直下の `.ghm.yml` に書く。

```yaml
# ~/.config/ghm/config.yml または .ghm.yml
pr:
  template: .github/pull_request_template.md
  reviewers: [alice, my-org/backend]
  labels: [needs-review]
  sync: merge               # merge（既定）か rebase
review_bots:                # wait review --from で使う別名
  copilot: ["Copilot", "copilot-pull-request-reviewer[bot]"]   # 依頼とレビューで名前が違う
```

- 別名の値は複数持てる（ボットのログイン名が場面で違う可能性があるため）。
- 読む順は `~/.config/ghm/config.yml`、次に `.ghm.yml`。同じ項目は `.ghm.yml` が優先する。

## 終了コード表

終了コードは用途ごとに分ける。番号はこの表で確定し、変えるときは出力の版を上げる。gh・gh-stack の番号には合わせない（「gh との互換性」の節を参照）。

| コード | 意味 | 主な場面 |
| --- | --- | --- |
| 0 | 成功 | すべて。`pr create` で既存PRを返した場合、付与の失敗を警告にとどめた場合、`wait ci` でチェックが無かった場合も含む |
| 1 | 想定外のエラー | 分類できない失敗 |
| 2 | 使い方の誤り | フラグ不足、非TTYで値が足りない、`--yes` が無い、対象リポジトリが決まらない、ブランチが push されていない、許されないホストや `Authorization` の指定 |
| 3 | 認証できない | 資格情報が取れない、401 |
| 4 | 権限なし | 403、SSO 許可切れ |
| 5 | 見つからない | 404、対象のPR・Issue・スタックが無い |
| 6 | API上限 | 再試行しても回復しなかった |
| 7 | コンフリクト | `pr sync`・`stack sync`・`stack rebase` が止まった |
| 8 | CI失敗 | `wait ci`・`ci status` で失敗を確認 |
| 9 | 条件を満たさない | `wait ci` でコンフリクト、`wait review` で変更要求、`wait mergeable` でマージ不可が確定、`pr create` で既存PRの base が食い違う、手元とGitHubのスタックが分岐している（非TTY）、スタックのロックが取れない、リポジトリでスタックPRが使えない |
| 10 | 未完了 | `ci status` でチェックがまだ終わっていない |
| 124 | 時間切れ | `wait` の `--timeout` 到達（`timeout` コマンドと同じ番号） |

## Claude Code 連携

Claude Code には、gh を止めるフック、ghm の使い方を教えるスキル、許可設定の3つを渡し、フックとスキルは1つの Claude Code プラグインにまとめて配る。スキルだけだと Claude がうっかり gh を打つことがあるため、フックで止めて打ち直させる。

### フック（gh を止める）

- Bash の実行前フック（PreToolUse）で、gh を呼ぶコマンドを止める。ghm への自動書き換えはしない。互換のない部分で意図しない動きをしないため。
- 止めた理由として「gh は使えないので ghm を使う」と代表的な対応を返す。Claude はその理由を読んで ghm で打ち直す。
- 入力: stdin に JSON が来る。`tool_name` が `"Bash"`、`tool_input.command` が実行しようとしたコマンド。
- 止め方: stdout に `hookSpecificOutput` の JSON を出して exit 0（下の例）。exit 2 でも止まり、そのときは stderr の文が Claude に渡る理由になる。
- 絞り込み: `matcher` は `"Bash"`。`if: "Bash(gh *)"` は `gh` で始まるコマンド（`cd x && gh pr list` のような連結の中のサブコマンドを含む）にしか当たらない。そこで `block-gh.sh` は `if` を付けずにすべての Bash で動かし、コマンド全体から次の書き方も見つけて止める: `/usr/bin/gh` のような絶対パス、`command gh`、`env gh`、`bash -c "gh …"`・`sh -c`。`ghm` は gh として扱わない。
- それでもすり抜けは残る前提とする。フックの役目は打ち直し方を伝えることで、セキュリティの境界は資格情報そのもの（gh はそもそもトークンを持っていない環境が前提）。厳密に止めたい組織には、managed settings で `Bash(gh *)` を deny するよう案内する。

`hooks/hooks.json`:

```json
{
  "description": "ghを止めてghmを使わせ、ghmの読むだけのコマンドを許可する",
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/scripts/block-gh.sh",
            "args": []
          },
          {
            "type": "command",
            "if": "Bash(ghm *)",
            "command": "${CLAUDE_PLUGIN_ROOT}/scripts/allow-ghm-read.sh",
            "args": []
          }
        ]
      }
    ]
  }
}
```

`scripts/block-gh.sh` が返す JSON:

```json
{
  "hookSpecificOutput": {
    "hookEventName": "PreToolUse",
    "permissionDecision": "deny",
    "permissionDecisionReason": "この環境ではghは使えません。ghmで打ち直してください。例: gh pr list → ghm pr list、gh pr checks → ghm pr checks。対応表はghmスキルを参照。"
  }
}
```

`scripts/allow-ghm-read.sh` が読むだけのコマンドのときに返す JSON:

```json
{
  "hookSpecificOutput": {
    "hookEventName": "PreToolUse",
    "permissionDecision": "allow",
    "permissionDecisionReason": "ghmの読むだけのコマンド"
  }
}
```

- 読むだけかどうかは `agent-help` の区分（フラグごとの区分を含む）で判定する。`skill export` が読むだけのコマンド一覧をスクリプトと一緒に生成する。
- `allow` を返すのは、`&&`・`;`・`|` でつながる全部が ghm の読むだけのコマンドで、かつ次のどれも含まないときだけ: `>`、`<`、`$(`、`` ` ``、`<(`、改行、`&`（バックグラウンド実行）。シェルを自前で正しく解釈するのは無理なので、迷ったら許可しない。
- それ以外（手元だけ書く・リモートに書く・戻せないコマンド、`api`、判定できないもの）は何も返さず、通常の確認に任せる。

### スキル（ghm の使い方を教える）

- `skill export` で生成し、CLI を更新するたびに作り直す。
- gh・gh-stack と ghm の対応表（「gh との互換性」の節の内容）を載せる。gh と違う点（既存PRを返す、終了コードの番号）も明記する。
- gh にない機能の使いどころを書く。待つときは `wait`、PR を直すときはまず `pr context`、ベースの取り込みは `pr sync`、全体を知りたいときは `agent-help`。
- 出力は `--json <fields>` で必要な項目だけ取る。
- `wait` は Bash の時間上限より短い `--timeout` で呼ぶ。終了コード124ならもう一度呼ぶ。
- `ci status` が10（未完了）なら `wait ci` を使う。
- コンフリクト（終了コード7）は自分で解消し、もう一度 `pr sync`（push するなら `--push` 付き）を呼ぶ。
- 対象リポジトリが決まらない（終了コード2）ときは、`ghm repo set-default` を実行するか `-R` を付ける。
- レシピ（エージェント向け機能の節）をそのまま載せる。

### 許可設定

- 方針: gh は拒否、ghm の読むだけのコマンドは自動で許可、それ以外の ghm コマンドは確認。
- この3つはすべてプラグインのフックで実現する。gh の拒否は `block-gh.sh` の `deny`、読むだけの自動許可は `allow-ghm-read.sh` の `allow`。それ以外は何も返さず、既定の確認に任せる。
- 理由: プラグインの部品（スキル・エージェント・フック・MCP・LSP・モニターなど）と plugin.json の項目に、`permissions` の allow / ask / deny は無い。フックならプラグインを入れるだけで全員同じ状態になる。
- フックの `deny` は bypassPermissions を含むどの許可モードでも止まる。フックの `allow` は設定ファイルの deny を越えない。
- フックを使わず許可ルールで配りたい場合は、リポジトリの `.claude/settings.json` か組織の managed settings に置く。下はその場合の例（任意）で、`skill export` でも出せる。許可ルールはフラグを見分けられないので、`pr sync` は区分によらず ask に入れる。

```json
{
  "permissions": {
    "deny": ["Bash(gh *)"],
    "allow": [
      "Bash(ghm pr list:*)", "Bash(ghm pr view:*)", "Bash(ghm pr diff:*)", "Bash(ghm pr context:*)",
      "Bash(ghm pr checks:*)", "Bash(ghm ci status:*)", "Bash(ghm ci logs:*)",
      "Bash(ghm run list:*)", "Bash(ghm run view:*)",
      "Bash(ghm review comments:*)", "Bash(ghm issue list:*)", "Bash(ghm issue view:*)",
      "Bash(ghm wait:*)", "Bash(ghm status:*)", "Bash(ghm search:*)", "Bash(ghm stack view:*)",
      "Bash(ghm agent-help:*)", "Bash(ghm doctor:*)"
    ],
    "ask": [
      "Bash(ghm pr create:*)", "Bash(ghm pr checkout:*)", "Bash(ghm pr review:*)", "Bash(ghm pr ready:*)",
      "Bash(ghm pr sync:*)", "Bash(ghm pr update-branch:*)",
      "Bash(ghm review reply:*)", "Bash(ghm review resolve:*)", "Bash(ghm issue comment:*)",
      "Bash(ghm ci rerun:*)", "Bash(ghm run rerun:*)", "Bash(ghm workflow run:*)",
      "Bash(ghm repo set-default:*)",
      "Bash(ghm stack init:*)", "Bash(ghm stack add:*)", "Bash(ghm stack submit:*)", "Bash(ghm stack sync:*)",
      "Bash(ghm stack rebase:*)", "Bash(ghm stack up:*)", "Bash(ghm stack down:*)", "Bash(ghm stack checkout:*)",
      "Bash(ghm stack push:*)", "Bash(ghm stack unstack:*)",
      "Bash(ghm pr merge:*)", "Bash(ghm stack merge:*)",
      "Bash(ghm release create:*)", "Bash(ghm branch clean:*)", "Bash(ghm api:*)"
    ]
  }
}
```

### プラグインにまとめる

フックとスキルを1つの Claude Code プラグインにし、チームの人は入れるだけで同じ状態になるようにする。

```
ghm-tools/
├── .claude-plugin/plugin.json
├── hooks/hooks.json
├── scripts/block-gh.sh
├── scripts/allow-ghm-read.sh
└── skills/ghm/SKILL.md
```

- プラグイン名は `claude-` で始めると予約名としてエラーになるので、例では `ghm-tools` とした。
- ghm 本体はプラグインに入れず、GitHub Releases で別に配る。プラグインの `bin/` に入れる方法もあるが、claude.ai や Cowork は `bin/` を持つプラグインを入れない。
- 配布前に `claude plugin validate` で確かめる。

## 最初に作る範囲（提案）

第1弾は「git の資格情報で認証して PR と Issue を読み書きの入口まで通す」範囲に絞り、Claude Code にまず渡す。

1. 土台: `internal/auth`、`internal/repo`、`internal/ghclient`（REST と、`review comments` 用の GraphQL）、`internal/output`、`internal/config`、`internal/audit`
2. コマンド: `pr create`、`pr list`、`pr view`、`ci status`（`pr checks`）、`review comments`、`issue list`、`issue view`、`api`、`repo set-default`
3. 補助: `doctor`（資格情報が取れるか、どのヘルパーから取ったかを最初に確かめるため）と、例付きの `--help`
4. 共通: `-R`、`--json [fields]`、`--jq`、`--limit`、`--dry-run`、`--yes`、JSON エラー、終了コード、手元ログ

- 完了の目安: 実際のリポジトリで、人が `pr create` から `review comments` まで通せる。Claude Code が Bash から同じ流れを `--json` で実行できる。
- 第2弾: 残りの pr・ci・review・issue、wait、workflow run、status、search、branch clean、agent-help、skill export。
- 第3弾: stack 一式、release create。

### Claude Code への渡し方

- この仕様を渡し、第1弾の範囲だけを実装するよう頼む。
- 最初に PR 1つで `auth`・`repo`・`ghclient` とテストを作り、トークンがどこにも出ないことをテストで確かめる（ログ・エラー・`--dry-run`・HTTP ダンプ・JSON エラー）。あわせて、`git credential fill` を非対話で呼ぶこと、`approve`・`reject` を呼ばないこと、GitHub 以外のホストに `Authorization` を送らないことも確かめる。

## 未決事項

残る未決は無い。

1. （決定）Copilot レビューのボットのログイン名。`requested_reviewers` には `Copilot`、レビューの `user.login` には `copilot-pull-request-reviewer[bot]` が入り、id はどちらも 175728472。公開リポジトリの PR で確かめた。このリポジトリでは Copilot を使えないので、ghm からの依頼とレビューを通しては確かめていない。

## Sources

- [REST API: Stacks](https://docs.github.com/en/rest/pulls/stacks)
- [Stacked pull requests APIs and webhooks](https://docs.github.com/en/pull-requests/reference/stacked-pull-requests-apis-and-webhooks)
- [Stacked PRs CLI commands（gh-stack）](https://docs.github.com/en/pull-requests/reference/stacked-prs-cli-commands)
- [GitHub async merge API generally available](https://github.blog/changelog/2026-10-01-github-async-merge-api-generally-available)
- [REST API: Copilot code review](https://docs.github.com/en/rest/pulls/copilot-code-review)
- [GitHub CLI manual（gh reference）](https://cli.github.com/manual/gh_help_reference)、[gh workflow run](https://cli.github.com/manual/gh_workflow_run)、[gh status](https://cli.github.com/manual/gh_status)
- [Claude Code: Hooks](https://code.claude.com/docs/en/hooks)
- [Claude Code: Plugin manifest reference](https://code.claude.com/docs/en/plugins-reference)
- [Claude Code: Add components to a plugin](https://code.claude.com/docs/en/plugins/components.md)
- [Claude Code: Settings reference（permissions）](https://code.claude.com/docs/en/settings-reference#permissions)
- [go-github](https://github.com/google/go-github)（v93.0.0 の `pulls_stacks.go` と `pulls.go` を確認）
conflict
