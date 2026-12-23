package budget

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

var markerRe = regexp.MustCompile(`^\[\.\.\. \d+ lines? omitted( \(full: .*\))? \.\.\.\]$`)

// assertInvariants checks pare's contract: input that fits comes back
// byte-identical, and every line that is not a marker is a line of the input.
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
	inputLines := make(map[string]bool)
	for _, ln := range strings.Split(string(input), "\n") {
		inputLines[ln] = true
	}
	for _, ln := range strings.Split(string(res.Output), "\n") {
		if markerRe.MatchString(ln) {
			continue
		}
		if !inputLines[ln] {
			t.Fatalf("output line was not present in the input: %q", ln)
		}
	}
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

func FuzzPare(f *testing.F) {
	for _, s := range []string{
		"", "a", "a\n", "a\nb\nc\n", "hello\nERROR: boom\nworld\n",
		strings.Repeat("line\n", 100), "no-trailing-newline",
		strings.Repeat("line\n", 50) + "\x1b[31merror\x1b[0m: boom\n" + strings.Repeat("line\n", 50),
	} {
		f.Add([]byte(s), 100, 3, 3, 1)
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
	} {
		f.Add([]byte(s), 100, 3, 3, 2)
	}
	f.Fuzz(fuzzPare(regexp.MustCompile(TestPattern), ExtentBlock))
}
