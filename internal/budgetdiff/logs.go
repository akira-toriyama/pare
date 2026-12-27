package main

import (
	"fmt"
	"math/rand"
	"strings"
)

// logText is a generated log. isError marks the lines whose loss the comparison
// counts: the error lines, and in a test log the `--- FAIL` lines of the tests and
// of the subtests.
type logText struct {
	lines   []string
	isError []bool
}

func (l *logText) add(isError bool, line string) {
	l.lines = append(l.lines, line)
	l.isError = append(l.isError, isError)
}

func (l *logText) bytes() []byte { return []byte(strings.Join(l.lines, "\n") + "\n") }

// kind is one row of the table. Every log it generates holds at least one line that
// isError marks.
type kind struct {
	name     string
	profile  string // the --profile value the logs are cut with
	generate func(*rand.Rand) logText
}

var kinds = []kind{
	{"lines of 20 to 133 bytes", "", plainLog(50, 600, 8, 3, evenly(20, 133))},
	{"lines of 20 to 133 bytes, long runs of error lines", "", plainLog(50, 600, 2, 200, evenly(20, 133))},
	{"lines of 300 to 500 bytes", "", plainLog(20, 120, 8, 3, evenly(300, 500))},
	{"lines of 20 to 200 bytes, one in six of up to 6,000", "", plainLog(20, 120, 8, 3, func(r *rand.Rand) int {
		if r.Intn(6) == 0 {
			return between(r, 200, 6000)
		}
		return between(r, 20, 200)
	})},
	{"lines of 3,000 to 6,000 bytes", "", plainLog(5, 40, 8, 3, evenly(3000, 6000))},
	{"`--profile test`, body above `--- FAIL`", "test", testLog(true, 0)},
	{"`--profile test`, body below `--- FAIL`", "test", testLog(false, 0)},
	{"`--profile test`, body above `--- FAIL`, one line in five of it matches", "test", testLog(true, 5)},
	{"`--profile test`, a test with 20 to 600 subtests", "test", subtestLog},
}

// plainLog generates logs of minLines to maxLines lines, in which 1 to maxRuns runs of
// 1 to maxRun adjacent lines are error lines. Two runs can overlap.
func plainLog(minLines, maxLines, maxRuns, maxRun int, length func(*rand.Rand) int) func(*rand.Rand) logText {
	return func(r *rand.Rand) logText {
		isError := make([]bool, between(r, minLines, maxLines))
		for range between(r, 1, maxRuns) {
			start := r.Intn(len(isError))
			end := min(start+between(r, 1, maxRun), len(isError))
			for i := start; i < end; i++ {
				isError[i] = true
			}
		}
		var l logText
		for i, e := range isError {
			start := fmt.Sprintf("%05d ", i+1)
			if e {
				start += "error: "
			}
			l.add(e, pad(r, start, length(r)))
		}
		return l
	}
}

// diagnostic is what a logged line holds when it matches the test profile without
// being a `--- FAIL` line: the place of a compiler message.
const diagnostic = "main.go:3:5: "

// testLog generates the output of a run of 20 to 400 tests of which 1 to 3 fail. The
// body of a failed test has 1 to 150 lines. `go test -v` prints it above the
// `--- FAIL` line, and `go test` without -v prints it below. With matchOneIn above 0,
// one line in matchOneIn of such a body holds a diagnostic. That line is not marked:
// it does not name the test that failed.
func testLog(bodyAbove bool, matchOneIn int) func(*rand.Rand) logText {
	return func(r *rand.Rand) logText {
		failed := make([]bool, between(r, 20, 400))
		for range between(r, 1, 3) {
			failed[r.Intn(len(failed))] = true
		}
		var l logText
		for i, f := range failed {
			verdict, body := "PASS", between(r, 0, 2)
			if f {
				verdict, body = "FAIL", between(r, 1, 150)
			}
			addBody := func() {
				for range body {
					said := ""
					if f && matchOneIn > 0 && r.Intn(matchOneIn) == 0 {
						said = diagnostic
					}
					l.add(false, logged(r, &l, said))
				}
			}
			l.add(false, fmt.Sprintf("=== RUN   Test%05d", i+1))
			if bodyAbove {
				addBody()
			}
			l.add(f, fmt.Sprintf("--- %s: Test%05d (0.00s)", verdict, i+1))
			if !bodyAbove {
				addBody()
			}
		}
		l.add(false, "FAIL")
		l.add(false, "FAIL\texample.com/x\t0.500s")
		return l
	}
}

// subtestLog generates the output of `go test -v` for a run of 20 to 400 tests that
// pass, apart from one that has 20 to 600 subtests of which 1 to 3 fail. go test
// prints the verdicts of the subtests below the `--- FAIL` line of their test, and
// indents them. What a failed subtest logged, 1 to 3 lines, is above that line, under
// the `=== RUN` line of the subtest.
func subtestLog(r *rand.Rand) logText {
	tests := between(r, 20, 400)
	parent := r.Intn(tests)
	var l logText
	for i := range tests {
		name := fmt.Sprintf("Test%05d", i+1)
		l.add(false, "=== RUN   "+name)
		if i != parent {
			for range between(r, 0, 2) {
				l.add(false, logged(r, &l, ""))
			}
			l.add(false, "--- PASS: "+name+" (0.00s)")
			continue
		}
		failed := make([]bool, between(r, 20, 600))
		for range between(r, 1, 3) {
			failed[r.Intn(len(failed))] = true
		}
		for j, f := range failed {
			l.add(false, fmt.Sprintf("=== RUN   %s/case_%d", name, j+1))
			if f {
				for range between(r, 1, 3) {
					l.add(false, logged(r, &l, ""))
				}
			}
		}
		l.add(true, "--- FAIL: "+name+" (0.00s)")
		for j, f := range failed {
			verdict := "PASS"
			if f {
				verdict = "FAIL"
			}
			l.add(f, fmt.Sprintf("    --- %s: %s/case_%d (0.00s)", verdict, name, j+1))
		}
	}
	l.add(false, "FAIL")
	l.add(false, "FAIL\texample.com/x\t0.500s")
	return l
}

// logged is a line of 40 to 133 bytes that a test logged, as the next line of l. said
// goes before its text.
func logged(r *rand.Rand, l *logText, said string) string {
	return pad(r, fmt.Sprintf("    x_test.go:%d: %sgot ", len(l.lines)+1, said), between(r, 40, 133))
}

func evenly(lo, hi int) func(*rand.Rand) int {
	return func(r *rand.Rand) int { return between(r, lo, hi) }
}

func between(r *rand.Rand, lo, hi int) int { return lo + r.Intn(hi-lo+1) }

const phrase = "the quick brown fox jumps over the lazy dog "

// filler is longer than the longest line and the longest offset pad takes together.
var filler = strings.Repeat(phrase, 200)

// pad makes start n bytes long with words that no pattern of pare matches.
func pad(r *rand.Rand, start string, n int) string {
	from := r.Intn(len(phrase))
	return start + filler[from:from+n-len(start)]
}
