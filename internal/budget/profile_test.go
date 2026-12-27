package budget

import (
	"fmt"
	"math/rand"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func testMatchers(tb testing.TB) []*regexp.Regexp {
	tb.Helper()
	re, err := regexp.Compile(TestPattern)
	if err != nil {
		tb.Fatalf("TestPattern does not compile: %v", err)
	}
	return []*regexp.Regexp{re}
}

// goTest builds go-test output with passesEachSide passing tests on each side of
// a single failing test whose two-line assertion body is indented under the
// `--- FAIL:` header (the non-verbose `go test` layout).
func goTest(passesEachSide int) string {
	var b strings.Builder
	emit := func(from, to int) {
		for i := from; i <= to; i++ {
			fmt.Fprintf(&b, "=== RUN   TestPass%03d\n--- PASS: TestPass%03d (0.00s)\n", i, i)
		}
	}
	emit(1, passesEachSide)
	b.WriteString("--- FAIL: TestBeta (0.00s)\n")
	b.WriteString("    beta_test.go:42: got 3, want 4\n")
	b.WriteString("        values differ at index 0\n")
	emit(passesEachSide+1, passesEachSide*2)
	b.WriteString("FAIL\texample/pkg\t0.123s\n")
	return b.String()
}

func TestTestPattern_MatchesFailureAnchorsNotPasses(t *testing.T) {
	re := testMatchers(t)[0]
	shouldMatch := []string{
		"--- FAIL: TestFoo (0.00s)",                    // Go test failure header
		"    --- FAIL: TestFoo/sub (0.00s)",            // Go indented subtest
		"FAIL\texample/pkg\t0.123s",                    // Go package summary
		"FAIL",                                         // Go bare summary
		"panic: runtime error: index out of range [3]", // Go panic
		"/p/FooTests.swift:12: error: -[FooTests testBar] : XCTAssertEqual failed", // XCTest
		`✘ Test "bar" recorded an issue at File.swift:12:5: Expectation failed`,    // Swift Testing
		"  ● Suite › renders",                       // jest failure header
		"   ✕ adds numbers (3 ms)",                  // jest fail mark
		" × math > adds (2ms)",                      // vitest fail mark
		"FAILED tests/test_foo.py::test_bar - boom", // pytest summary
		"E       assert 1 == 2",                     // pytest error detail
		"./calc.go:5:2: undefined: foo",             // Go build diagnostic
	}
	for _, s := range shouldMatch {
		if !re.MatchString(s) {
			t.Errorf("TestPattern should match %q", s)
		}
	}
	shouldNotMatch := []string{
		"--- PASS: TestFoo (0.00s)",
		"ok  \texample/pkg\t0.456s",
		"PASS",
		"=== RUN   TestFoo",
		"Test Case '-[FooTests testBar]' passed (0.001 seconds).",
		"12 passed, 0 failed",
		"2024-01-02 15:04:05 info: starting server", // timestamp, not a diagnostic
		"E = mc squared is not an error line",       // 'E' + single space only
	}
	for _, s := range shouldNotMatch {
		if re.MatchString(s) {
			t.Errorf("TestPattern should NOT match %q", s)
		}
	}
}

func TestPare_BlockExtentKeepsIndentedBodyBelowAnchor(t *testing.T) {
	in := []byte(goTest(40))
	res := Pare(in, Options{
		BudgetBytes: 500, Head: 3, Tail: 3, Context: 0,
		Matchers: testMatchers(t), Extent: ExtentBlock,
	})
	out := string(res.Output)
	for _, want := range []string{
		"--- FAIL: TestBeta (0.00s)",
		"beta_test.go:42: got 3, want 4",
		"values differ at index 0", // the deepest indented line — only block extent keeps it
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("block body line dropped: %q\n%s", want, out)
		}
	}
	if strings.Contains(out, "TestPass020") {
		t.Fatalf("a passing test in the middle should have been omitted:\n%s", out)
	}
	if len(res.Output) > 500 {
		t.Fatalf("over budget: %d", len(res.Output))
	}
}

// The control for the block test above it: if ExtentLine kept the body too, that
// test would pass without ExtentBlock doing anything.
func TestPare_ExtentLineDropsIndentedBody(t *testing.T) {
	in := []byte(goTest(40))
	res := Pare(in, Options{
		BudgetBytes: 500, Head: 3, Tail: 3, Context: 0,
		Matchers: testMatchers(t), Extent: ExtentLine,
	})
	out := string(res.Output)
	if !strings.Contains(out, "--- FAIL: TestBeta (0.00s)") {
		t.Fatalf("anchor line should still be kept:\n%s", out)
	}
	if strings.Contains(out, "values differ at index 0") {
		t.Fatalf("ExtentLine+context0 must NOT keep the indented body (that is block extent's job):\n%s", out)
	}
}

func TestPare_BlockExtentKeepsIndentedBodyAboveAnchor(t *testing.T) {
	// go test -v interleaving: the assertion detail is printed BEFORE the
	// `--- FAIL:` header, so block extent must reach upward too.
	var b strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&b, "=== RUN   TestPass%03d\n--- PASS: TestPass%03d (0.00s)\n", i, i)
	}
	b.WriteString("=== RUN   TestBeta\n")
	b.WriteString("    beta_test.go:42: got 3, want 4\n") // detail ABOVE the header
	b.WriteString("--- FAIL: TestBeta (0.00s)\n")
	for i := 41; i <= 80; i++ {
		fmt.Fprintf(&b, "=== RUN   TestPass%03d\n--- PASS: TestPass%03d (0.00s)\n", i, i)
	}
	b.WriteString("FAIL\texample/pkg\t0.123s\n")

	res := Pare([]byte(b.String()), Options{
		BudgetBytes: 500, Head: 3, Tail: 3, Context: 0,
		Matchers: testMatchers(t), Extent: ExtentBlock,
	})
	out := string(res.Output)
	if !strings.Contains(out, "beta_test.go:42: got 3, want 4") {
		t.Fatalf("detail above the anchor should be kept by upward block extent:\n%s", out)
	}
}

// testProfile is the options of `pare --profile test`.
func testProfile(tb testing.TB) Options {
	tb.Helper()
	opts := Defaults()
	opts.Matchers, opts.Extent = testMatchers(tb), ExtentBlock
	return opts
}

// testRun is the output of a test run in which before tests pass, TestX fails and
// after tests pass. TestX logs body lines. `go test -v` prints them above its
// `--- FAIL` line, which bodyAbove selects, and `go test` prints them below. under
// is the lines right below the `--- FAIL` line, where `go test -v` prints the
// verdicts of the subtests.
func testRun(before, body, after int, bodyAbove bool, under ...string) []byte {
	var b strings.Builder
	passes := func(name string, count int) {
		for i := 1; i <= count; i++ {
			fmt.Fprintf(&b, "=== RUN   Test%s%d\n--- PASS: Test%s%d (0.00s)\nok line %d\n", name, i, name, i, i)
		}
	}
	logged := func() {
		for i := 1; i <= body; i++ {
			fmt.Fprintf(&b, "    x_test.go:%d: got something unexpected in line %d\n", i, i)
		}
	}
	passes("P", before)
	b.WriteString("=== RUN   TestX\n")
	if bodyAbove {
		logged()
	}
	b.WriteString("--- FAIL: TestX (0.01s)\n")
	for _, ln := range under {
		b.WriteString(ln + "\n")
	}
	if !bodyAbove {
		logged()
	}
	passes("Q", after)
	b.WriteString("FAIL\nFAIL\texample.com/x\t0.5s\n")
	return []byte(b.String())
}

// matching puts a `file:line:col:` diagnostic, which TestPattern matches, in the nth
// line that TestX logs in a log of testRun.
func matching(in []byte, nth int) []byte {
	logged := fmt.Sprintf("x_test.go:%d: ", nth)
	return []byte(strings.Replace(string(in), logged, logged+"main.go:3:5: ", 1))
}

// keptAt tells for each line of lines whether out holds it. The count in each marker
// gives the place of the lines after it, so the log can hold equal lines. No line of
// the log is long enough to be cut.
func keptAt(t *testing.T, lines []string, out []byte) []bool {
	t.Helper()
	kept := make([]bool, len(lines))
	i := 0
	for _, ln := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		if lineMarkerRe.MatchString(ln) {
			k, err := strconv.Atoi(strings.Fields(ln)[1])
			if err != nil {
				t.Fatalf("marker without a count: %q", ln)
			}
			i += k
			continue
		}
		if i >= len(lines) || lines[i] != ln {
			t.Fatalf("line %d of the log is not where the markers put it: %q", i+1, ln)
		}
		kept[i] = true
		i++
	}
	if i != len(lines) {
		t.Fatalf("the output and its markers stand for %d lines, and the log has %d", i, len(lines))
	}
	return kept
}

// keptSpans is the plan that out is the rendering of: the runs of lines that keptAt
// finds in it.
func keptSpans(t *testing.T, lines []string, out []byte) []span {
	t.Helper()
	var spans []span
	for i, k := range keptAt(t, lines, out) {
		if k {
			spans = append(spans, span{i, i + 1})
		}
	}
	return mergeSpans(spans)
}

// keptNumbers names the lines of in that are in out, as ranges of their numbers from
// 1: "1-15 767-902 1490-1504".
func keptNumbers(t *testing.T, in, out []byte) string {
	t.Helper()
	lines, _ := splitLines(in)
	var nums []int
	for _, sp := range keptSpans(t, lines, out) {
		nums = append(nums, through(sp.start+1, sp.end)...)
	}
	return ranges(nums)
}

func TestPare_HoldsALongBlockFromItsHeader(t *testing.T) {
	// In each log, the failed test logs more lines than fit beside the floor, so its
	// block is not held whole. `go test -v` prints these lines above the `--- FAIL`
	// line. They are taken off the block, and head and tail give up lines only for
	// what starts with that line. Of the lines taken off, the last ones fill the room
	// that is left. In the first four logs, TestX runs after 200 tests of 3 lines
	// each, so line 601 is its `=== RUN` line.
	subtests := make([]string, 400)
	for i := range subtests {
		subtests[i] = fmt.Sprintf("    --- FAIL: TestX/%d (0.00s)", i+1)
	}
	for name, tc := range map[string]struct {
		in   []byte
		want string
	}{
		// Lines 602 to 901 are logged, and line 902 is the `--- FAIL` line.
		"300 lines above the header": {testRun(200, 300, 200, true), "1-15 767-902 1490-1504"},
		// For comparison, `go test` without -v: line 602 is the `--- FAIL` line, the
		// block starts with it, and it is split as a run of error lines is.
		"300 lines below the header": {testRun(200, 300, 200, false), "1-15 602-741 1490-1504"},
		// The verdicts of two subtests are below the header. What starts with the
		// header fits beside the floor, so it is held whole.
		"subtests below the header": {
			testRun(200, 300, 200, true, subtests[:2]...), "1-15 768-904 1492-1506",
		},
		// What starts with the header is too long as well: 401 lines. It is split,
		// and then none of the lines above it is kept.
		"more subtests than fit": {testRun(200, 300, 200, true, subtests...), "1-15 902-1142 1890-1904"},
		// The head shows the first lines that TestX logged. They are not held: they
		// are far from the header, which is line 302.
		"the head shows the first lines of the block": {testRun(0, 300, 200, true), "1-15 176-302 890-904"},
		// The tail shows the header, which is line 902 of 904. Head and tail give up
		// no line, and the lines above the tail fill the room.
		"the tail shows the header": {testRun(200, 300, 0, true), "1-15 762-904"},
		// Line 621, which TestX logged, matches too. The header is the `--- FAIL` line
		// all the same, and line 621 is taken off with the lines around it.
		"a logged line matches too": {matching(testRun(200, 300, 200, true), 20), "1-15 767-902 1490-1504"},
		// The block starts with a line that matches: line 602.
		"the first logged line matches too": {matching(testRun(200, 300, 200, true), 1), "1-15 767-902 1490-1504"},
		// The head shows the logged line that matches, which is line 6.
		"the head shows a logged line that matches": {matching(testRun(0, 300, 200, true), 5), "1-15 176-302 890-904"},
	} {
		opts := testProfile(t)
		res := Pare(tc.in, opts)
		if got := keptNumbers(t, tc.in, res.Output); got != tc.want {
			t.Errorf("%s: kept the lines %s, want %s", name, got, tc.want)
		}
		assertInvariants(t, tc.in, opts, res)
	}
}

func TestPare_KeepsEveryLineAboveTheHeaderIfTheBlockFitsBelowTheHead(t *testing.T) {
	// TestX logs 10 lines, and its block starts right below a head of 4 lines. With
	// the floor of 3 lines, a marker stands for the one line between them, and the
	// marker is longer than that line. The budget is the size of the output with the
	// head of 4 lines and the whole block, so the block does not fit beside the floor.
	// The lines above its `--- FAIL` line are taken off, and all of them are kept
	// after all. The block of TestY is there so that the blocks do not all fit.
	var b strings.Builder
	b.WriteString("=== RUN   TestA\n--- PASS: TestA (0.00s)\nok line\n")
	failing := func(name string, body int) {
		fmt.Fprintf(&b, "=== RUN   Test%s\n", name)
		for i := 1; i <= body; i++ {
			fmt.Fprintf(&b, "    %s_test.go:%d: got %d\n", name, i, i)
		}
		fmt.Fprintf(&b, "--- FAIL: Test%s (0.00s)\n", name)
	}
	passing := func(name string) {
		for i := 1; i <= 50; i++ {
			fmt.Fprintf(&b, "=== RUN   Test%s%d\n--- PASS: Test%s%d (0.00s)\n", name, i, name, i)
		}
	}
	failing("X", 10)
	passing("P")
	failing("Y", 40)
	passing("Q")
	b.WriteString("FAIL\nFAIL\texample.com/x\t0.5s\n")
	in := []byte(b.String())

	lines, trailingNL := splitLines(in)
	n := len(lines)
	lay := newLayout(lines, trailingNL, "")
	block := []span{{4, 15}}
	opts := testProfile(t)
	opts.Head, opts.Tail = 4, 3
	opts.BudgetBytes = lay.size(combine(baseSpans(4, 3, n), block))
	if lay.size(combine(baseSpans(3, 3, n), block)) <= opts.BudgetBytes {
		t.Fatal("the block fits beside the floor: the log no longer reaches the rule")
	}
	res := Pare(in, opts)
	if got := keptNumbers(t, in, res.Output); got != "1-15 257-259" {
		t.Fatalf("kept the lines %s, want 1-15 257-259", got)
	}
	assertInvariants(t, in, opts, res)
}

// randomTestRun is the output of a run of 5 to maxTests tests, of which 1 to 3 fail. A
// failed test logs 1 to maxBody lines, and a test that passes logs up to 2. bodyAbove
// puts these lines above the verdict of the test, as `go test -v` does, and not below
// it. One failed test in four has the verdicts of 1 to 3 subtests right below its
// own. With diagnostics, one logged line in five of a failed test holds a
// `file:line:col:` diagnostic, which TestPattern matches. No line is long enough to
// be cut.
func randomTestRun(r *rand.Rand, maxTests, maxBody int, bodyAbove, diagnostics bool) []byte {
	failed := make([]bool, 5+r.Intn(maxTests-4))
	for range 1 + r.Intn(3) {
		failed[r.Intn(len(failed))] = true
	}
	var b strings.Builder
	line := 0
	for i, f := range failed {
		verdict, body, subtests := "PASS", r.Intn(3), 0
		if f {
			verdict, body = "FAIL", 1+r.Intn(maxBody)
			if r.Intn(4) == 0 {
				subtests = 1 + r.Intn(3)
			}
		}
		logged := func() {
			for range body {
				line++
				said := ""
				if f && diagnostics && line%5 == 0 {
					said = "main.go:3:5: "
				}
				fmt.Fprintf(&b, "    x_test.go:%d: %sgot %s\n", line, said, strings.Repeat("y", r.Intn(60)))
			}
		}
		fmt.Fprintf(&b, "=== RUN   Test%04d\n", i+1)
		if bodyAbove {
			logged()
		}
		fmt.Fprintf(&b, "--- %s: Test%04d (0.00s)\n", verdict, i+1)
		for j := range subtests {
			fmt.Fprintf(&b, "    --- FAIL: Test%04d/%d (0.00s)\n", i+1, j+1)
		}
		if !bodyAbove {
			logged()
		}
	}
	b.WriteString("FAIL\nFAIL\texample.com/x\t0.500s\n")
	return []byte(b.String())
}

func TestPare_TestProfileKeepsAFailLineOfEveryRun(t *testing.T) {
	// What the reader of a test log needs first is the name of a test that failed.
	// Over random runs in which a failed test logs up to 150 lines, cut with the
	// flags of `pare --profile test`: every output has the `--- FAIL` line of a test,
	// wherever the runner prints the logged lines, and also when some of the lines
	// logged above the `--- FAIL` line match.
	for _, form := range []struct{ bodyAbove, diagnostics bool }{{true, false}, {true, true}, {false, false}} {
		r := rand.New(rand.NewSource(10))
		cut := 0
		for range 60 {
			in := randomTestRun(r, 120, 150, form.bodyAbove, form.diagnostics)
			opts := testProfile(t)
			res := Pare(in, opts)
			assertInvariants(t, in, opts, res)
			if !res.Truncated {
				continue
			}
			cut++
			if !strings.Contains("\n"+string(res.Output), "\n--- FAIL: ") {
				t.Fatalf("no `--- FAIL` line is kept (%+v):\n%s", form, res.Output)
			}
		}
		if cut < 40 {
			t.Fatalf("only %d logs were cut (%+v): the generator no longer reaches the rule", cut, form)
		}
	}
}

func TestPare_KeepsTheFirstBlockFromItsHeaderIfThatFitsBesideTheFloor(t *testing.T) {
	// The rule for a block that starts above its header, over random test runs as
	// `go test -v` prints them: take head and tail at the first size that fits the
	// budget alone, and the first error block they do not show whole. Its header is
	// the last matched line whose core starts where the block starts. When that block
	// is too long for the room beside the floor, and its first line that the head does
	// not show is above its header, the block from the header on is in the output,
	// with the blocks before it, whenever these fit beside the floor. Of the lines
	// above the header, the output has the last ones and no earlier one, and it has no
	// room for one more of them. In every other run, some of the logged lines match.
	// The matcher is the three anchors of TestPattern that these runs have: matching
	// with the whole pattern takes most of the time of this test.
	r := rand.New(rand.NewSource(9))
	re := regexp.MustCompile(`^\s*--- FAIL:|^FAIL\b|\.\w+:\d+:\d+:`)
	checked, filled, matchedAbove := 0, 0, 0
	for iter := 0; iter < 800; iter++ {
		in := randomTestRun(r, 60, 40, true, iter%2 == 1)
		opts := Options{
			BudgetBytes: 200 + r.Intn(3000), Head: r.Intn(20), Tail: r.Intn(20), Context: r.Intn(3),
			Matchers: []*regexp.Regexp{re}, Extent: ExtentBlock,
		}
		res := Pare(in, opts)
		if len(in) <= opts.BudgetBytes {
			continue
		}
		assertInvariants(t, in, opts, res)

		lines, trailingNL := splitLines(in)
		n := len(lines)
		lay := newLayout(lines, trailingNL, "")
		var idx []int
		for i, ln := range lines {
			if re.MatchString(ln) {
				idx = append(idx, i)
			}
		}
		cores := coreSpans(lines, idx, ExtentBlock)
		blocks := expandBlocks(cores, 0, n)
		h, tl, ok := firstFit(lay, n, opts)
		first := slices.IndexFunc(blocks, func(blk span) bool { return blk.end > h && blk.start < n-tl })
		if !ok || first < 0 {
			continue
		}
		floor := baseSpans(min(opts.Head, FloorLines), min(opts.Tail, FloorLines), n)
		blk := blocks[first]
		header, above := blk.start, max(blk.start, h)
		for i, c := range cores {
			if c.start == blk.start {
				header = idx[i]
			}
		}
		held := combine(blocks[:first], []span{{header, blk.end}})
		if header <= above || lay.size(combine(floor, blocks[:first+1])) <= opts.BudgetBytes || lay.size(combine(floor, held)) > opts.BudgetBytes {
			continue
		}
		checked++
		if at, _ := slices.BinarySearch(idx, blk.start); idx[at] < header {
			matchedAbove++
		}
		plan := keptSpans(t, lines, res.Output)
		fail := func(format string, args ...any) {
			t.Helper()
			t.Fatalf(format+" (budget %d, head %d, tail %d):\n%s", append(args, opts.BudgetBytes, opts.Head, opts.Tail, res.Output)...)
		}
		for _, sp := range held {
			for i := sp.start; i < sp.end; i++ {
				if !covers(plan, i) {
					fail("line %d of %v fits beside the floor and is not kept", i, held)
				}
			}
		}
		// last is the last of the lines above the header that is not kept.
		last := header - 1
		for last >= above && covers(plan, last) {
			last--
		}
		for i := above; i < last; i++ {
			if covers(plan, i) {
				fail("line %d above the header %d is kept without line %d", i, header, last)
			}
		}
		if last < above {
			continue
		}
		if last < header-1 {
			filled++
		}
		if lay.size(combine(plan, []span{{last, last + 1}})) <= opts.BudgetBytes {
			fail("line %d above the header %d is not kept, and the budget has room for it", last, header)
		}
	}
	if checked < 200 || filled < 100 || matchedAbove < 50 {
		t.Fatalf("%d logs had a block to check, %d of them kept lines above the header, and in %d a line above the header matched: the generator no longer reaches the rule", checked, filled, matchedAbove)
	}
}

// subtestRun is the output of `go test -v` for a run in which 200 tests pass, TestX
// fails and 200 more tests pass. TestX has the given number of subtests, and failed
// names the ones that fail, by their number from 1. A failed subtest logs one line,
// which go test prints under its `=== RUN` line. The verdicts of the subtests are
// below the `--- FAIL` line of TestX, indented.
func subtestRun(subtests int, failed ...int) []byte {
	var b strings.Builder
	passes := func(name string) {
		for i := 1; i <= 200; i++ {
			fmt.Fprintf(&b, "=== RUN   Test%s%d\n--- PASS: Test%s%d (0.00s)\n", name, i, name, i)
		}
	}
	passes("P")
	b.WriteString("=== RUN   TestX\n")
	for i := 1; i <= subtests; i++ {
		fmt.Fprintf(&b, "=== RUN   TestX/case_%d\n", i)
		if slices.Contains(failed, i) {
			b.WriteString("    x_test.go:9: got 1, want 2\n")
		}
	}
	b.WriteString("--- FAIL: TestX (0.01s)\n")
	for i := 1; i <= subtests; i++ {
		verdict := "PASS"
		if slices.Contains(failed, i) {
			verdict = "FAIL"
		}
		fmt.Fprintf(&b, "    --- %s: TestX/case_%d (0.00s)\n", verdict, i)
	}
	passes("Q")
	b.WriteString("FAIL\nFAIL\texample.com/x\t0.5s\n")
	return []byte(b.String())
}

// every is the multiples of k up to n.
func every(k, n int) []int {
	var nums []int
	for i := k; i <= n; i += k {
		nums = append(nums, i)
	}
	return nums
}

func TestPare_KeepsTheMatchedLinesOfASplitBlock(t *testing.T) {
	// In each log, TestX has 400 subtests, and the block of its `--- FAIL` line holds
	// their 400 verdicts, which is more than fits. The block is split, and of its
	// lines after the `--- FAIL` line of TestX, the verdicts of the failed subtests
	// come first: they match too. The verdicts from the first on fill the room that
	// is left. A verdict has 36 bytes, and with the default budget a line can have
	// 1024.
	for name, tc := range map[string]struct {
		in   []byte
		want string
	}{
		// Line 803 is the `--- FAIL` line of TestX, and line 1053 that of its
		// subtest 250.
		"one failed subtest": {subtestRun(400, 250), "1-15 803-1006 1053 1591-1605"},
		// A log has one line more for each failed subtest after the first: the line
		// that the subtest logged. 28 verdicts are between those of the subtests 250
		// and 279. They have 1008 bytes, so they are kept with the two.
		"two failed subtests with 1008 bytes between them": {subtestRun(400, 250, 279), "1-15 804-978 1054-1083 1592-1606"},
		// 29 verdicts have 1044 bytes, and a marker stands for them.
		"two failed subtests with 1044 bytes between them": {subtestRun(400, 250, 280), "1-15 804-1005 1054 1084 1592-1606"},
		// The verdict of subtest 3 is kept with the 2 verdicts above it, so it uses
		// none of the room for a marker.
		"a failed subtest next to the header": {subtestRun(400, 3, 250), "1-15 804-1007 1054 1592-1606"},
		// The verdicts of the 13 failed subtests are 29 lines apart. The first 6 are
		// among the verdicts from the first on, and the other 7 have a marker each.
		"a failed subtest in every 30": {
			subtestRun(400, every(30, 400)...), "1-15 815-1007 1025 1055 1085 1115 1145 1175 1205 1603-1617",
		},
		// The verdicts of the 66 failed subtests are 5 lines apart, so all of them are
		// one run with the lines between them. The run is cut where the room ends,
		// and the verdicts of 32 failed subtests are not kept.
		"a failed subtest in every 6": {subtestRun(400, every(6, 400)...), "1-15 868-1072 1656-1670"},
		// The line that subtest 400 logged is line 802, right above the `--- FAIL`
		// line of TestX. It is taken off the block and not kept.
		"the last subtest fails": {subtestRun(400, 400), "1-15 803-1006 1203 1591-1605"},
	} {
		opts := testProfile(t)
		res := Pare(tc.in, opts)
		if got := keptNumbers(t, tc.in, res.Output); got != tc.want {
			t.Errorf("%s: kept the lines %s, want %s", name, got, tc.want)
		}
		assertInvariants(t, tc.in, opts, res)
	}
}

func TestPare_KeepsNearMatchedLinesOfASplitBlockWithTheLinesBetweenThem(t *testing.T) {
	// TestX logs 300 lines of 51 to 68 bytes below its `--- FAIL` line, which is line
	// 602, and its block is split. In each log some of the logged lines match too.
	// With the default budget a line can have 1024 bytes. Where the lines between
	// two matched lines have no more than that, they are kept with the two, and no
	// marker comes between them: the output holds the block from its first line on,
	// as it does when no logged line matches.
	everyNth := func(k int) []byte {
		in := testRun(200, 300, 200, false)
		for _, nth := range every(k, 300) {
			in = matching(in, nth)
		}
		return in
	}
	for name, tc := range map[string]struct {
		in   []byte
		want string
	}{
		"no logged line matches":          {testRun(200, 300, 200, false), "1-15 602-741 1490-1504"},
		"every fifth logged line matches": {everyNth(5), "1-15 602-735 1490-1504"},
		"every sixth logged line matches": {everyNth(6), "1-15 602-736 1490-1504"},
		// The 24 lines between two matched lines have 1,272 bytes or more, so a
		// marker stands for them. The matched lines are line 627 and every 25th
		// after it.
		"every 25th logged line matches": {everyNth(25), "1-15 602-728 752 777 802 827 852 877 902 1490-1504"},
	} {
		opts := testProfile(t)
		res := Pare(tc.in, opts)
		if got := keptNumbers(t, tc.in, res.Output); got != tc.want {
			t.Errorf("%s: kept the lines %s, want %s", name, got, tc.want)
		}
		assertInvariants(t, tc.in, opts, res)
	}
}

// failedRun is the output of `go test ./...` in which 20 packages pass, one has the
// given number of tests, all of which fail, and 20 more packages pass. Each failed
// test logs body lines of 51 or 53 bytes, which go test prints below its `--- FAIL`
// line. Without -v it prints nothing for a test that passes, so the blocks of the
// failed tests touch and are one block.
func failedRun(tests, body int) []byte {
	var b strings.Builder
	passes := func(name string) {
		for i := 1; i <= 20; i++ {
			fmt.Fprintf(&b, "ok  \texample.com/%s%d\t0.1s\n", name, i)
		}
	}
	passes("p")
	for i := 1; i <= tests; i++ {
		fmt.Fprintf(&b, "--- FAIL: Test%03d (0.00s)\n", i)
		for j := 1; j <= body; j++ {
			fmt.Fprintf(&b, "    x_test.go:%d: got something unexpected in line %d\n", j, j)
		}
	}
	b.WriteString("FAIL\nFAIL\texample.com/x\t0.5s\n")
	passes("q")
	return []byte(b.String())
}

func TestPare_KeepsHalfTheRoomOfASplitBlockForItsFirstLines(t *testing.T) {
	// In each log, the block that is split has matched lines far from each other, and
	// each of them is kept with a marker after it. The lines of the block from its
	// first on get half of the room before any matched line further down, so the
	// output says what the first failure was, and not only which tests failed.
	for name, tc := range map[string]struct {
		in   []byte
		want string
	}{
		// A test has 26 lines, and line 21 is the `--- FAIL` line of the first one.
		// What a test logged has 1,307 bytes, so no two `--- FAIL` lines are near
		// each other, and there are more of them than fit. Half of the room holds
		// the first two tests and 18 lines of the third. The rest holds the
		// `--- FAIL` lines of the tests 4 to 72.
		"300 failed tests": {
			failedRun(300, 25),
			"1-15 21-91 99 125 151 177 203 229 255 281 307 333 359 385 411 437 463 489 515 541 567 593 619 645 671 697 723 " +
				"749 775 801 827 853 879 905 931 957 983 1009 1035 1061 1087 1113 1139 1165 1191 1217 1243 1269 1295 1321 " +
				"1347 1373 1399 1425 1451 1477 1503 1529 1555 1581 1607 1633 1659 1685 1711 1737 1763 1789 1815 1841 1867 " +
				"7828-7842",
		},
		// All 30 `--- FAIL` lines fit in less than half of the room. The lines from
		// the first on get what they leave: the first four tests and 10 lines of the
		// fifth. Lines 801 and 802 are the two `FAIL` lines of the package, which
		// touch the block and match.
		"30 failed tests": {
			failedRun(30, 25),
			"1-15 21-135 151 177 203 229 255 281 307 333 359 385 411 437 463 489 515 541 567 593 619 645 671 697 723 749 " +
				"775 801-802 808-822",
		},
		// Line 828 is the `--- FAIL` line of TestX. The verdicts of its failed
		// subtests 6 to 150 are one run with it, which has more than half of the
		// room. The matched lines get all the room that the first half leaves, so
		// the run is kept, and so is the verdict of subtest 390, which is line 1218.
		"a run of near matched lines and one far below it": {
			subtestRun(400, append(every(6, 150), 390)...), "1-15 828-1031 1218 1616-1630",
		},
	} {
		opts := testProfile(t)
		res := Pare(tc.in, opts)
		if got := keptNumbers(t, tc.in, res.Output); got != tc.want {
			t.Errorf("%s: kept the lines %s, want %s", name, got, tc.want)
		}
		assertInvariants(t, tc.in, opts, res)
	}
}

// randomSubtestRun is the output of `go test -v` for a run of 5 to 40 tests that pass,
// apart from one with 10 to 300 subtests. A subtest fails with the probability
// 1/oneIn, and at least one fails. A test that passes logs up to 2 lines, and a
// subtest logs none. The verdicts of the subtests are below the `--- FAIL` line of
// their test, indented, and have 28 to 68 bytes. No line is long enough to be cut.
func randomSubtestRun(r *rand.Rand, oneIn int) []byte {
	tests := 5 + r.Intn(36)
	parent := r.Intn(tests)
	var b strings.Builder
	for i := range tests {
		fmt.Fprintf(&b, "=== RUN   Test%04d\n", i+1)
		if i != parent {
			for range r.Intn(3) {
				fmt.Fprintf(&b, "    x_test.go:%d: got %s\n", i+1, strings.Repeat("y", r.Intn(60)))
			}
			fmt.Fprintf(&b, "--- PASS: Test%04d (0.00s)\n", i+1)
			continue
		}
		verdicts := make([]string, 10+r.Intn(291))
		failed := r.Intn(len(verdicts))
		for j := range verdicts {
			name := fmt.Sprintf("Test%04d/%03d%s", i+1, j+1, strings.Repeat("y", r.Intn(41)))
			fmt.Fprintf(&b, "=== RUN   %s\n", name)
			verdict := "PASS"
			if j == failed || r.Intn(oneIn) == 0 {
				verdict = "FAIL"
			}
			verdicts[j] = fmt.Sprintf("    --- %s: %s (0.00s)\n", verdict, name)
		}
		fmt.Fprintf(&b, "--- FAIL: Test%04d (0.00s)\n%s", i+1, strings.Join(verdicts, ""))
	}
	b.WriteString("FAIL\nFAIL\texample.com/x\t0.500s\n")
	return []byte(b.String())
}

func TestPare_KeepsTheMatchedLinesOfASplitBlockBeforeItsOtherLines(t *testing.T) {
	// The rule for the rest of a block that is split, over random test runs as
	// `go test -v` prints them, in which one test has subtests: take head and tail at
	// the first size that fits the budget alone, and the first error block they do
	// not show whole. That is the block of the test with subtests, which starts with
	// its `--- FAIL` line and holds the verdicts of the subtests. When it is too long
	// for the room beside the floor and is split, its lines after the lead are kept in
	// this order. First its lines from the first on, as long as the output is no
	// larger than the middle between its size without any of these lines and the
	// budget. Then the runs: the matched lines, and the lines between two of them
	// when those are no longer than one line may be. A line of a run is kept only
	// with the lines of the runs before it, and the output without the other lines
	// that follow those of the first step has no room for the first line of a run
	// that is not kept. Then the other lines: one is kept only with every line of the
	// rest before it, and the output has no room for the first line that is not kept.
	// The lines are looked at up to the tail of the first fit.
	r := rand.New(rand.NewSource(12))
	re := regexp.MustCompile(`^\s*--- FAIL:|^FAIL\b`)
	checked, apart, lost, halved, reached := 0, 0, 0, 0, 0
	for iter := 0; iter < 1000; iter++ {
		in := randomSubtestRun(r, []int{3, 12, 50}[iter%3])
		opts := Options{
			BudgetBytes: 300 + r.Intn(4000), Head: r.Intn(20), Tail: r.Intn(20), Context: r.Intn(3),
			Matchers: []*regexp.Regexp{re}, Extent: ExtentBlock,
		}
		res := Pare(in, opts)
		if len(in) <= opts.BudgetBytes {
			continue
		}
		assertInvariants(t, in, opts, res)

		lines, trailingNL := splitLines(in)
		n := len(lines)
		lay := newLayout(lines, trailingNL, "")
		var idx []int
		for i, ln := range lines {
			if re.MatchString(ln) {
				idx = append(idx, i)
			}
		}
		blocks := expandBlocks(coreSpans(lines, idx, ExtentBlock), 0, n)
		h, tl, ok := firstFit(lay, n, opts)
		first := slices.IndexFunc(blocks, func(blk span) bool { return blk.end > h && blk.start < n-tl })
		if !ok || first < 0 {
			continue
		}
		floor := baseSpans(min(opts.Head, FloorLines), min(opts.Tail, FloorLines), n)
		blk := blocks[first]
		lead := span{blk.start, max(blk.start, h) + 1}
		if lay.size(combine(floor, blocks[:first+1])) <= opts.BudgetBytes || lay.size(combine(floor, blocks[:first], []span{lead})) > opts.BudgetBytes {
			continue
		}
		checked++
		limit := min(blk.end, n-tl)
		runs := lay.matchedRuns(idx, lead.start, limit, lineLimit(opts.BudgetBytes, ""))
		kept := keptAt(t, lines, res.Output)
		fail := func(format string, args ...any) {
			t.Helper()
			t.Fatalf(format+" (budget %d, head %d, tail %d, block %v, runs %v):\n%s",
				append(args, opts.BudgetBytes, opts.Head, opts.Tail, blk, runs, res.Output)...)
		}
		// run and other are the first line of a run, and the first line of the rest,
		// that is not kept.
		run, other, isApart, isReached := -1, -1, false, false
		for i := lead.end; i < limit; i++ {
			inRun := covers(runs, i)
			switch {
			case !kept[i] && inRun && run < 0:
				run = i
			case kept[i] && inRun && run >= 0:
				fail("line %d of a run is kept without line %d of one", i, run)
			case kept[i] && !inRun && other >= 0:
				fail("line %d is kept without line %d before it", i, other)
			}
			if !kept[i] && other < 0 {
				other = i
			}
			isApart = isApart || (kept[i] && !kept[i-1])
			isReached = isReached || (kept[i] && inRun && other < 0 && !covers(runs, i-1) && i > lead.end)
		}
		if isApart {
			apart++
		}
		if isReached {
			reached++
		}
		if other < 0 {
			continue
		}
		plan := keptSpans(t, lines, res.Output)
		if lay.size(combine(plan, []span{{other, other + 1}})) <= opts.BudgetBytes {
			fail("line %d is not kept, and the budget has room for it", other)
		}
		if run < 0 {
			continue
		}
		// A line of a run is not kept, so no line of the rest touches the tail. The
		// lines that the output keeps at its end are then the tail, and the rest
		// ends where the block ends or the tail starts. outside is the output without
		// the lines of the rest, and halfEnd is where the lines of the first step end.
		tail := n
		for tail > 0 && kept[tail-1] {
			tail--
		}
		end := min(blk.end, tail)
		var outside []span
		for _, sp := range plan {
			for i := sp.start; i < sp.end; i++ {
				if i < lead.end || i >= end {
					outside = append(outside, span{i, i + 1})
				}
			}
		}
		half := (lay.size(combine(outside)) + opts.BudgetBytes) / 2
		halfEnd := lead.end
		for halfEnd+1 < end && lay.size(combine(outside, []span{{lead.start, halfEnd + 1}})) <= half {
			halfEnd++
		}
		if other < halfEnd {
			fail("line %d is not kept, and the half of the room for the first lines of the rest holds the lines up to %d", other, halfEnd)
		}
		if run <= other {
			continue
		}
		lost++
		// matched is the output without the other lines that follow those of the
		// first step, and all is the output without any other line of the rest.
		var matched, all []span
		for _, sp := range plan {
			for i := sp.start; i < sp.end; i++ {
				if i < lead.end || i >= other || covers(runs, i) {
					all = append(all, span{i, i + 1})
				}
				if i < halfEnd || i >= other || covers(runs, i) {
					matched = append(matched, span{i, i + 1})
				}
			}
		}
		if lay.size(combine(matched, []span{{run, run + 1}})) <= opts.BudgetBytes {
			fail("line %d of a run is not kept, and without the other lines after line %d the budget has room for it", run, halfEnd)
		}
		if lay.size(combine(all, []span{{run, run + 1}})) <= opts.BudgetBytes {
			halved++
		}
	}
	if checked < 300 || apart < 200 || lost < 100 || halved < 100 || reached < 50 {
		t.Fatalf("%d logs had a block to split, %d of them kept a run after a marker, %d lost a line of a run with room for other lines, %d of those to the half of the room for the first lines, and in %d the other lines reached a run: the generator no longer reaches the rule",
			checked, apart, lost, halved, reached)
	}
}

func TestPare_TestProfileKeepsColoredFailures(t *testing.T) {
	const (
		header = "\x1b[31m--- FAIL: TestBeta (0.00s)\x1b[0m"
		body   = "\x1b[31m    beta_test.go:42: got 3, want 4\x1b[0m" // color before the indent
		deeper = "        \x1b[2mvalues differ at index 0\x1b[0m"
		after  = "\x1b[32m--- PASS: TestGamma (0.00s)\x1b[0m"
		pkg    = "\x1b[31mFAIL\x1b[0m\texample/pkg\t0.123s"
	)
	in := buried(strings.Join([]string{header, body, deeper, after, "ok", pkg}, "\n"))
	opts := Options{BudgetBytes: 1000, Head: 3, Tail: 3, Matchers: testMatchers(t), Extent: ExtentBlock}
	res := Pare(in, opts)
	for _, want := range []string{header, body, deeper, pkg} {
		if !hasLine(res.Output, want) {
			t.Errorf("line not kept byte for byte: %q\n%s", want, res.Output)
		}
	}
	if hasLine(res.Output, after) {
		t.Errorf("the block must end at the unindented line %q\n%s", after, res.Output)
	}
	assertInvariants(t, in, opts, res)
}

func TestBlockExtent_MixedTabAndSpaceIndent(t *testing.T) {
	// A tab counts as one unit, like a space (see indentWidth).
	lines := []string{
		"\tx: 1 unit — stops the upward scan", // idx0: indent 1 <= 2 → excluded
		"    y: 4 units above the anchor",     // idx1: indent 4 > 2 → included
		"  FAIL: anchor with 2 units",         // idx2: the anchor
		"\t\t\tz: 3 tab units below",          // idx3: indent 3 > 2 → included
		"",                                    // idx4: blank → stops downward
		"  w: back at 2 units",                // idx5: not reached
	}
	if got := blockExtent(lines, 2); got != (span{1, 4}) {
		t.Fatalf("blockExtent(anchor idx 2) = %v, want {1 4}", got)
	}
}

func TestPare_BlockExtentIsVerbatimSubset(t *testing.T) {
	// The fuzz target runs on inputs far from a real transcript.
	in := []byte(goTest(50))
	opts := Options{
		BudgetBytes: 400, Head: 4, Tail: 4, Context: 1,
		Matchers: testMatchers(t), Extent: ExtentBlock,
	}
	assertInvariants(t, in, opts, Pare(in, opts))
}

func TestProfiles_RegistryIsTheSingleSource(t *testing.T) {
	generic, ok := LookupProfile("")
	if !ok || generic.Pattern != DefaultPattern || generic.Extent != ExtentLine {
		t.Fatalf("generic profile = %+v, ok=%v", generic, ok)
	}
	test, ok := LookupProfile("test")
	if !ok || test.Pattern != TestPattern || test.Extent != ExtentBlock || test.Doc == "" {
		t.Fatalf("test profile = %+v, ok=%v", test, ok)
	}
	if _, ok := LookupProfile("nope"); ok {
		t.Fatalf("unknown profile must not resolve")
	}
	if got := ProfileNames(); len(got) != 1 || got[0] != "test" {
		t.Fatalf("ProfileNames() = %v, want [test]", got)
	}
	if help := ProfileHelp(); !strings.HasPrefix(help, "'test' "+test.Doc) || !strings.HasSuffix(help, "; empty = generic") {
		t.Fatalf("ProfileHelp() = %q", help)
	}
}
