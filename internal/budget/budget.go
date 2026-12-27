// Package budget implements pare's core: fitting arbitrary command output into
// a byte budget while preserving the lines most useful for debugging — the
// head, the tail, and any lines matching "error" patterns (with surrounding
// context). Everything a blind `| tail` throws away in the middle.
//
// The package does no I/O, so the budget policy is testable and fuzzable on plain
// bytes. docs/algorithm.md states that policy.
package budget

import (
	"bytes"
	"cmp"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
)

// DefaultPattern matches the error-ish lines pare protects when no --match is
// given. Word-anchored and case-insensitive so it fires on real diagnostics
// without swallowing ordinary prose. `\w*` takes in the class names runtimes print
// (TypeError, NullPointerException). `ERR!` (npm) stands outside the group because
// no word boundary follows a `!`.
const DefaultPattern = `(?i)\b(\w*(error|exception)|fail(ed|ure)?|fatal|panic|abort|denied|traceback|undefined symbol|cannot find|assert)\b|\bERR!`

// ansiEscape matches the terminal escapes tools write into a log: CSI (colors,
// erase), OSC up to its BEL or ST (hyperlinks), and the short ones such as
// `ESC ( B`. An unterminated CSI or OSC falls through to the last branch, which
// takes its introducer alone, so a cut-off escape never hides the text after it.
var ansiEscape = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[ -/]*[0-~])`)

// Extent selects how a matched line expands into a must-keep region before the
// budget machinery adds Context around it.
type Extent int

const (
	// ExtentLine keeps just the matched line.
	ExtentLine Extent = iota
	// ExtentBlock also keeps the contiguous, strictly-more-indented (non-blank)
	// lines immediately above and below the match — the assertion body a test
	// runner prints under (or, with `go test -v`, above) a failure header — as
	// one unit.
	ExtentBlock
)

// FloorLines is the minimum head/tail auto-shrink will leave, unless the caller
// asked for fewer. A budget too small even for that is exceeded, which takes one
// below CeilingHoldsFrom: output over budget is more use to the reader than none.
const FloorLines = 3

// Options configures a Pare call. The zero value has no budget, so it returns the
// input unchanged.
type Options struct {
	BudgetBytes int              // total byte ceiling for the output
	Head        int              // lines kept from the top
	Tail        int              // lines kept from the bottom
	Context     int              // lines of context kept around each matched line
	Matchers    []*regexp.Regexp // error-line matchers (OR-ed); nil ⇒ head/tail only
	Extent      Extent           // how a match expands into a must-keep region
	TeePath     string           // when set, referenced inside omission markers
}

// Defaults are the option values pare uses when a flag is not given. They live
// here, not in the flag definitions, so `--help` reports the real numbers.
// Matchers is nil: the pattern comes from the Profile in force once the caller
// has resolved --match.
func Defaults() Options {
	return Options{BudgetBytes: 8192, Head: 15, Tail: 15, Context: 2, Extent: ExtentLine}
}

// Result reports what Pare produced. Output is the truncated (or, when it
// already fit, untouched) text, and Truncated says that it differs from the input.
// The counts are of real input lines, excluding the omission-marker lines Pare
// inserts. A line cut in the middle counts as kept.
type Result struct {
	Output       []byte
	Truncated    bool
	InputLines   int
	KeptLines    int
	OmittedLines int
}

// span is a half-open range [start,end) of line indices.
type span struct{ start, end int }

// Pare fits input within opts.BudgetBytes. Input that already fits is returned
// unchanged, so piping a small result through pare costs nothing. Over budget,
// what is given up goes in this order: the middle of each long line, then context,
// then error blocks from the back (later errors often follow from the first), then
// head/tail down to the floor. Long lines come first because no choice of lines can
// fit one that is longer than the budget.
//
// The blocks heldBack counts are the exception to that order. If they fit beside
// the floor, head/tail give up lines to keep them. The last of them is the first
// error block that head/tail do not show when they fit the budget alone: the error
// a blind `| tail` loses, and a head and tail that fill the budget would lose it
// the same way. A block too long to fit there is cut down in two steps. If its
// lines that head/tail do not show start above its header, the lines above the
// header are taken off it: `go test -v` prints the body of a failed test above the
// `--- FAIL` line. If what is left is still too long, it is split:
// head/tail give up lines for its lines up to the first one they do not show. The
// other lines of the block are kept only where room is left, the nearest to the kept
// ones first. Among the lines after the kept ones, the matched lines come before the
// others once the nearest have half of that room. While head/tail give up lines, the
// head gives first when the tail would lose an error line. docs/algorithm.md has the
// alternatives that were rejected.
//
// Candidate plans are measured with layout.size and only the chosen one is
// rendered: rendering every one took 38 seconds on a log of 40,000 lines.
func Pare(input []byte, opts Options) Result {
	inputLines := countLines(input)
	if opts.BudgetBytes <= 0 || len(input) <= opts.BudgetBytes {
		return Result{Output: input, InputLines: inputLines, KeptLines: inputLines}
	}

	lines, trailingNL := splitLines(input)
	n := len(lines)

	// Selection reads the visible text of the whole line; the layout holds the lines
	// as they are written, cut and with their color bytes.
	visible := visibleLines(lines)
	var matchIdx []int
	for i, ln := range visible {
		for _, re := range opts.Matchers {
			if re != nil && re.MatchString(ln) {
				matchIdx = append(matchIdx, i)
				break
			}
		}
	}
	cores := coreSpans(visible, matchIdx, opts.Extent)

	lay := newLayout(cutLongLines(lines, visible, matchIdx, opts), trailingNL, opts.TeePath)
	fits := func(plan []span) bool { return lay.size(plan) <= opts.BudgetBytes }
	render := func(plan []span) Result {
		res := lay.render(plan, n)
		res.Truncated = !bytes.Equal(res.Output, input)
		return res
	}

	// Cutting the long lines can be enough. Past this check the whole input does not
	// fit, which Phase B relies on.
	if whole := []span{{0, n}}; fits(whole) {
		return render(whole)
	}

	h0 := clamp(opts.Head, 0, n)
	t0 := clamp(opts.Tail, 0, n)
	floorH := min(h0, FloorLines)
	floorT := min(t0, FloorLines)
	maxCtx := max(opts.Context, 0)
	if len(cores) == 0 {
		maxCtx = 0 // every context gives the same plan
	}
	blocks0 := expandBlocks(cores, 0, n)

	// coreBytes[i] is the bytes of the lines of lines[:i] that are in a core. With
	// it, Phase A can tell without a scan that no context fits.
	coreBytes := make([]int, n+1)
	for _, b := range blocks0 {
		for i := b.start; i < b.end; i++ {
			coreBytes[i+1] = lay.pre[i+1] - lay.pre[i]
		}
	}
	for i := range n {
		coreBytes[i+1] += coreBytes[i]
	}

	// held is the number of leading blocks that Phase B does not discard. It is
	// unknown until head/tail fit alone, because heldBack reads which blocks they
	// show then. split says that the last of them is the start of a block that was
	// too long to hold whole, and that blocks0[held] is the rest of that block.
	// above is the lines that were taken off the start of the last held block, up to
	// its header. From then on they are in no block of blocks0.
	held, split, above := -1, false, span{}
	// shortA and shortB put off the measurements that cannot fit. A measurement sets
	// shortA to the least by which a plan of Phase A is over the budget, and shortB
	// to the bytes by which the held blocks of Phase B are over it. Each line that
	// head/tail give up then takes off the most that it can have freed. While one of
	// the two is above 0, its plans cannot fit and are not measured: a measurement
	// reads every block, and the loop runs once per line of head/tail.
	shortA, shortB := 0, 0
	h, t := h0, t0
	for {
		base := baseSpans(h, t, n)

		// Phase A: keep every error block, shrinking context from max to 0. Not
		// monotone in c (narrowing a block that touched head/tail opens a gap
		// whose marker can outweigh the lines it replaces), so this is a scan.
		// Every plan of the scan holds the lines of head/tail and of the cores,
		// so the scan is skipped when those lines alone are over the budget. The
		// scan reads every core once per context, and this loop can run once per
		// line of head/tail: without the check, --head 5000 --tail 5000 took over
		// 11 seconds on a log of 40,000 lines, half of them error lines.
		tailStart := max(h, n-t)
		if shortA <= 0 && lay.pre[h]+lay.pre[n]-lay.pre[tailStart]+coreBytes[tailStart]-coreBytes[h] <= opts.BudgetBytes {
			shortA = math.MaxInt
			for c := maxCtx; c >= 0; c-- {
				plan := combine(base, expandBlocks(cores, c, n))
				over := lay.size(plan) - opts.BudgetBytes
				if over <= 0 {
					return render(plan)
				}
				shortA = min(shortA, over)
			}
		}

		// Phase B: context 0, discard error blocks from the back (newest first),
		// down to the held ones. With none held, k == 0 is head/tail alone.
		// Dropping the last block never grows the output unless the plan with it
		// was the whole input (which does not fit), so fits is monotone in k and
		// the largest fitting k is found by bisection. The rest of a split block is
		// the exception: it touches the block before it, so dropping it can open a
		// gap whose marker is longer than its lines. The bisection never steps
		// below it, because it starts at held, which fits.
		fitsK := func(k int) bool { return fits(combine(base, blocks0[:k])) }
		if held < 0 && fitsK(0) {
			// Blocks are held back only if they fit beside the floor. Then the
			// loop returns a plan with them at the floor or before it, so no line
			// of head/tail is given up for a block that is dropped after all.
			held = heldBack(blocks0, base)
			floor := baseSpans(floorH, floorT, n)
			if held > 0 && !fits(combine(floor, blocks0[:held])) {
				// The block that base does not show is too long. With ExtentBlock
				// it can start with lines above its header m, the matched line
				// that they are the body of. One of them can match too, and its
				// core lies inside the core of the header. So the header is the
				// last matched line whose core starts where the block starts. If
				// the first line that base does not show is above m, a block held
				// from its start would keep the lines above m in place of m, the
				// line that names the failure. So they are taken off, and b starts
				// with m.
				before, b, body := blocks0[:held-1], blocks0[held-1], span{}
				m := b.start
				for i, _ := slices.BinarySearch(matchIdx, b.start); i < len(matchIdx) && matchIdx[i] < b.end; i++ {
					if cores[i].start == b.start {
						m = matchIdx[i]
					}
				}
				if m > max(b.start, h) {
					body, b = span{b.start, m}, span{m, b.end}
				}
				// What is held of a block that is split ends with its first line
				// that base does not show: before that line are the lines of it
				// that the head shows. lead is never the whole of b: b was measured
				// not to fit, by the check above or, when lines were taken off it,
				// by the case before this one.
				lead := span{b.start, max(b.start, h) + 1}
				switch {
				case body.start < body.end && fits(combine(floor, before, []span{b})):
					blocks0 = slices.Concat(before, []span{b}, blocks0[held:])
					above = body
				case fits(combine(floor, before, []span{lead})):
					blocks0 = slices.Concat(before, []span{lead, {lead.end, b.end}}, blocks0[held:])
					split, above = true, body
				default:
					held = 0
				}
			}
		}
		if held >= 0 && shortB <= 0 {
			shortB = lay.size(combine(base, blocks0[:held])) - opts.BudgetBytes
		}
		if held >= 0 && shortB <= 0 {
			k := largest(held, len(blocks0), fitsK)
			plan := combine(base, blocks0[:k])
			switch {
			case split && k == held:
				// The rest of the split block does not fit whole, so it starts
				// before the tail. limit is where it ends or the tail starts.
				lead, rest := blocks0[held-1], blocks0[held]
				limit := min(rest.end, n-t)
				upTo := func(end int) []span { return combine(plan, []span{{lead.start, end}}) }
				// Its lines from the first on get half of the room that the budget
				// has left, before any matched line further down. They say what
				// the first failure was: `go test` prints what a failed test
				// logged below its `--- FAIL` line, and the `--- FAIL` lines of
				// the tests that failed after it are matched lines of the same
				// block. Without this half, a block with more of those than fit
				// comes out as matched lines with a marker after each, and with
				// no line that a test logged. The last line before limit is never
				// added, so the line after the added ones is omitted, and one
				// line less never grows the output.
				half := (lay.size(plan) + opts.BudgetBytes) / 2
				first := largest(lead.end, limit-1, func(end int) bool { return lay.size(upTo(end)) <= half })
				plan = upTo(first)
				// Then its matched lines. With ExtentBlock a line can match far
				// below the header of its block: `go test -v` prints the verdict
				// of a failed subtest below the verdicts of the subtests that ran
				// before it. Two matched lines are added with the lines between
				// them when those are no longer than one line may be: without
				// that, a block in which many lines match near each other comes
				// out as single lines with a marker after each. The lines of
				// these runs are added from the first.
				// All of them are measured apart: the last one can touch the tail,
				// and a plan without a marker there can be the smaller one. Short
				// of that, the line after the added ones is always omitted, and
				// one line less never grows the output.
				runs := lay.matchedRuns(matchIdx, lead.start, limit, lineLimit(opts.BudgetBytes, opts.TeePath))
				matched := func(end int) []span { return combine(plan, below(runs, end)) }
				end := limit
				if !fits(matched(end)) {
					end = largest(first, limit-1, func(end int) bool { return fits(matched(end)) })
				}
				runs = below(runs, end)
				plan = combine(plan, runs)
				// Then the other lines again, from the first that is not kept.
				// The lines up to a kept run take the place of their marker,
				// which can be the longer of the two. So they are added whole
				// while that fits, and the size is counted, not bisected. The
				// lines up to the first run that is not reached this way, or up
				// to limit, are added from the first and never the last one: with
				// that one they are whole, which was counted not to fit, or the
				// block is whole. So the line after the added ones is omitted
				// here too.
				from, stop, size := first, limit, lay.size(plan)
				for _, r := range runs {
					if r.start > from {
						if size += lay.closing(span{from, r.start}); size > opts.BudgetBytes {
							stop = r.start
							break
						}
					}
					from = max(from, r.end)
				}
				plan = upTo(largest(from, stop-1, func(end int) bool { return fits(upTo(end)) }))
			case above.start < above.end:
				// The plan holds every line of the block that above was taken off:
				// that block was not split, or its rest fits. The lines of above
				// are added from the last, the one next to the header. All
				// of them that the head does not show are measured apart: the
				// first of those can touch the head, and a plan without a marker
				// there can be the smaller one. Short of that, the line before the
				// added ones is always omitted, and one line less never grows the
				// output.
				first := max(above.start, h)
				from := func(start int) []span { return combine(plan, []span{{start, above.end}}) }
				if !fits(from(first)) {
					first = above.end - largest(0, above.end-first-1, func(lines int) bool { return fits(from(above.end - lines)) })
				}
				if first < above.end {
					plan = from(first)
				}
			}
			return render(plan)
		}

		// With blocks held back, Phase B has returned by the floor. So head/tail
		// alone do not fit here.
		if h <= floorH && t <= floorT {
			return render(base) // possibly over budget: see FloorLines
		}
		// Blocks are held from the first fit of head/tail on. From then on, the
		// line that the tail gives up next is lost if it is in a block that is not
		// held: Phase B keeps a later block only if it fits with every block
		// before it.
		h1, t1 := shrinkOne(h, t, floorH, floorT, held > 0 && covers(blocks0[held:], n-t))
		// The line that is given up takes at most its bytes and its newline off
		// the output, whatever blocks the plan holds: its place goes to the marker
		// beside it, or to a new one.
		freed := lay.pre[h] - lay.pre[h1] + lay.pre[n-t1] - lay.pre[n-t] + 1
		shortA, shortB = shortA-freed, shortB-freed
		h, t = h1, t1
	}
}

// shrinkOne takes one line from head/tail: from the side that is further above its
// floor, or from the head while it is above its floor when keepTail is set. The
// caller has ruled out both sides being at the floor.
func shrinkOne(h, t, floorH, floorT int, keepTail bool) (int, int) {
	if h > floorH && (keepTail || h-floorH >= t-floorT) {
		return h - 1, t
	}
	return h, t - 1
}

// covers reports whether line i is in one of spans, which are sorted and do not
// overlap.
func covers(spans []span, i int) bool {
	j, _ := slices.BinarySearchFunc(spans, i, func(s span, i int) int { return cmp.Compare(s.end-1, i) })
	return j < len(spans) && spans[j].start <= i
}

// largest is the largest k in [lo, hi] for which ok holds. ok(lo) must hold, and ok
// must not hold again above a k for which it does not.
func largest(lo, hi int, ok func(int) bool) int {
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if ok(mid) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// matchedRuns is the lines of matchIdx in [from, to), as sorted spans. Two of them
// are in one span, together with the lines between them, when those lines have no
// more than bridge bytes.
func (l layout) matchedRuns(matchIdx []int, from, to, bridge int) []span {
	var runs []span
	i, _ := slices.BinarySearch(matchIdx, from)
	for ; i < len(matchIdx) && matchIdx[i] < to; i++ {
		m := matchIdx[i]
		if last := len(runs) - 1; last >= 0 && l.pre[m]-l.pre[runs[last].end] <= bridge {
			runs[last].end = m + 1
		} else {
			runs = append(runs, span{m, m + 1})
		}
	}
	return runs
}

// below is the lines of spans below end. spans are sorted and do not overlap.
func below(spans []span, end int) []span {
	i, _ := slices.BinarySearchFunc(spans, end, func(s span, end int) int { return cmp.Compare(s.start, end) })
	out := slices.Clone(spans[:i])
	if i > 0 {
		out[i-1].end = min(out[i-1].end, end)
	}
	return out
}

// heldBack is the number of blocks, counted from the first, that Pare keeps while it
// gives up lines of head/tail: the first block that base does not show whole, and
// the blocks before it. base is head/tail at the first size that fits the budget
// alone. The blocks before lie in its head. They are counted because Pare keeps a
// prefix of the blocks, and none of them ends the count because the reader of that
// head has seen it: a match in the first lines of a log would otherwise be kept in
// place of the error further down. heldBack is 0 when base shows every block.
func heldBack(blocks, base []span) int {
	return 1 + slices.IndexFunc(blocks, func(b span) bool {
		return !slices.ContainsFunc(base, func(s span) bool { return s.start <= b.start && b.end <= s.end })
	})
}

// layout is the split input plus what measuring a plan needs: the byte prefix
// sum of the lines and the marker geometry. size and render agree byte for
// byte — that equality is the contract the bisection in Pare rests on, and
// TestLayout_SizeMatchesRender pins it.
type layout struct {
	lines      []string
	pre        []int // pre[i] = total bytes of lines[:i]
	trailingNL bool
	teePath    string
	markerBase int // len(marker(k, "line", teePath)) minus k's digits and the plural s
}

func newLayout(lines []string, trailingNL bool, teePath string) layout {
	pre := make([]int, len(lines)+1)
	for i, ln := range lines {
		pre[i+1] = pre[i] + len(ln)
	}
	return layout{
		lines:      lines,
		pre:        pre,
		trailingNL: trailingNL,
		teePath:    teePath,
		markerBase: len(marker(1, "line", teePath)) - 1,
	}
}

// markerLen is len(marker(k, "line", l.teePath)). It does not format the marker because
// the bisection in Pare calls it once per gap and candidate.
func (l layout) markerLen(k int) int {
	size := l.markerBase + digits(k)
	if k != 1 {
		size++ // "lines"
	}
	return size
}

// size is len(render(plan).Output).
func (l layout) size(plan []span) int {
	n := len(l.lines)
	total, items, prev := 0, 0, 0
	for _, sp := range plan {
		if sp.start > prev {
			total += l.markerLen(sp.start - prev)
			items++
		}
		total += l.pre[sp.end] - l.pre[sp.start]
		items += sp.end - sp.start
		prev = sp.end
	}
	if prev < n {
		total += l.markerLen(n - prev)
		items++
	}
	if items > 0 {
		total += items - 1
	}
	if l.trailingNL {
		total++
	}
	return total
}

// closing is the bytes by which the output grows when the lines of gap are kept in
// place of the marker that stands for them. The lines before and after gap are kept.
// It is negative when the marker is longer than the lines.
func (l layout) closing(gap span) int {
	k := gap.end - gap.start
	return l.pre[gap.end] - l.pre[gap.start] + k - 1 - l.markerLen(k)
}

// render writes the plan with one omission marker per gap. It leaves Truncated to
// Pare, which has the input to compare with: a plan that omits no line can still hold
// a cut line.
func (l layout) render(plan []span, n int) Result {
	var b strings.Builder
	b.Grow(l.size(plan))
	first := true
	write := func(s string) {
		if !first {
			b.WriteByte('\n')
		}
		b.WriteString(s)
		first = false
	}

	omitted, prev := 0, 0
	for _, sp := range plan {
		if sp.start > prev {
			k := sp.start - prev
			omitted += k
			write(marker(k, "line", l.teePath))
		}
		for i := sp.start; i < sp.end; i++ {
			write(l.lines[i])
		}
		prev = sp.end
	}
	if prev < n {
		k := n - prev
		omitted += k
		write(marker(k, "line", l.teePath))
	}
	if l.trailingNL {
		b.WriteByte('\n')
	}
	return Result{Output: []byte(b.String()), InputLines: n, KeptLines: n - omitted, OmittedLines: omitted}
}

// marker is the text that stands for k omitted units. The unit is "line" on a line
// of its own, and "byte" inside a line that is cut.
func marker(k int, unit, teePath string) string {
	if k != 1 {
		unit += "s"
	}
	return fmt.Sprintf("[... %d %s omitted%s ...]", k, unit, teeClause(teePath))
}

func teeClause(teePath string) string {
	if teePath == "" {
		return ""
	}
	return " (full: " + teePath + ")"
}

func digits(k int) int {
	d := 1
	for k >= 10 {
		k /= 10
		d++
	}
	return d
}

func baseSpans(h, t, n int) []span {
	var spans []span
	if h > 0 {
		spans = append(spans, span{0, min(h, n)})
	}
	if t > 0 {
		spans = append(spans, span{max(n-t, 0), n})
	}
	return mergeSpans(spans)
}

// visibleLines returns the lines as a terminal shows them. A color code defeats
// both a `^` anchor and `\b` (the `m` that ends it is a word character), and hides
// the indentation blockExtent measures. Lines without an escape are shared, not
// copied; with no escape at all, lines itself is returned.
func visibleLines(lines []string) []string {
	var out []string
	for i, ln := range lines {
		if strings.IndexByte(ln, '\x1b') < 0 {
			continue
		}
		if out == nil {
			out = slices.Clone(lines)
		}
		out[i] = ansiEscape.ReplaceAllString(ln, "")
	}
	if out == nil {
		return lines
	}
	return out
}

// coreSpans is the minimal must-keep span of each match. Context is added later,
// by expandBlocks, because Pare shrinks the context and never the core.
func coreSpans(lines []string, idx []int, ext Extent) []span {
	if len(idx) == 0 {
		return nil
	}
	out := make([]span, 0, len(idx))
	for _, i := range idx {
		if ext == ExtentBlock {
			out = append(out, blockExtent(lines, i))
		} else {
			out = append(out, span{i, i + 1})
		}
	}
	return out
}

// blockExtent expands a matched line by the rule ExtentBlock states. Going by
// indentation alone covers every runner that indents a failure's body, so pare
// needs no parser per framework.
func blockExtent(lines []string, i int) span {
	base := indentWidth(lines[i])
	start, end := i, i+1
	for j := i - 1; j >= 0; j-- {
		if isBlank(lines[j]) || indentWidth(lines[j]) <= base {
			break
		}
		start = j
	}
	for j := i + 1; j < len(lines); j++ {
		if isBlank(lines[j]) || indentWidth(lines[j]) <= base {
			break
		}
		end = j + 1
	}
	return span{start, end}
}

// indentWidth counts a tab as one unit, like a space. blockExtent only compares
// lines of one block, which a runner indents the same way.
func indentWidth(s string) int {
	w := 0
	for _, r := range s {
		if r != ' ' && r != '\t' {
			break
		}
		w++
	}
	return w
}

func isBlank(s string) bool { return strings.TrimSpace(s) == "" }

// expandBlocks returns the blocks sorted by start: Pare keeps a prefix of them to
// drop the latest.
func expandBlocks(cores []span, context, n int) []span {
	if len(cores) == 0 {
		return nil
	}
	spans := make([]span, 0, len(cores))
	for _, c := range cores {
		spans = append(spans, span{max(c.start-context, 0), min(c.end+context, n)})
	}
	return mergeSpans(spans)
}

func combine(groups ...[]span) []span {
	return mergeSpans(slices.Concat(groups...))
}

// mergeSpans merges adjacent spans as well as overlapping ones, so two touching
// spans never leave a zero-line gap that would emit a marker.
func mergeSpans(spans []span) []span {
	if len(spans) == 0 {
		return nil
	}
	s := slices.Clone(spans)
	slices.SortFunc(s, func(a, b span) int { return cmp.Compare(a.start, b.start) })
	out := []span{s[0]}
	for _, sp := range s[1:] {
		last := &out[len(out)-1]
		if sp.start <= last.end {
			if sp.end > last.end {
				last.end = sp.end
			}
			continue
		}
		out = append(out, sp)
	}
	return out
}

// splitLines splits with strings.Split and not a bufio.Scanner, because it has to
// round-trip exactly: a Scanner drops a \r and refuses a very long line.
func splitLines(input []byte) (lines []string, trailingNL bool) {
	s := string(input)
	if s == "" {
		return nil, false
	}
	trailingNL = strings.HasSuffix(s, "\n")
	if trailingNL {
		s = s[:len(s)-1]
	}
	return strings.Split(s, "\n"), trailingNL
}

// countLines is len(splitLines(input)) without copying the input, for the path
// that returns the input untouched.
func countLines(input []byte) int {
	if len(input) == 0 {
		return 0
	}
	c := bytes.Count(input, []byte{'\n'})
	if input[len(input)-1] != '\n' {
		c++
	}
	return c
}

func clamp(v, lo, hi int) int { return max(lo, min(v, hi)) }
