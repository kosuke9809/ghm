# ghm

- 仕様は `docs/spec.md`、用語は `GLOSSARY.md`。
- コミットの前に `make check` を通す（`go mod tidy -diff`、フォーマット、golangci-lint、`go test -race`、ビルド）。CI も同じコマンドを動かす。
- フォーマットの崩れは `make fmt` で直す。
