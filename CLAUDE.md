# CLAUDE.md — pare

pare is a small, composable **pipe filter** (Go): it reads stdin and writes a
byte-budget-bounded truncation to stdout, keeping head + tail + error lines with
context. `pare --help` is the contract for its behavior (flags, built-in
pattern, exit codes); [README.md](README.md) says when to use it and points
there, and [docs/algorithm.md](docs/algorithm.md) holds the budget policy.

## Layout (dependency rule: cmd → cli → budget/version; budget imports nothing local)

- `cmd/pare/main.go` — thin entry; just `os.Exit(cli.Execute())`.
- `internal/budget` — the **pure** core (no I/O, no globals). All truncation
  logic lives here and is unit-tested directly. Do not add I/O to this package.
- `internal/cli` — cobra adapter: flags, stdin/stdout, exit-code contract.
- `internal/version` — build identity (ldflags-injected, VCS fallback).

## Conventions

- **Verify with `sh scripts/check.sh`** (build / vet / `test -race` / lint /
  smoke). Green here ⇒ green CI.
- **Exit codes:** `0` ok · `2` usage/validation · `3` internal/IO. Errors go to
  **stderr** only; stdout stays pure data.
- **Commits:** gitmoji-driven — `<:code:>[(<scope>)]<sigil> <subject>`; the
  sigil drives release semver and this repo's `glyph.toml` is the grammar
  ([CONTRIBUTING](https://github.com/akira-toriyama/.github/blob/main/CONTRIBUTING.md)).
  Before pushing: `glyph lint --range origin/main..HEAD`. The commit-msg hook
  (`git config core.hooksPath scripts/hooks`) holds no copy of the grammar — it
  runs `glyph lint --stdin` and skips with a note when `glyph` is not on PATH.
- **Docs:** English-only and code-first — follow the fleet
  [doc-consistency policy](https://github.com/akira-toriyama/.github/blob/main/docs/doc-consistency-policy.md)
  (no stored translations; truth lives in the code/CLI, docs point to it). Keep
  README.md **version-agnostic** — never hardcode a release number (link to
  Releases instead); `scripts/check-docs.sh` guards it.
- **Third-party GitHub Actions are pinned to a commit SHA** with a `# vX` comment
  (Dependabot bumps them).

## Releasing

Compute the next tag with `glyph bump --since-tag` (gitmoji-driven verdict over
the merged PRs' individual commits since the last tag), then tag `vX.Y.Z` and
push → `.github/workflows/release.yml` renders the notes with `glyph notes` and
runs GoReleaser (binaries, checksums, Homebrew cask, build-provenance
attestation). The Homebrew cask push needs the `HOMEBREW_TAP_DEPLOY_KEY` secret;
without it the release still succeeds and skips only the cask.

## Task tracking

Work is tracked on the furrow board in
[`akira-toriyama/projects`](https://github.com/akira-toriyama/projects).

## Fleet-managed files (do not hand-edit here)

Any file whose header reads `Canonical standard file managed by fleet-sync` is
distributed by the org `.github` repo and overwritten on its next run — edit
the canonical copy there. The authoritative list is the `MANIFEST=` line in
`.github/.github/workflows/fleet-sync.yml`; it is not copied here because a
copied list rots (this one had). `build.yml`, `release.yml`, and
`govulncheck.yml` carry no fleet header and are the genuinely repo-local,
editable workflows.
