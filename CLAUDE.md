# CLAUDE.md — pare

pare は、小さくて組み合わせやすい **pipe filter**（Go）である。stdin を読み、byte 数の予算に収まるように切り詰めた
ものを stdout に書く。残すのは、先頭 + 末尾 + 前後の文脈を付けたエラー行。振る舞い（flag、組み込みの pattern、
exit code）の契約は `pare --help` である。[README.md](README.md) は、いつ使うかを述べて `pare --help` を指し、
[docs/algorithm.md](docs/algorithm.md) は予算の policy を持つ。

## 配置（依存の規則: cmd → cli → budget/version。budget は repo の中のものを何も import しない）

- `cmd/pare/main.go` — 薄い入り口。`os.Exit(cli.Execute())` だけ。
- `internal/budget` — **純粋な** core（I/O なし、global なし）。切り詰めのロジックはすべてここにあり、直接 unit test
  する。この package に I/O を足さない。
- `internal/cli` — cobra の adapter: flag、stdin/stdout、exit code の契約。
- `internal/version` — build の identity（ldflags で注入し、無ければ Go が binary に埋めた module の版か VCS の stamp）。
- `internal/budgetdiff` — 2 つの commit の `internal/budget` を、同じ乱数の log で比べる道具。手で打つもので、CI は
  動かさない。使い方は docs/algorithm.md の「Comparing two versions」。

## 慣習

- **`sh scripts/check.sh` で検証する**（build / vet / `test -race` / lint / smoke）。見るのは Go の側だけで、Vale は
  動かさない。Markdown を変えたら `vale .` も実行する。
- **exit code:** `0` ok · `2` 使い方/検証 · `3` 内部/IO。エラーは **stderr** だけに出す。stdout は純粋なデータに保つ。
- **commit:** gitmoji で書く。`<:code:>[(<scope>)]<sigil> <subject>`。release の semver を決めるのは sigil で、文法は
  この repo の `glyph.toml` である
  （[CONTRIBUTING](https://github.com/akira-toriyama/.github/blob/main/CONTRIBUTING.md)）。push の前に
  `glyph lint --range origin/main..HEAD` を実行する。commit-msg hook（`git config core.hooksPath scripts/hooks`）は
  文法の写しを持たない。`glyph lint --stdin` を実行し、`glyph` が PATH に無いときは、note を出して skip する。
- **docs:** 英語だけで、コードを先にする。fleet の
  [doc-consistency policy](https://github.com/akira-toriyama/.github/blob/main/docs/doc-consistency-policy.md) に従う
  （翻訳を保存しない。事実はコードと CLI にあり、docs はそれを指す）。README.md は **version に依存しない** 形に保つ。
  release の番号を hardcode することは決してせず、代わりに Releases へリンクする。`scripts/check-docs.sh` が守らせる。
- **第三者の GitHub Actions は commit SHA に pin する**。`# vX` のコメントを付ける（Dependabot が上げる）。

## release

次の tag を `glyph bump --since-tag` で計算し（最後の tag より後に merge された PR の、個々の commit に対する gitmoji の
判定）、`vX.Y.Z` の tag を付けて push する。すると `.github/workflows/release.yml` が、`glyph notes` で notes を作り、
GoReleaser を実行する（binary、checksum、Homebrew cask、build provenance attestation）。Homebrew cask の push には secret の
`HOMEBREW_TAP_DEPLOY_KEY` が要る。無くても release は成功し、cask だけを飛ばす。

## task の管理

作業は、[`akira-toriyama/projects`](https://github.com/akira-toriyama/projects) の furrow board で追う。

## fleet が管理するファイル（ここで手で編集しない）

header に `Canonical standard file managed by fleet-sync` とあるファイルは、org の `.github` repo が配り、次の実行で
上書きされる。そこにある正本を編集する。正式な一覧は、`.github/.github/workflows/fleet-sync.yml` の `MANIFEST=` の行で
ある。ここには写さない。写した一覧は古くなるからである（ここにあった一覧もそうなった）。`build.yml`、`release.yml`、
`govulncheck.yml` は fleet の header を持たない。本当にこの repo だけの、編集してよい workflow である。
