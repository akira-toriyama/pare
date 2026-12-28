# pare

> Trim a build, test or CI log to a byte budget, keeping the first lines, the last lines and the error lines between them.

**pare** is a pipe filter for AI coding agents. It reads stdin and writes to
stdout the lines that fit a byte budget: the **head**, the **tail**, and every
**error line** with its context. A blind `| tail` drops an error that occurs
in the middle of the output, so the command gets run again. pare keeps that
line in a single pass:

```
noise 1
noise 2
noise 3
[... 395 lines omitted ...]
noise 399
noise 400
ERROR: undefined symbol _foo at link time      ← a blind `| tail` drops this
noise 401
noise 402
[... 395 lines omitted ...]
noise 798
noise 799
noise 800
```

**When to reach for which.** Use pare on a log: the output of a build, a test
run or a CI job, where the lines between the head, the tail and the errors can
go. Do not use it on text that is read in full, such as a diff, a file or a
`--help` page: a cut sends the reader back for the rest
([docs/non-goals.md](docs/non-goals.md)). For the log of a failed GitHub
Actions run, [cifail](https://github.com/akira-toriyama/cifail) fetches the
failing steps and trims them in one call.

## Install

```sh
# Homebrew (macOS/Linux)
brew install akira-toriyama/tap/pare

# Go
go install github.com/akira-toriyama/pare/v2/cmd/pare@latest

# Nix (source-built; reports version "dev")
nix run github:akira-toriyama/pare
```

Each [release](https://github.com/akira-toriyama/pare/releases) has archives for
Linux and macOS (amd64 and arm64) and `checksums.txt`. To check that an archive
was built by a workflow of this repository, run
`gh attestation verify <archive> --repo akira-toriyama/pare`.

## Quickstart

```sh
# the defaults: merge stderr in, or pare only sees stdout
some-build 2>&1 | pare

# pare never sees the upstream exit code: pipefail keeps it visible to the shell
set -o pipefail; go test ./... 2>&1 | pare

# test runs: keep the whole failing assertion block, collapse the passes
go test -v ./... 2>&1 | pare --profile test
swift test 2>&1 | pare --profile test
pnpm test 2>&1 | pare --profile test

# tighter budget, capture the full log, replace the error pattern
make 2>&1 | pare --budget-bytes 4096 --tee /tmp/build.log --match 'WARN|deprecated'
```

## Claude Code / agent integration

**The contract is `pare --help`**, printed by the binary rather than kept here:
when to use pare and when not to, every flag with its default, the built-in
error pattern, the omission markers, the exit codes, and what goes to stdout and
to stderr.

**Compatibility.** These change only with a new major version: the flags, the exit
codes, the form of the two omission markers, and the split between stdout and stderr.
A minor version can add a flag or a profile. The built-in error pattern, the default
budget, which lines a budget keeps and where a long line is cut can change in any
version.

pare has no configuration file. An agent adds `2>&1 | pare` to the command
whose log it wants trimmed.

## How it works

pare cuts the middle out of very long lines, reserves head and tail, adds error
blocks oldest-first, and — when over budget — shrinks context, then drops error
blocks from the back, then shrinks head/tail toward a floor. The first error line
that head and tail do not show is dropped last, and the head gives up lines for
it before the tail gives up an error line. The full policy, and
what `--profile test` selects, is in [docs/algorithm.md](docs/algorithm.md). Deliberate limits are in
[docs/non-goals.md](docs/non-goals.md).

## Development

```sh
sh scripts/check.sh        # build / vet / test -race / lint / smoke
git config core.hooksPath scripts/hooks   # commit-msg hook: runs `glyph lint --stdin`
glyph lint --range origin/main..HEAD       # before pushing: the check CI runs
```

Commits follow the fleet [commit convention](https://github.com/akira-toriyama/.github/blob/main/CONTRIBUTING.md);
this repository's `glyph.toml` is its machine-readable form.

## License

[MIT](LICENSE)
