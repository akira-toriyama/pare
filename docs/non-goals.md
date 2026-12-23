# Non-goals

What pare deliberately does **not** do, so the tool stays small and composable.

## v1 non-goals

- **Deduplication / summarization.** pare selects lines and cuts the middle out of
  a [long one](algorithm.md#long-lines). It never rewords, collapses repeats, or
  summarizes. Reach for a dedicated tool (e.g. rtk) when you want that. This is why `--profile test` (below) only ever *selects* the
  assertion block — it does not emit a `N passed, M failed` tally or restructure
  the output.
- **Structured (JSON) test records.** `--profile test` keeps the failing
  assertion block as text; it deliberately does not parse it into
  machine records (test name / file:line / got-want fields). Go and most JS/TS
  runners have no structured got/want to parse (it is free-text assertion
  convention), and pare has no schema/contract to be a machine API. If a
  concrete consumer ever needs machine-parseable failures, that is a separate
  tool (the local sibling of `cifail`), not a pare mode — keeping pare a
  filter that selects lines.
- **Streaming / follow.** pare reads stdin to EOF, then writes. It is a filter
  for bounded command output, not a `tail -f` replacement.
- **Reading the upstream exit code.** pare is a pipe filter and cannot see the
  producer's exit status. Use `set -o pipefail` (and `2>&1` to include stderr)
  when the upstream result matters. This is documented, not a bug.
- **Text that is read in full.** pare suits a log, where the lines between the
  head, the tail and the errors can go. A file, a task body, a `--help` page or
  a diff has no such lines: a cut sends the reader back for the rest, and the
  error-word matcher keeps scattered lines of prose. The
  [measurement](#measurement) below found 26 calls in which pare cut anything.
  19 of them had been handed such text (a task body, a `--help` page, a
  Markdown file), and after 12 of the 19 the session fetched the same text
  again within three commands.
- **Automatic application to every Bash call** (a `PostToolUse` hook). The
  hook would cut text that is read in full. Of the 4,454 Bash outputs over the
  default 8 KiB budget, 43 (1.0%) came from a build, test or CI command.
- **Diff-aware trimming.** A diff is read in full. 1,225 outputs held diff text
  (9.4 MB, 5.8% of all Bash output). Cutting each one over 8 KiB down to the
  budget removes 2.6 MB (1.6%), before the calls that fetch the cut part again
  are counted.

### Measurement

The figures above come from the Claude Code transcripts of the work on the
akira-toriyama repositories, read on 2026-12-15: every Bash tool call in
`~/.claude/projects/**/*.jsonl` and its result, from 2026-10-19 to 2026-12-15,
with a call that a resumed session copied counted once. That is 61,944 calls
and 161.7 MB of output. pare was on the pipeline of 248 of them, the first on
2026-11-10. Claude Code caps one Bash result near 30 KB, so the sizes are what
reached the model.

## Deferred (candidate for a later version)

- **A `pare run -- <cmd>` subcommand** that runs a command, truncates its output,
  and passes the command's own exit code through (removing the pipefail caveat).
- **A `nix` version stamped with the release number** (today the flake reports
  `dev` for source builds by design — see flake.nix).
- **A man page.** cobra can generate one, but only by pulling a markdown→roff
  dependency (`go-md2man` and its transitive tree) into a single-command filter
  — a poor supply-chain trade. `pare --help` (with cobra `Example:` blocks) and
  the built-in `pare completion <shell>` cover the ergonomics a man page would.
