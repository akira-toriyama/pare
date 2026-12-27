package budget

import (
	"bytes"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

var (
	lineMarkerRe = regexp.MustCompile(`^\[\.\.\. \d+ lines? omitted( \(full: .*\))? \.\.\.\]$`)
	byteMarkerRe = regexp.MustCompile(`\[\.\.\. (\d+) bytes omitted( \(full: .*?\))? \.\.\.\]`)
)

// assertInvariants checks pare's contract. Input that fits comes back byte-identical.
// Over budget, every line that is not a marker is a line of the input, whole or with
// marked gaps, and no such line is longer than the lineLimit. From CeilingHoldsFrom
// up, the output is within the budget.
func assertInvariants(t *testing.T, input []byte, opts Options, res Result) {
	t.Helper()
	if opts.BudgetBytes == 0 || len(input) <= opts.BudgetBytes {
		if !bytes.Equal(res.Output, input) {
			t.Fatalf("fast path must be identity:\n in=%q\nout=%q", input, res.Output)
		}
		return
	}
	if res.OmittedLines < 0 || res.KeptLines < 0 {
		t.Fatalf("negative counts: %+v", res)
	}
	if res.Truncated == bytes.Equal(res.Output, input) {
		t.Fatalf("Truncated = %v, but output equals input: %v", res.Truncated, !res.Truncated)
	}
	limit := lineLimit(opts.BudgetBytes, opts.TeePath)
	if opts.BudgetBytes >= LineShare*lineLimit(0, opts.TeePath) && len(res.Output) > opts.BudgetBytes {
		t.Fatalf("output has %d bytes, over the budget of %d", len(res.Output), opts.BudgetBytes)
	}
	whole := make(map[string]bool)
	var long []string
	for _, ln := range strings.Split(string(input), "\n") {
		whole[ln] = true
		if len(ln) > limit {
			long = append(long, ln)
		}
	}
	for _, ln := range strings.Split(string(res.Output), "\n") {
		if lineMarkerRe.MatchString(ln) {
			continue
		}
		if len(ln) > limit {
			t.Fatalf("output line has %d bytes, over the limit of %d: %q", len(ln), limit, ln)
		}
		if !whole[ln] && !slices.ContainsFunc(long, func(in string) bool { return isCutOf(ln, in, opts.Matchers) }) {
			t.Fatalf("output line is neither an input line nor a cut one: %q", ln)
		}
	}
}

// isCutOf reports whether out is in with marked gaps: the text between the markers is
// at the offsets their counts give, each marker is shorter than its gap, no gap starts
// or ends inside a UTF-8 character or a terminal escape, and the start of the first
// match is not in a gap.
func isCutOf(out, in string, matchers []*regexp.Regexp) bool {
	escapes := ansiEscape.FindAllStringIndex(in, -1)
	match := rawOffset(escapes, firstMatch(visibleLines([]string{in})[0], matchers).start)
	insideEscape := func(p int) bool {
		return slices.ContainsFunc(escapes, func(e []int) bool { return e[0] < p && p < e[1] })
	}
	pos, prev := 0, 0 // in in, in out
	for _, m := range byteMarkerRe.FindAllStringSubmatchIndex(out, -1) {
		text := out[prev:m[0]]
		if !strings.HasPrefix(in[pos:], text) {
			return false
		}
		n, err := strconv.Atoi(out[m[2]:m[3]])
		start := pos + len(text)
		end := start + n
		if err != nil || n <= m[1]-m[0] || end > len(in) || insideEscape(start) || insideEscape(end) ||
			(start <= match && match < end) {
			return false
		}
		pos, prev = end, m[1]
	}
	return in[pos:] == out[prev:] && (!utf8.ValidString(in) || utf8.ValidString(out))
}

// fuzzPare clamps the ints because the fuzzer often tries extremes such as
// MinInt, and a budget at or below 0 only reaches the early return.
func fuzzPare(re *regexp.Regexp, ext Extent) func(t *testing.T, input []byte, budget, head, tail, ctx int) {
	return func(t *testing.T, input []byte, budget, head, tail, ctx int) {
		opts := Options{
			BudgetBytes: clamp(budget, 0, 1<<20),
			Head:        clamp(head, 0, 100000),
			Tail:        clamp(tail, 0, 100000),
			Context:     clamp(ctx, 0, 10000),
			Matchers:    []*regexp.Regexp{re},
			Extent:      ext,
		}
		assertInvariants(t, input, opts, Pare(input, opts))
	}
}

// longLineInputs are over a budget of CeilingHoldsFrom because of their long lines.
var longLineInputs = []string{
	strings.Repeat("x", 5000),
	strings.Repeat(strings.Repeat("y", 700)+"\n", 6),
	strings.Repeat("\x1b[32m日本語\x1b[0m ", 200) + "error: 壊れた\r" + strings.Repeat("\x1b]8;;http://e/\x07é\x1b]8;;\x07", 200) + "\n",
	strings.Repeat("ok\n", 50) + "--- FAIL: TestX\n\t" + strings.Repeat("got ", 800) + "\n" + strings.Repeat("ok\n", 50),
	// A run of error lines that the floor leaves room for one of.
	strings.Repeat(strings.Repeat("y", 700)+"\n", 6) + strings.Repeat("error: "+strings.Repeat("z", 700)+"\n", 3) + strings.Repeat(strings.Repeat("y", 700)+"\n", 6),
}

func FuzzPare(f *testing.F) {
	for _, s := range []string{
		"", "a", "a\n", "a\nb\nc\n", "hello\nERROR: boom\nworld\n",
		strings.Repeat("line\n", 100), "no-trailing-newline",
		strings.Repeat("line\n", 50) + "\x1b[31merror\x1b[0m: boom\n" + strings.Repeat("line\n", 50),
	} {
		f.Add([]byte(s), 100, 3, 3, 1)
	}
	for _, s := range longLineInputs {
		f.Add([]byte(s), CeilingHoldsFrom, 3, 3, 1)
	}
	f.Fuzz(fuzzPare(regexp.MustCompile(DefaultPattern), ExtentLine))
}

// FuzzPareBlockExtent is a target of its own because `go test -fuzz` accepts one
// per run. CI runs both.
func FuzzPareBlockExtent(f *testing.F) {
	for _, s := range []string{
		"", "a\n", "--- FAIL: TestX (0.0s)\n    x_test.go:1: got 1 want 2\n",
		"pass\npass\n--- FAIL: TestY\n\tdetail line\nFAIL\tpkg\t0.1s\n",
		strings.Repeat("--- PASS: TestZ (0.0s)\n", 50) + "panic: boom\n\tgoroutine 1\n",
		strings.Repeat("ok\n", 50) + "\x1b[31m--- FAIL: TestX\x1b[0m\n\x1b[2m\tbody\x1b[0m\n" + strings.Repeat("ok\n", 50),
		// More lines above the header than fit beside the floor.
		strings.Repeat("ok\n", 50) + strings.Repeat("\tb\n", 20) + "--- FAIL: TestX\n" + strings.Repeat("ok\n", 50),
		// The same, and one of those lines matches too.
		strings.Repeat("ok\n", 50) + "\tb\n\ta.go:3:5: b\n" + strings.Repeat("\tb\n", 18) + "--- FAIL: TestX\n" + strings.Repeat("ok\n", 50),
	} {
		f.Add([]byte(s), 100, 3, 3, 2)
	}
	for _, s := range longLineInputs {
		f.Add([]byte(s), CeilingHoldsFrom, 3, 3, 2)
	}
	f.Fuzz(fuzzPare(regexp.MustCompile(TestPattern), ExtentBlock))
}
