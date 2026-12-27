# The budget algorithm

`internal/budget` decides which lines of the input survive so the output fits a
byte budget while keeping what matters for debugging. It is a pure function —
deterministic, no I/O — so it is unit-tested directly.

## Inputs

- `BudgetBytes` — the byte ceiling for the output.
- `Head` / `Tail` — lines kept from the top / bottom, before any shrinking.
- `Context` — lines kept on each side of a matched region.
- `Matchers` — regexes that mark a line as "error-ish" (OR-ed together). They see
  each line without its terminal escapes, such as color codes and hyperlinks, so
  `^FAIL\b` matches a red `FAIL`. The output keeps the escapes.
- `Extent` — how a match expands into a must-keep region before `Context` is
  added. `ExtentLine` (default) keeps just the matched line; `ExtentBlock` keeps
  the contiguous, strictly-more-indented lines above and below it — the indented
  assertion body a test runner prints under (or, with `go test -v`, above) a
  failure header. The indentation is measured without the terminal escapes too.
  `ExtentBlock` backs the `test` profile.
- `TeePath` — when set, named inside the markers.

## Policy

1. **Fast path.** If the input already fits the budget (or no budget is set),
   return it unchanged. pare is never worse than the raw output for small
   results — a `strings.Split`/`Join` round-trip is byte-identical.
2. **Cut long lines.** A line longer than 1/8 of the budget is cut to that length
   ([Long lines](#long-lines)). If the text fits once these lines are cut, no line
   is dropped.
3. **Reserve head and tail.** The first `Head` and last `Tail` lines are the
   base set that is kept before anything else.
4. **Add error blocks, oldest first.** Each match becomes a core region — a
   single line (`ExtentLine`) or its whole indented assertion block
   (`ExtentBlock`) — which then expands by `Context` lines on each side;
   overlapping/adjacent blocks merge. Blocks are added from the top of the file
   downward.
5. **When over budget, shrink in this order:**
   1. **Context** — reduce the context radius from `Context` down to `0`.
   2. **Drop error blocks from the back** — discard the newest (highest-line)
      blocks first, keeping the oldest. One block is not discarded at this step
      when it fits beside the floor of the next step, whole or cut down:
      [the error block that head and tail make room for](#the-error-block-that-head-and-tail-make-room-for).
   3. **Shrink head/tail toward the floor** — as a last resort, reduce head and
      tail down to a floor of 3 lines each, or to what the caller asked for if
      that is fewer. At the floor the output can exceed a budget under 2048 bytes
      rather than collapse to nothing.

Every gap between kept regions becomes exactly one marker line:

```
[... 42 lines omitted ...]
[... 42 lines omitted (full: /tmp/build.log) ...]   # when --tee is set
```

The marker counts real omitted lines and, with `--tee`, names the full capture.
If a write to that file failed, the marker names no file.

## Long lines

No choice of lines can fit a line that is longer than the budget, such as minified
JSON or a progress display that overwrites itself with `\r`. So when the input is
over the budget, each line longer than the limit is cut in the middle, before pare
chooses lines:

```
{"level":"info","files":[[... 48210 bytes omitted ...]],"error":"disk full","at[... 9120 bytes omitted ...]}
```

- **The limit** is 1/8 of the budget. The floor keeps 6 lines, so 1/8 leaves a
  quarter of the budget for an error line and the markers. The limit is never under
  256 bytes, because a lower one would cut ordinary error lines. A `TeePath` raises
  that minimum by its length in the two markers a line can hold.
- **What stays** is the start and the end of the line. If the first match in the line
  would fall in a gap, half of the text that stays is the text around the start of
  that match. A later match in the same line can fall in a gap.
- **Matching reads the whole line**, before it is cut.
- **A cut never splits** a UTF-8 character or a terminal escape.

From a budget of 2048 bytes up (8 times the minimum limit), the output never exceeds
the budget. A `TeePath` raises this number too, by 16 bytes for each byte that the path
adds to a marker. `internal/budget/fuzz_test.go` checks this and the rules above.

## Why head/tail are shrunk last

When the budget cannot hold everything, the very first and last lines are the most
useful fallback. With the default budget (8 KiB) and head/tail (15 each), short lines
leave room for the error blocks in between. Longer ones do not: 30 lines of 270 bytes
fill 8 KiB.

## The error block that head and tail make room for

Head and tail give up lines, down to the floor, to keep one error block. The block is
chosen when head and tail first fit the budget without any block: it is the first
block that they do not show whole at that size. A blind `| tail` loses such an error,
and a head and tail that fill the budget alone would lose it the same way.

- **A block that head or tail shows at that size is not that block.** If it were, a
  `fail-fast: true` in the first lines of a CI log would be the block that is kept,
  and the failure further down would be dropped.
- **The block can lie in the requested head or tail.** When 10 of the 15 requested
  lines fit, an error line 12 lines from the end is that block.
- **The blocks before it are kept with it.** They lie in the head, and pare keeps the
  oldest blocks first.
- **It is kept at context 0, and whole if it fits beside the floor** together with the
  blocks before it.
- **A block too long for that first loses the lines above its header.** With
  `ExtentBlock`, a block can start with lines that belong to a matched line below
  them: `go test -v` prints what a failed test logged above its `--- FAIL` line. That
  matched line is the header of the block. One of the lines above it can match too,
  so the header is the last matched line whose core region starts where the block
  starts. If the first line of the block that head and tail do not show is above the
  header, the lines above the header are taken off the block. What is left starts
  with the header and takes the place of the block: it is kept whole if it fits
  beside the floor, and split as below if not. Head and tail give up no line for the
  lines that were taken off. Those that head and tail do not show are added from the
  last one on, which is the one next to the header, as far as the budget has room,
  and only if every line from the header on is kept. Measured on 2026-12-27 with
  `--profile test`, on a log of 1,504 lines in which a failed test logged 300 lines
  above its `--- FAIL` line: the output holds the 15 lines of the head, the last 135
  of the 300 lines, the `--- FAIL` line and the 15 lines of the tail. It holds the
  same lines when the 20th of the 300 lines matches. Two other ways to cut such a
  block were rejected, because their output does not name the test that failed.
  Splitting it from its first line on, like any other block: commit 672dc00 did that,
  and on the same log its output holds the first 139 of the 300 lines and no
  `--- FAIL` line. Keeping it from its first matched line on: commit cfe3c8e of pull
  request 89 did that, and with the 20th line matching, its output holds that line,
  the 137 lines after it and no `--- FAIL` line.
- **A block still too long is split.** Head and tail give up lines for its lines
  up to the first one that they do not show, if these fit beside the floor together
  with the blocks before it. They give up no line for the lines after that one, the
  rest of the block: the rest is kept as far as the budget has room. When every line
  of it matches, as in a run of error lines, that is from its first line on. Measured
  on 2026-12-27 with the default flags, on 400 lines of 5 KB of which lines 200 and
  201 are error lines: the output holds 3 lines of the head, line 200 and 3 lines of
  the tail. On 800 lines of 80 bytes of which lines 301 to 500 are error lines, it
  holds the 15 lines of the head, lines 301 to 370 and the 15 lines of the tail. If
  the lines up to the first one that head and tail do not show do not fit beside the
  floor, head and tail give up no line, and step 5.2 discards the block like any
  other.
- **The rest of a split block is kept in three steps.** First its lines from the first
  on, as far as half of the room that the budget has left. Then its matched lines from
  the first on, as far as the budget has room. Then its other lines, from the first one
  that is not kept, as far as room is left. The second step is for a line that matches
  far below the header of its block, which `ExtentBlock` allows. `go test -v` prints
  the verdicts of the subtests below the `--- FAIL` line of their test, indented, so
  the block of that line holds all of them, and the `--- FAIL` line of a failed subtest
  comes after the `--- PASS` lines of the subtests that ran before it. Measured on
  2026-12-27 with `--profile test`, on a log of 1,605 lines in which a test has 400
  subtests and subtest 250 fails: the output holds the 15 lines of the head, the
  `--- FAIL` line of the test, the verdicts of the subtests 1 to 203, the `--- FAIL`
  line of subtest 250 and the 15 lines of the tail. Commit be2dca2 kept the rest from
  its first line on: on that log its output holds the verdicts of the subtests 1 to
  204, and not that of subtest 250.
- **The first step keeps what the first failure logged.** `go test` without `-v` prints
  what a failed test logged below its `--- FAIL` line, and nothing for a test that
  passes. So the blocks of the failed tests touch and are one block, in which the
  `--- FAIL` line of each test after the first is a matched line of the rest. Keeping
  the matched lines before every other line of the rest was rejected: with more matched
  lines than fit, the output names failed tests and holds no line that one of them
  logged. Commit 8a64c2c of pull request 93 did that. Measured on 2026-12-27 with
  `--profile test`, on a log of 7,842 lines in which 300 tests fail and each logs 25
  lines: the output of 8a64c2c holds the `--- FAIL` lines of the tests 1 to 139 with a
  marker after each, and no logged line. With the first step, the output holds the
  first two tests whole, 18 lines of the third, and the `--- FAIL` lines of the tests 4
  to 72 with a marker after each. The output of be2dca2 holds the first five tests
  whole, 10 lines of the sixth, and no `--- FAIL` line after that. When the matched
  lines fit in the room that the first step leaves, all of them are kept: with 30
  failed tests in place of 300, the output is that of 8a64c2c, with all 30 `--- FAIL`
  lines, the first four tests whole and 10 lines of the fifth.
- **Matched lines that are near each other are kept with the lines between them.** Two
  matched lines of the rest are near when the lines between them have no more bytes
  than one line can have ([Long lines](#long-lines)): 1/8 of the budget, which is
  1,024 bytes with the default flags. So two matched lines of the rest have a marker
  between them in the output only when more than that is between them in the log, and
  a block in which many lines match near each other is not cut into single lines. Two
  narrower rules were rejected for what they do to such a block: keeping every matched
  line alone, and keeping the lines between two matched lines only when they are no
  more than twice `Context` lines. Commit 820f6ce of pull request 93 has the second
  rule, and with `--context 0` it follows the first. Measured on 2026-12-27 with
  `--profile test`, on logs of 1,504 lines in which a failed test logs 300 lines below
  its `--- FAIL` line. With every fifth of the 300 lines matching and `--context 0`,
  the output of that commit holds the 60 matched lines and 50 markers that stand for 4
  lines each. With every sixth line matching and the default flags, it holds the 50
  matched lines and 38 markers that stand for 5 lines each. With the rule above, the
  outputs for the two logs hold the first 134 and 135 lines of the block, and no
  marker inside it. With every 25th line matching, the 24 lines between two matched
  lines have 1,272 bytes or more: the output holds the first 127 lines of the block,
  and the 7 matched lines after those with a marker before each.
- **A long run of near matched lines is cut like a run of error lines.** Its lines
  are kept from the first on, so the matched lines at its end are the ones that are
  lost. Measured on 2026-12-27 with `--profile test`, on a log of 1,670 lines in which
  a test has 400 subtests and every sixth fails: the verdicts of the failed subtests
  are 5 lines apart, and the output holds the verdicts of the subtests 1 to 204, with
  34 of the 66 `--- FAIL` lines among them. Commit be2dca2 holds the same lines. Commit
  820f6ce, with the rule of twice `Context` lines, holds all 66 in an output of 251
  lines, of which 47 are markers.
- **A split block gets less room than a whole one.** Keeping every line of it that
  fits beside the floor was rejected for the reason given for later blocks below: a
  log with a long run of error lines would lose head and tail down to the floor. So a
  run that is one line too long keeps fewer lines than a run that fits. Measured on
  2026-12-27 with the default flags, on 61 lines of 406 bytes: a run of 13 error
  lines is kept whole between 3 lines of the head and 3 of the tail, and a run of 14
  keeps its first line between 9 lines of the head and 9 of the tail.
- **No later block is kept this way.** Keeping as many blocks as fit beside the floor
  was rejected: every log with many errors would lose head and tail down to the
  floor, for errors that often follow from the first.
- **The head gives up lines before the tail gives up an error line.** Until head and
  tail fit the budget alone, each line comes from the side that is further above its
  floor. After that, while the next line of the tail is in an error block that head
  and tail do not make room for, the lines come from the head, down to its floor. If
  the tail gave up that line, step 5.2 would keep it only if its block fits together
  with every block before it. Measured on 2026-12-27 with the default flags, on 61
  lines of 406 bytes of which lines 31 and 52 are error lines: head and tail first
  fit at 10 lines each, so the tail starts with line 52. The output holds 8 lines of
  the head, line 31 and those 10 lines of the tail.
- **With the head at its floor, the tail gives up the error line.** Measured on
  2026-12-27 with `--head 3`, on 61 lines of 406 bytes of which lines 31 to 33 and 47
  are error lines: the tail starts with line 47, and the output holds 3 lines of the
  head, lines 31 to 33 and the last 13 lines. Keeping the error lines of the tail and
  giving up the lines between them was rejected: each line taken from between two
  kept lines leaves a marker in its place, so a short line frees little room or none.

`TestPare_HeadAndTailShrinkToKeepTheFirstErrorTheyDoNotShow`,
`TestPare_SplitsTheErrorBlockThatDoesNotFitBesideTheFloor`,
`TestPare_HeadAndTailStayWhenTheStartOfTheErrorBlockCannotFit` and
`TestPare_TheHeadGivesUpLinesBeforeTheTailGivesUpAnErrorLine` in
`internal/budget/budget_test.go` pin these rules on fixed logs, which include the
logs measured above. Over random logs,
`TestPare_KeepsTheFirstBlockHeadAndTailDoNotShowIfItFitsBesideTheFloor`,
`TestPare_KeepsTheStartOfTheFirstBlockThatDoesNotFitBesideTheFloor` and
`TestPare_TheTailGivesUpAnErrorLineOnlyWithTheHeadAtItsFloor` pin them. The rule for
the lines above a header is pinned in `internal/budget/profile_test.go`: on fixed
logs by `TestPare_HoldsALongBlockFromItsHeader`, and over random test logs by
`TestPare_KeepsTheFirstBlockFromItsHeaderIfThatFitsBesideTheFloor` and
`TestPare_TestProfileKeepsAFailLineOfEveryRun`. The rules for the rest of a split
block are pinned there too: on the logs measured above by
`TestPare_KeepsTheMatchedLinesOfASplitBlock`,
`TestPare_KeepsHalfTheRoomOfASplitBlockForItsFirstLines` and
`TestPare_KeepsNearMatchedLinesOfASplitBlockWithTheLinesBetweenThem`, and over random
test runs with subtests by
`TestPare_KeepsTheMatchedLinesOfASplitBlockBeforeItsOtherLines`.

The head gives up its lines also when that makes no room for the error line of the
tail, and no test pins this cost. A line between two error lines that stay leaves a
marker in its place. Measured on 2026-12-27 with the default flags, on 61 lines of 406
bytes of which lines 31 and 48 are error lines, and in which lines 1 to 15 alternate
between a line of 7 bytes and an error line of 300 bytes: head and tail first fit at 14
lines each, so the tail starts with line 48. The output holds lines 1 to 4, the error
lines 6 to 14 with a marker before each, line 31 and the last 13 lines, without line 48.

## Profiles

A profile preselects the matcher and the `Extent`. The only one today is
`test` (`TestPattern` + `ExtentBlock`), for piping a test runner's output. A
profile only ever changes *which lines are selected* — the budget policy above
is identical. `test` changes two things:

- **Structural failure anchors** instead of the generic error-word regex — it
  keys off `--- FAIL:` / `FAIL` / `panic:` (Go), `: error:` (Swift XCTest /
  clang), the fail marks `✘` `✗` `●` `✕` `×` (Swift Testing / jest / vitest),
  `FAILED` / `E ` (pytest), and `file:line:col:` build diagnostics — so ordinary
  log prose and passing lines don't match. The pattern itself is `TestPattern`
  in `internal/budget/profile.go`.
- **Whole assertion block** instead of a fixed `--context` radius — when an
  anchor matches, pare keeps the contiguous indented body around it (the
  `Error Trace` / `expected` / `actual` / got-want detail a runner prints),
  whether it sits below the header (`go test`) or above it (`go test -v`). The
  passing tests still collapse into `[... N lines omitted ...]`. When the block
  that head and tail make room for is too long for the budget, pare keeps its header,
  the lines next to the header, and the lines further down that match, such as the
  `--- FAIL` lines of subtests:
  [the error block that head and tail make room for](#the-error-block-that-head-and-tail-make-room-for).

Everything else is unchanged: pare still only **selects** lines and cuts long ones
(it never summarizes, counts, or emits JSON), still honors `--budget-bytes` /
`--tee`, and still never reads the upstream exit code. An explicit `--match`
still wins as the matcher; the profile's block behavior applies either way.

## Comparing two versions

`internal/budgetdiff` counts how the outputs of two commits differ, over 5,000 random
logs of each of nine kinds:

```sh
go run ./internal/budgetdiff 937f660 21d4876
```

It builds the `internal/budget` of each commit and cuts the same logs with both. The
flags are the defaults, with `--profile test` in the rows that name it. The logs are the
same bytes on every run, so the same two commits give the same numbers. It takes about a
minute and a half on 12 cores, and prints this table (measured on 2026-12-27):

937f660 → 21d4876, 5000 logs of each kind

| Log | Cut | Differ | No error line | Not every error line | More error lines | Fewer error lines | Only lines lost |
|---|---|---|---|---|---|---|---|
| lines of 20 to 133 bytes | 4492 | 0 | 0 → 0 | 0 → 0 | 0 | 0 | 0 |
| lines of 20 to 133 bytes, long runs of error lines | 4463 | 1866 | 956 → 0 | 2273 → 2268 | 1864 | 0 | 1 |
| lines of 300 to 500 bytes | 4946 | 540 | 0 → 0 | 3382 → 3303 | 522 | 1 | 2 |
| lines of 20 to 200 bytes, one in six of up to 6,000 | 4914 | 172 | 0 → 0 | 1748 → 1713 | 148 | 11 | 3 |
| lines of 3,000 to 6,000 bytes | 5000 | 3014 | 769 → 0 | 3974 → 3974 | 1908 | 0 | 0 |
| `--profile test`, body above `--- FAIL` | 4960 | 2114 | 1929 → 1929 | 3656 → 3654 | 6 | 0 | 1 |
| `--profile test`, body below `--- FAIL` | 4960 | 2128 | 1933 → 0 | 3736 → 3040 | 1947 | 0 | 2 |
| `--profile test`, body above `--- FAIL`, one line in five of it matches | 4952 | 2006 | 1823 → 1823 | 3624 → 3624 | 6 | 0 | 1 |
| `--profile test`, a test with 20 to 600 subtests | 4983 | 3532 | 3526 → 0 | 3532 → 2510 | 3532 | 0 | 0 |

- **Cut** counts the logs that at least one of the two commits cuts. The columns after it
  count only those logs.
- **Differ** counts the logs whose two outputs are not the same bytes.
- **No error line** counts the outputs without an error line, for the old commit → for
  the new one. Every log has at least one error line. In the rows with `--profile test`,
  only the `--- FAIL` lines count as error lines, those of subtests included.
- **Not every error line** counts the outputs that lack at least one error line of their
  log, for the old commit → for the new one. Most logs have more error lines than fit
  the budget, so this column is for comparing two commits: it shows a lost error line
  where **No error line** is 0 because another one is kept.
- **More error lines** and **Fewer error lines** compare the new output with the old one.
- **Only lines lost** counts the logs whose new output lacks lines of the old one and
  holds no line that the old one lacks.

In the last five columns, a line cut in the middle counts as a line that the output holds.

The last two kinds are for the lines that `--profile test` matches apart from the
`--- FAIL` line of a test. In the eighth, a line that a failed test logged holds
`main.go:3:5:` with the probability 1/5, and the matcher hits it. In the ninth, one
test has subtests of which 1 to 3 fail, and `go test -v` prints their `--- FAIL` lines
below that of the test. Measured on 2026-12-27 for be2dca2 → commit 8a64c2c of pull
request 93, which is the rule that the matched lines of the rest of a split block
come first
([The error block that head and tail make room for](#the-error-block-that-head-and-tail-make-room-for)):

| Log | Cut | Differ | No error line | Not every error line | More error lines | Fewer error lines | Only lines lost |
|---|---|---|---|---|---|---|---|
| `--profile test`, body above `--- FAIL`, one line in five of it matches | 4952 | 0 | 0 → 0 | 2527 → 2527 | 0 | 0 | 0 |
| `--profile test`, a test with 20 to 600 subtests | 4983 | 2510 | 0 → 0 | 2510 → 0 | 2510 | 0 | 0 |

The other seven rows have Differ 0 too. In the ninth kind, 2,510 outputs of be2dca2
lack a `--- FAIL` line, and no output of 8a64c2c does. The eighth kind has its logged
lines above the `--- FAIL` line, where that rule changes nothing: the row is for the
rule on the lines above a header, and it has Differ 1,962 and No error line 1,707 → 0
for the two commits of pull request 89, cfe3c8e → e71f203. Commit 820f6ce of pull
request 93 keeps two matched lines together by `Context` and not by their bytes. Its
table against be2dca2 is the same. 820f6ce → 8a64c2c has Differ 258 in the ninth kind,
with no output that has more or fewer error lines, and Differ 0 in the other eight:
in these logs the two rules differ only in the lines between the `--- FAIL` lines of
two failed subtests. Commit 79ea32f of pull request 93 adds the first of the three
steps, the half of the room for the first lines of the rest. 8a64c2c → 79ea32f has
Differ 0 in all nine kinds, and be2dca2 → 79ea32f gives the table above. That step
shows on a log with more matched lines far from each other than fit, such as the one
of 300 failed tests measured in that section. No kind generates such a log: a log of
the kinds with `--profile test` has at most three failed tests or subtests.

Both commits must have `budget.LookupProfile`, which 329a1d7 added. A change to the logs
in `internal/budgetdiff/logs.go` makes the table above stale, and
`TestKinds_GenerateTheSameLogsOnEveryRun` fails until its hash is updated.

## Non-goals

Deduplication, summarization, structured (JSON) per-tool parsing, and
streaming/follow are out of scope — see [non-goals.md](non-goals.md).
