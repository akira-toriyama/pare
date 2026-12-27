package main

import (
	"fmt"
	"math/rand"
	"strings"
)

// logText is a generated log. isError marks the lines whose loss the comparison
// counts: the error lines, and in a test log the `--- FAIL` lines.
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
	{"`--profile test`, body above `--- FAIL`", "test", testLog(true)},
	{"`--profile test`, body below `--- FAIL`", "test", testLog(false)},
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

// testLog generates the output of a run of 20 to 400 tests of which 1 to 3 fail. The
// body of a failed test has 1 to 150 lines. `go test -v` prints it above the
// `--- FAIL` line, and `go test` without -v prints it below.
func testLog(bodyAbove bool) func(*rand.Rand) logText {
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
					l.add(false, pad(r, fmt.Sprintf("    x_test.go:%d: got ", len(l.lines)+1), between(r, 40, 133)))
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
