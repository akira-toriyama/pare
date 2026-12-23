package budget

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// LineShare sets the length a line is cut to: 1/LineShare of the budget. The
	// plan of last resort keeps 2*FloorLines lines, so at 1/8 it leaves a quarter of
	// the budget for the marker and an error line.
	LineShare = 8
	// MinLineBytes is the least a line is cut to. Below it, a small budget would cut
	// the ordinary error lines that carry a path and a message.
	MinLineBytes = 256
	// CeilingHoldsFrom is the budget from which up the output is sure to fit, for a call
	// without a TeePath. From here on lineLimit is the budget's share, not the
	// minimum. A TeePath raises the minimum, and this number LineShare times as much.
	CeilingHoldsFrom = LineShare * MinLineBytes
)

// lineLimit is the most bytes an output line that is not a marker can have. The two
// markers a cut line can hold both name the tee path, so the path adds to the
// minimum and never takes the room of the text.
func lineLimit(budget int, teePath string) int {
	return max(budget/LineShare, MinLineBytes+2*len(teeClause(teePath)))
}

// cutLongLines returns lines with each one over the lineLimit cut to it. matchIdx is
// sorted and holds the lines a matcher hit. visible is visibleLines(lines).
func cutLongLines(lines, visible []string, matchIdx []int, opts Options) []string {
	limit := lineLimit(opts.BudgetBytes, opts.TeePath)
	out := slices.Clone(lines)
	for i, ln := range lines {
		if len(ln) <= limit {
			continue
		}
		var escapes [][]int
		if strings.IndexByte(ln, '\x1b') >= 0 {
			escapes = ansiEscape.FindAllStringIndex(ln, -1)
		}
		var match span
		if _, ok := slices.BinarySearch(matchIdx, i); ok {
			m := firstMatch(visible[i], opts.Matchers)
			match = span{rawOffset(escapes, m.start), rawOffset(escapes, m.end)}
		}
		out[i] = cutLine(ln, limit, opts.TeePath, escapes, match)
	}
	return out
}

// firstMatch is the match that starts first in s. A caller that needs every match
// must not loop over the rest of s: a pattern can scan to the end for each one, which
// is quadratic on a line of megabytes.
func firstMatch(s string, matchers []*regexp.Regexp) span {
	first := span{len(s), len(s)}
	for _, re := range matchers {
		if re == nil {
			continue
		}
		if loc := re.FindStringIndex(s); loc != nil && loc[0] < first.start {
			first = span{loc[0], loc[1]}
		}
	}
	return first
}

// rawOffset maps an offset in the visible text of a line to one in the line itself.
func rawOffset(escapes [][]int, visible int) int {
	raw := visible
	for _, e := range escapes {
		if e[0] > raw {
			break
		}
		raw += e[1] - e[0]
	}
	return raw
}

// cutLine keeps the start and the end of line in at most limit bytes, with a marker
// for what is left out. When match is in the part left out, half of the text kept is
// the text around the start of match.
func cutLine(line string, limit int, teePath string, escapes [][]int, match span) string {
	n := len(line)
	mark := len(marker(n, "byte", teePath)) // no marker in this line is longer
	side := (limit - mark) / 2
	keep := []span{{0, side}, {n - side, n}}
	if match.end > side && match.start < n-side {
		text := limit - 2*mark
		side = text / 4
		from := max(match.start-text/8, 0) // a message mostly follows its error word
		keep = []span{{0, side}, {from, min(from+text/2, n)}, {n - side, n}}
	}

	var b strings.Builder
	b.Grow(limit)
	prev := 0
	omitTo := func(end int) {
		m := marker(end-prev, "byte", teePath)
		if end-prev <= len(m) {
			m = line[prev:end] // the marker would save nothing
		}
		b.WriteString(m)
	}
	for _, sp := range keep {
		sp = wholeSpan(line, escapes, sp)
		sp.start = max(sp.start, prev)
		if sp.start >= sp.end {
			continue
		}
		omitTo(sp.start)
		b.WriteString(line[sp.start:sp.end])
		prev = sp.end
	}
	omitTo(n)
	return b.String()
}

// wholeSpan narrows sp until neither end is inside a UTF-8 character or a terminal
// escape. The escapes come second: they end in an ASCII byte, so on invalid UTF-8 a
// step back over continuation bytes could otherwise enter one.
func wholeSpan(line string, escapes [][]int, sp span) span {
	// In valid UTF-8 a character has at most UTFMax-1 continuation bytes. The bound
	// keeps a line of binary data from being skipped to its end.
	for range utf8.UTFMax - 1 {
		if sp.start < len(line) && !utf8.RuneStart(line[sp.start]) {
			sp.start++
		}
		if sp.end > 0 && sp.end < len(line) && !utf8.RuneStart(line[sp.end]) {
			sp.end--
		}
	}
	for _, e := range escapes {
		if e[0] < sp.start && sp.start < e[1] {
			sp.start = e[1]
		}
		if e[0] < sp.end && sp.end < e[1] {
			sp.end = e[0]
		}
	}
	return sp
}
