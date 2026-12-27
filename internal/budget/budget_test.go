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

func defaultMatchers(tb testing.TB) []*regexp.Regexp {
	tb.Helper()
	re, err := regexp.Compile(DefaultPattern)
	if err != nil {
		tb.Fatalf("DefaultPattern does not compile: %v", err)
	}
	return []*regexp.Regexp{re}
}

// numbered builds n lines "lineNNN", each a fixed width for predictable bytes.
func numbered(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line%03d\n", i)
	}
	return b.String()
}

func TestPare_FitsUnderBudgetReturnedUnchanged(t *testing.T) {
	in := []byte("alpha\nbeta\ngamma\n")
	res := Pare(in, Options{BudgetBytes: 1 << 20, Head: 15, Tail: 15, Context: 2, Matchers: defaultMatchers(t)})
	if res.Truncated {
		t.Fatalf("expected not truncated")
	}
	if string(res.Output) != string(in) {
		t.Fatalf("output changed:\n got %q\nwant %q", res.Output, in)
	}
	if res.InputLines != 3 || res.KeptLines != 3 || res.OmittedLines != 0 {
		t.Fatalf("bad stats: %+v", res)
	}
}

func TestPare_EmptyInput(t *testing.T) {
	res := Pare(nil, Options{BudgetBytes: 10, Head: 2, Tail: 2})
	if res.Truncated || len(res.Output) != 0 {
		t.Fatalf("empty input should pass through: %+v", res)
	}
}

func TestPare_ZeroBudgetIsNoOp(t *testing.T) {
	in := []byte(numbered(500))
	res := Pare(in, Options{BudgetBytes: 0, Head: 2, Tail: 2})
	if res.Truncated || string(res.Output) != string(in) {
		t.Fatalf("zero budget must not truncate")
	}
}

func TestPare_NoTrailingNewlinePreserved(t *testing.T) {
	in := []byte("a\nb\nc") // no trailing newline
	res := Pare(in, Options{BudgetBytes: 1 << 20, Head: 5, Tail: 5})
	if string(res.Output) != "a\nb\nc" {
		t.Fatalf("trailing-newline handling changed content: %q", res.Output)
	}
}

func TestPare_HeadTailWithMiddleOmitted(t *testing.T) {
	in := []byte(numbered(100)) // 100 lines, no error matches
	res := Pare(in, Options{BudgetBytes: 120, Head: 2, Tail: 2, Matchers: defaultMatchers(t)})
	if !res.Truncated {
		t.Fatalf("expected truncation")
	}
	out := string(res.Output)
	for _, want := range []string{"line001", "line002", "line099", "line100"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "line050") {
		t.Fatalf("middle line unexpectedly kept:\n%s", out)
	}
	if !strings.Contains(out, "omitted") {
		t.Fatalf("expected an omission marker:\n%s", out)
	}
	if len(res.Output) > 120 {
		t.Fatalf("output %d bytes exceeds budget 120", len(res.Output))
	}
}

func TestPare_ErrorLineKeptWithContext(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 40; i++ {
		if i == 20 {
			b.WriteString("boom: fatal error here\n")
		} else {
			fmt.Fprintf(&b, "noise line %03d\n", i)
		}
	}
	in := []byte(b.String())
	res := Pare(in, Options{BudgetBytes: 200, Head: 2, Tail: 2, Context: 1, Matchers: defaultMatchers(t)})
	out := string(res.Output)
	if !strings.Contains(out, "boom: fatal error here") {
		t.Fatalf("error line dropped:\n%s", out)
	}
	if !strings.Contains(out, "noise line 019") || !strings.Contains(out, "noise line 021") {
		t.Fatalf("context lines dropped:\n%s", out)
	}
	if len(res.Output) > 200 {
		t.Fatalf("over budget: %d", len(res.Output))
	}
}

func TestPare_TeePathAppearsInMarker(t *testing.T) {
	in := []byte(numbered(100))
	res := Pare(in, Options{BudgetBytes: 150, Head: 2, Tail: 2, TeePath: "/tmp/full.log", Matchers: defaultMatchers(t)})
	if !strings.Contains(string(res.Output), "(full: /tmp/full.log)") {
		t.Fatalf("tee path not referenced in marker:\n%s", res.Output)
	}
}

func TestPare_NoTeePathNoFullClause(t *testing.T) {
	in := []byte(numbered(100))
	res := Pare(in, Options{BudgetBytes: 150, Head: 2, Tail: 2, Matchers: defaultMatchers(t)})
	if strings.Contains(string(res.Output), "(full:") {
		t.Fatalf("unexpected full clause without tee:\n%s", res.Output)
	}
}

func TestPare_ContextShrinksBeforeDroppingBlocks(t *testing.T) {
	// One error at line 20 with wide context available, but a budget that only
	// fits the error line with little/no context. The error line must survive.
	var b strings.Builder
	for i := 1; i <= 60; i++ {
		if i == 30 {
			b.WriteString("PANIC: goroutine stack\n")
		} else {
			fmt.Fprintf(&b, "trace %03d\n", i)
		}
	}
	in := []byte(b.String())
	res := Pare(in, Options{BudgetBytes: 130, Head: 2, Tail: 2, Context: 8, Matchers: defaultMatchers(t)})
	out := string(res.Output)
	if !strings.Contains(out, "PANIC: goroutine stack") {
		t.Fatalf("error line must survive context shrink:\n%s", out)
	}
	if len(res.Output) > 130 {
		t.Fatalf("over budget: %d", len(res.Output))
	}
}

func TestPare_DropsErrorBlocksFromTheBack(t *testing.T) {
	// Two well-separated errors. A budget that fits head+tail+one block should
	// keep the FIRST (oldest) error and drop the later one.
	var b strings.Builder
	for i := 1; i <= 80; i++ {
		switch i {
		case 20:
			b.WriteString("error: first failure\n")
		case 60:
			b.WriteString("error: second failure\n")
		default:
			fmt.Fprintf(&b, "log %03d\n", i)
		}
	}
	in := []byte(b.String())
	res := Pare(in, Options{BudgetBytes: 150, Head: 2, Tail: 2, Context: 0, Matchers: defaultMatchers(t)})
	out := string(res.Output)
	if !strings.Contains(out, "error: first failure") {
		t.Fatalf("oldest error should be kept:\n%s", out)
	}
	if strings.Contains(out, "error: second failure") {
		t.Fatalf("newest error should have been dropped from the back:\n%s", out)
	}
	if len(res.Output) > 150 {
		t.Fatalf("over budget: %d", len(res.Output))
	}
}

func TestPare_FloorShrinkUnderTinyBudget(t *testing.T) {
	in := []byte(numbered(200)) // no matches
	// Absurdly small budget: algorithm shrinks head/tail toward the floor.
	res := Pare(in, Options{BudgetBytes: 40, Head: 15, Tail: 15, Matchers: defaultMatchers(t)})
	out := string(res.Output)
	if !strings.Contains(out, "line001") {
		t.Fatalf("should still show the very first line:\n%s", out)
	}
	if !strings.Contains(out, "line200") {
		t.Fatalf("should still show the very last line:\n%s", out)
	}
	// Should have shrunk well below the requested 15 head / 15 tail.
	if strings.Contains(out, "line012") {
		t.Fatalf("head did not shrink toward floor:\n%s", out)
	}
}

func TestPare_FloorPassthroughIsNotReportedTruncated(t *testing.T) {
	// Head and tail span every line, no line is long enough to be cut, and the
	// budget is too small for the floor: the output is the input.
	in := []byte(strings.Repeat(strings.Repeat("x", 100)+"\n", 4)) // 4 lines × 101 bytes
	res := Pare(in, Options{BudgetBytes: 50, Head: 15, Tail: 15, Matchers: defaultMatchers(t)})
	if res.Truncated {
		t.Fatalf("unchanged floor passthrough must not be reported as truncated: %+v", res)
	}
	if string(res.Output) != string(in) {
		t.Fatalf("floor passthrough must return the input verbatim:\n got %q\nwant %q", res.Output, in)
	}
	if res.OmittedLines != 0 || res.KeptLines != res.InputLines {
		t.Fatalf("no line was dropped, counts should reflect that: %+v", res)
	}
}

func TestPare_LongLinesStayWithinTheBudget(t *testing.T) {
	var progress strings.Builder
	for i := 0; i <= 2000; i++ {
		fmt.Fprintf(&progress, "\r\x1b[2Kdownloading %d/2000", i)
	}
	long := strings.Repeat(strings.Repeat("z", 3000)+"\n", 20)
	for name, tc := range map[string]struct {
		in   string
		want []string
	}{
		"one line":           {"first " + strings.Repeat("x", 50_000) + " last", []string{"first ", " last"}},
		"progress over \\r":  {"start\n" + progress.String() + "\ndone\n", []string{"start\n", " 2000/2000\ndone\n"}},
		"every line is long": {long + "error: boom\n" + long, []string{"error: boom\n"}},
	} {
		for _, tee := range []string{"", "/tmp/full.log"} {
			opts := Defaults()
			opts.Matchers = defaultMatchers(t)
			opts.TeePath = tee
			res := Pare([]byte(tc.in), opts)
			if len(res.Output) > opts.BudgetBytes {
				t.Errorf("%s, tee %q: output has %d bytes, over the budget of %d", name, tee, len(res.Output), opts.BudgetBytes)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(res.Output), want) {
					t.Errorf("%s, tee %q: missing %q", name, tee, want)
				}
			}
			assertInvariants(t, []byte(tc.in), opts, res)
		}
	}
}

func TestPare_LongErrorLineKeepsTheTextAroundTheMatch(t *testing.T) {
	// The only match is far from both ends of a line that is itself far from both
	// ends of the log, so the line has to be matched before it is cut.
	pad := strings.Repeat("pad ", 5000)
	for _, msg := range []string{
		"TypeError: x is not a function",
		"\x1b[31merror\x1b[0m: \x1b[1mdisk full\x1b[0m",
		"エラー error: ディスクがいっぱいです",
	} {
		in := buried(pad + msg + " " + pad)
		for _, tee := range []string{"", "/" + strings.Repeat("d", 600)} { // two markers with this path take more than 1/8 of the budget
			opts := Options{BudgetBytes: 8192, Head: 3, Tail: 3, Context: 1, Matchers: defaultMatchers(t), TeePath: tee}
			res := Pare(in, opts)
			if !strings.Contains(string(res.Output), msg) {
				t.Errorf("message not kept: %q\n%s", msg, res.Output)
			}
			assertInvariants(t, in, opts, res)
		}
	}
}

func TestPare_LongLineCutAtEveryPlaceOfTheMatch(t *testing.T) {
	// The text around the match meets the kept start or the kept end of the line at
	// some of these places. The second pattern matches to the end of the line.
	const width = 3000
	for _, pattern := range []string{`error`, `error.*`} {
		opts := Options{BudgetBytes: CeilingHoldsFrom, Head: 3, Tail: 3, Matchers: []*regexp.Regexp{regexp.MustCompile(pattern)}}
		for i := 0; i <= width; i += 5 {
			in := []byte(strings.Repeat("x", i) + "error" + strings.Repeat("y", width-i))
			assertInvariants(t, in, opts, Pare(in, opts))
		}
	}
}

func TestPare_LongLineKeepsTheFirstMatchOfAllMatchers(t *testing.T) {
	pad := strings.Repeat("pad ", 5000)
	res := Pare([]byte(pad+"ALPHA "+pad+"OMEGA "+pad), Options{
		BudgetBytes: 8192, Head: 3, Tail: 3,
		Matchers: []*regexp.Regexp{regexp.MustCompile("ALPHA"), regexp.MustCompile("OMEGA")},
	})
	if !strings.Contains(string(res.Output), "ALPHA") {
		t.Fatalf("the first match in the line is in a gap:\n%s", res.Output)
	}
}

func TestPare_LongLineWhoseMatchIsKeptHasOneGap(t *testing.T) {
	pad := strings.Repeat("pad ", 5000)
	for _, line := range []string{"error: early " + pad, pad + " late error", pad} {
		res := Pare(buried(line), Options{BudgetBytes: 4096, Matchers: []*regexp.Regexp{regexp.MustCompile(`error|^pad`)}})
		if got := strings.Count(string(res.Output), "bytes omitted"); got != 1 {
			t.Errorf("%.12q…: %d gaps, want 1:\n%s", line, got, res.Output)
		}
	}
}

func TestPare_ByteMarkerNamesTheTeePath(t *testing.T) {
	in := strings.Repeat("a", 6000) + strings.Repeat("b", 6000)
	for tee, want := range map[string]string{
		"":              strings.Repeat("a", 497) + "[... 11006 bytes omitted ...]" + strings.Repeat("b", 497),
		"/tmp/full.log": strings.Repeat("a", 486) + "[... 11028 bytes omitted (full: /tmp/full.log) ...]" + strings.Repeat("b", 486),
	} {
		res := Pare([]byte(in), Options{BudgetBytes: 8192, Head: 15, Tail: 15, TeePath: tee})
		if string(res.Output) != want {
			t.Errorf("tee %q:\n got %s\nwant %s", tee, res.Output, want)
		}
	}
}

func TestPare_DropsNoLineWhenCuttingTheLongOnesIsEnough(t *testing.T) {
	in := buried(strings.Repeat("x", 20000))
	res := Pare(in, Options{BudgetBytes: 8192, Head: 3, Tail: 3, Matchers: defaultMatchers(t)})
	if res.OmittedLines != 0 || !res.Truncated {
		t.Fatalf("want every line kept and one of them cut, got %d omitted, truncated = %v", res.OmittedLines, res.Truncated)
	}
}

// longLog is n numbered lines of width bytes each. special replaces lines, by their
// number from 1.
func longLog(n, width int, special map[int]string) []byte {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if ln, ok := special[i]; ok {
			b.WriteString(ln)
		} else {
			fmt.Fprintf(&b, "%05d %s", i, strings.Repeat(".", width-6))
		}
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// errorsAt is the special lines of a longLog in which the lines nums, by their number
// from 1, are error lines of width bytes. Like the other lines of that log, they
// start with their number.
func errorsAt(width int, nums ...int) map[int]string {
	special := make(map[int]string, len(nums))
	for _, i := range nums {
		special[i] = fmt.Sprintf("%05d error %s", i, strings.Repeat(".", width-12))
	}
	return special
}

func through(from, to int) []int {
	nums := make([]int, 0, to-from+1)
	for i := from; i <= to; i++ {
		nums = append(nums, i)
	}
	return nums
}

// keptLines names the lines of a longLog that are in out, as ranges of their
// numbers: "1-3 200 398-400". A line that is cut still starts with its number.
func keptLines(t *testing.T, out []byte) string {
	t.Helper()
	var nums []int
	for _, ln := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		if lineMarkerRe.MatchString(ln) {
			continue
		}
		i, err := strconv.Atoi(ln[:min(len(ln), 5)])
		if err != nil {
			t.Fatalf("output line does not start with its number: %.40q", ln)
		}
		nums = append(nums, i)
	}
	return ranges(nums)
}

// ranges writes ascending numbers as ranges: "1-3 200 398-400".
func ranges(nums []int) string {
	var out []string
	for i := 0; i < len(nums); {
		j := i
		for j+1 < len(nums) && nums[j+1] == nums[j]+1 {
			j++
		}
		if i == j {
			out = append(out, strconv.Itoa(nums[i]))
		} else {
			out = append(out, fmt.Sprintf("%d-%d", nums[i], nums[j]))
		}
		i = j + 1
	}
	return strings.Join(out, " ")
}

func TestPare_HeadAndTailShrinkToKeepTheFirstErrorTheyDoNotShow(t *testing.T) {
	// In each log, head and tail at the first size that fits the budget leave no room
	// for the error line, and fewer lines of them do. With lines of 406 bytes that
	// size is 10 lines each. Lines of 5 KB are cut to 1/8 of the budget, and only
	// the floor leaves room for one more.
	const boom = "ERROR: boom"
	pad := strings.Repeat(".", 5000)
	disk := `{"level":"error","msg":"disk full","pad":"` + pad + `"}`
	for name, tc := range map[string]struct {
		in   []byte
		want string
	}{
		"lines of 406 bytes": {longLog(61, 406, map[int]string{31: boom}), "\n" + boom + "\n"},
		"lines of 5 KB":      {longLog(41, 5000, map[int]string{21: disk}), disk[:40]},
		// The requested tail holds these two lines, and the tail that fits does not.
		"12 lines from the end, lines of 406 bytes": {longLog(61, 406, map[int]string{50: boom}), "\n" + boom + "\n"},
		"5 lines from the end, lines of 5 KB":       {longLog(41, 5000, map[int]string{37: disk}), disk[:40]},
		// A match that the head shows is not the error line a reader is missing.
		"a match in the head": {longLog(61, 406, map[int]string{2: "fail-fast: true " + pad[:390], 31: boom}), "\n" + boom + "\n"},
	} {
		opts := Defaults()
		opts.Matchers = defaultMatchers(t)
		res := Pare(tc.in, opts)
		if !strings.Contains(string(res.Output), tc.want) {
			t.Errorf("%s: the error line is not kept:\n%s", name, res.Output)
		}
		assertInvariants(t, tc.in, opts, res)
	}
}

func TestPare_SplitsTheErrorBlockThatDoesNotFitBesideTheFloor(t *testing.T) {
	// In each log, the first error block that head and tail do not show is a run of
	// error lines too long for the room beside the floor. Head and tail give up lines
	// for its first line that they do not show, and for no line after it: the next
	// lines of the run fill the room that is left.
	for name, tc := range map[string]struct {
		in   []byte
		want string
	}{
		// Lines of 5 KB are cut to 1/8 of the budget. Head and tail first fit at 3 and
		// 4 lines, and the floor leaves room for one more line.
		"2 lines of 5 KB": {longLog(400, 5000, errorsAt(5000, 200, 201)), "1-3 200 398-400"},
		// Head and tail first fit at 10 lines each. 9 lines each leave room for one
		// error line, and the floor would leave room for 13 of the 14.
		"14 lines of 406 bytes": {longLog(61, 406, errorsAt(406, through(24, 37)...)), "1-9 24 53-61"},
		// For comparison, a run that fits beside the floor: it is kept whole.
		"13 lines of 406 bytes": {longLog(61, 406, errorsAt(406, through(24, 36)...)), "1-3 24-36 59-61"},
		// The requested head and tail leave room for 70 lines of 80 bytes, so they
		// keep every line they have.
		"200 lines of 80 bytes":         {longLog(800, 80, errorsAt(80, through(301, 500)...)), "1-15 301-370 786-800"},
		"a run that starts in the head": {longLog(800, 80, errorsAt(80, through(11, 400)...)), "1-85 786-800"},
		"a run that reaches the end":    {longLog(800, 80, errorsAt(80, through(401, 800)...)), "1-15 401-470 786-800"},
	} {
		opts := Defaults()
		opts.Matchers = defaultMatchers(t)
		res := Pare(tc.in, opts)
		if got := keptLines(t, res.Output); got != tc.want {
			t.Errorf("%s: kept the lines %s, want %s", name, got, tc.want)
		}
		assertInvariants(t, tc.in, opts, res)
	}
}

func TestPare_HeadAndTailStayWhenTheStartOfTheErrorBlockCannotFit(t *testing.T) {
	// Lines of 406 bytes, of which 20 fit the budget. Lines 4 to 40 are error lines,
	// and head and tail first fit at 17 and 3 lines. The lines of the block up to the
	// first one that the head does not show are lines 4 to 18. With the floor they are
	// 21 lines, so head and tail keep the lines they have.
	in := longLog(61, 406, errorsAt(406, through(4, 40)...))
	opts := Defaults()
	opts.Head, opts.Tail = 30, 3
	want := Pare(in, opts)
	opts.Matchers = defaultMatchers(t)
	got := Pare(in, opts)
	if string(got.Output) != string(want.Output) {
		t.Fatalf("head and tail gave up lines for a block that is not kept: kept the lines %s, want %s",
			keptLines(t, got.Output), keptLines(t, want.Output))
	}
	if kept := keptLines(t, got.Output); kept != "1-17 59-61" {
		t.Fatalf("kept the lines %s, want 1-17 59-61", kept)
	}
}

func TestPare_TheHeadGivesUpLinesBeforeTheTailGivesUpAnErrorLine(t *testing.T) {
	// Lines of 406 bytes. In the first log, head and tail first fit at 10 lines each,
	// and the tail starts with the error line 52. Line 31 needs the room of two lines,
	// and both come from the head. In the second log the requested head is the floor,
	// so the room for the lines 31 to 33 comes from the tail, which starts with the
	// error line 47.
	for name, tc := range map[string]struct {
		in   []byte
		head int
		want string
	}{
		"the head has lines to give": {longLog(61, 406, errorsAt(406, 31, 52)), 15, "1-8 31 52-61"},
		"the head is at its floor":   {longLog(61, 406, errorsAt(406, 31, 32, 33, 47)), 3, "1-3 31-33 49-61"},
	} {
		opts := Defaults()
		opts.Head = tc.head
		opts.Matchers = defaultMatchers(t)
		res := Pare(tc.in, opts)
		if got := keptLines(t, res.Output); got != tc.want {
			t.Errorf("%s: kept the lines %s, want %s", name, got, tc.want)
		}
		assertInvariants(t, tc.in, opts, res)
	}
}

func TestPare_KeepsTheFirstBlockHeadAndTailDoNotShowIfItFitsBesideTheFloor(t *testing.T) {
	// The rule of heldBack, over random logs: take head and tail at the first size
	// that fits the budget alone. The first error block they do not show whole is in
	// the output, with the blocks before it, whenever these fit beside the floor. The
	// lines are numbered, so a line of the output is one line of the input.
	r := rand.New(rand.NewSource(3))
	re := regexp.MustCompile(`error`)
	checked := 0
	for iter := 0; iter < 2000; iter++ {
		n := 20 + r.Intn(100)
		var b strings.Builder
		var idx []int
		for i := range n {
			fmt.Fprintf(&b, "%03d ", i)
			if r.Intn(12) == 0 {
				b.WriteString("error ")
				idx = append(idx, i)
			}
			b.WriteString(strings.Repeat("y", r.Intn(60)))
			b.WriteByte('\n')
		}
		in := []byte(b.String())
		opts := Options{
			BudgetBytes: 100 + r.Intn(1500), Head: r.Intn(20), Tail: r.Intn(20), Context: r.Intn(3),
			Matchers: []*regexp.Regexp{re},
		}
		res := Pare(in, opts)
		if len(in) <= opts.BudgetBytes {
			continue
		}

		lines, trailingNL := splitLines(in)
		lay := newLayout(lines, trailingNL, "")
		blocks := expandBlocks(coreSpans(lines, idx, ExtentLine), 0, n)
		floorH, floorT := min(opts.Head, FloorLines), min(opts.Tail, FloorLines)
		h, tl := opts.Head, opts.Tail
		for lay.size(baseSpans(h, tl, n)) > opts.BudgetBytes && (h > floorH || tl > floorT) {
			h, tl = shrinkOne(h, tl, floorH, floorT, false)
		}
		first := slices.IndexFunc(blocks, func(blk span) bool { return blk.end > h && blk.start < n-tl })
		floor := combine(baseSpans(floorH, floorT, n), blocks[:first+1])
		if lay.size(baseSpans(h, tl, n)) > opts.BudgetBytes || first < 0 || lay.size(floor) > opts.BudgetBytes {
			continue
		}
		checked++
		kept := strings.Split(string(res.Output), "\n")
		for _, blk := range blocks[:first+1] {
			for i := blk.start; i < blk.end; i++ {
				if !slices.Contains(kept, lines[i]) {
					t.Fatalf("line %d of block %v fits beside the floor and is not kept (budget %d, head %d, tail %d):\n%s",
						i, blk, opts.BudgetBytes, opts.Head, opts.Tail, res.Output)
				}
			}
		}
	}
	if checked < 500 {
		t.Fatalf("only %d logs had a block to check: the generator no longer reaches the rule", checked)
	}
}

// runLog is a random log of n numbered lines in which the error lines come in runs: a
// line starts a run with probability 1/15, and a run goes on with probability 1/2.
// errs holds the error lines. The lines are numbered, so a line of the output is one
// line of the input, and none is long enough to be cut.
func runLog(r *rand.Rand, n int) (in []byte, errs []int) {
	var b strings.Builder
	run := false
	for i := range n {
		if run {
			run = r.Intn(2) == 0
		} else {
			run = r.Intn(15) == 0
		}
		fmt.Fprintf(&b, "%03d ", i)
		if run {
			b.WriteString("error ")
			errs = append(errs, i)
		}
		b.WriteString(strings.Repeat("y", r.Intn(60)))
		b.WriteByte('\n')
	}
	return []byte(b.String()), errs
}

// firstFit is head and tail at the first size that fits the budget alone, taken in
// the order in which Pare shrinks them before it holds a block. ok is false when
// they do not fit at the floor either.
func firstFit(lay layout, n int, opts Options) (h, t int, ok bool) {
	floorH, floorT := min(opts.Head, FloorLines), min(opts.Tail, FloorLines)
	h, t = min(opts.Head, n), min(opts.Tail, n)
	for lay.size(baseSpans(h, t, n)) > opts.BudgetBytes {
		if h <= floorH && t <= floorT {
			return h, t, false
		}
		h, t = shrinkOne(h, t, floorH, floorT, false)
	}
	return h, t, true
}

func TestPare_KeepsTheStartOfTheFirstBlockThatDoesNotFitBesideTheFloor(t *testing.T) {
	// The rule for a block that is split, over random logs: take head and tail at the
	// first size that fits the budget alone, and the first error block they do not
	// show whole. When that block is too long for the room beside the floor, its lines
	// up to the first one that head and tail do not show are in the output, with the
	// blocks before it, whenever these fit beside the floor. Of its lines after that,
	// the output has the first ones and no later one.
	r := rand.New(rand.NewSource(5))
	re := regexp.MustCompile(`error`)
	checked := 0
	for iter := 0; iter < 6000; iter++ {
		n := 20 + r.Intn(100)
		in, errs := runLog(r, n)
		opts := Options{
			BudgetBytes: 100 + r.Intn(1500), Head: r.Intn(20), Tail: r.Intn(20), Context: r.Intn(3),
			Matchers: []*regexp.Regexp{re},
		}
		res := Pare(in, opts)
		if len(in) <= opts.BudgetBytes {
			continue
		}

		lines, trailingNL := splitLines(in)
		lay := newLayout(lines, trailingNL, "")
		blocks := expandBlocks(coreSpans(lines, errs, ExtentLine), 0, n)
		h, tl, ok := firstFit(lay, n, opts)
		first := slices.IndexFunc(blocks, func(blk span) bool { return blk.end > h && blk.start < n-tl })
		if !ok || first < 0 {
			continue
		}
		floor := baseSpans(min(opts.Head, FloorLines), min(opts.Tail, FloorLines), n)
		blk := blocks[first]
		lead := span{blk.start, max(blk.start, h) + 1}
		held := combine(blocks[:first], []span{lead})
		if lay.size(combine(floor, blocks[:first+1])) <= opts.BudgetBytes || lay.size(combine(floor, held)) > opts.BudgetBytes {
			continue
		}
		checked++
		kept := make(map[string]bool)
		for _, ln := range strings.Split(string(res.Output), "\n") {
			kept[ln] = true
		}
		for _, sp := range held {
			for i := sp.start; i < sp.end; i++ {
				if !kept[lines[i]] {
					t.Fatalf("line %d of %v fits beside the floor and is not kept (budget %d, head %d, tail %d):\n%s",
						i, held, opts.BudgetBytes, opts.Head, opts.Tail, res.Output)
				}
			}
		}
		// Before the tail of the first fit, a line of the block is in the output only
		// as one of the block's first lines.
		for i := lead.end; i < min(blk.end, n-tl); i++ {
			if kept[lines[i]] && !kept[lines[i-1]] {
				t.Fatalf("line %d of block %v is kept without the line before it (budget %d, head %d, tail %d):\n%s",
					i, blk, opts.BudgetBytes, opts.Head, opts.Tail, res.Output)
			}
		}
	}
	if checked < 100 {
		t.Fatalf("only %d logs had a block to split: the generator no longer reaches the rule", checked)
	}
}

func TestPare_TheTailGivesUpAnErrorLineOnlyWithTheHeadAtItsFloor(t *testing.T) {
	// The order in which head and tail give up lines for the blocks they hold, over
	// random logs: take head and tail at the first size that fits the budget alone.
	// When an error line of that tail is not in the output, the head is at its floor:
	// the output has none of the head's lines above the floor, apart from error
	// lines, which the held blocks keep.
	r := rand.New(rand.NewSource(6))
	re := regexp.MustCompile(`error`)
	lost, stayed := 0, 0
	for iter := 0; iter < 6000; iter++ {
		n := 20 + r.Intn(100)
		in, errs := runLog(r, n)
		opts := Options{
			BudgetBytes: 100 + r.Intn(1500), Head: r.Intn(20), Tail: r.Intn(20), Context: r.Intn(3),
			Matchers: []*regexp.Regexp{re},
		}
		res := Pare(in, opts)
		if len(in) <= opts.BudgetBytes {
			continue
		}

		lines, trailingNL := splitLines(in)
		h, tl, ok := firstFit(newLayout(lines, trailingNL, ""), n, opts)
		if !ok {
			continue
		}
		kept := make(map[string]bool)
		for _, ln := range strings.Split(string(res.Output), "\n") {
			kept[ln] = true
		}
		from, _ := slices.BinarySearch(errs, n-tl)
		inTail := errs[from:]
		if len(inTail) == 0 {
			continue
		}
		if !slices.ContainsFunc(inTail, func(i int) bool { return !kept[lines[i]] }) {
			// The tail kept its error lines. Count the logs in which head and tail
			// gave up a line all the same.
			if slices.ContainsFunc(baseSpans(h, tl, n), func(sp span) bool {
				return slices.ContainsFunc(lines[sp.start:sp.end], func(ln string) bool { return !kept[ln] })
			}) {
				stayed++
			}
			continue
		}
		lost++
		for i := min(opts.Head, FloorLines); i < h; i++ {
			if kept[lines[i]] && !slices.Contains(errs, i) {
				t.Fatalf("the tail gave up an error line while the head had line %d to give (budget %d, head %d, tail %d):\n%s",
					i, opts.BudgetBytes, opts.Head, opts.Tail, res.Output)
			}
		}
	}
	if lost < 50 || stayed < 300 {
		t.Fatalf("the tail lost an error line in %d logs and kept them under pressure in %d: the generator no longer reaches the rule", lost, stayed)
	}
}

func TestPare_HeadTailLargerThanInput(t *testing.T) {
	in := []byte("one\ntwo\nthree\n")
	res := Pare(in, Options{BudgetBytes: 1 << 20, Head: 100, Tail: 100})
	if res.Truncated || string(res.Output) != string(in) {
		t.Fatalf("small input with huge head/tail must pass through unchanged: %q", res.Output)
	}
}

func TestPare_OutputNeverExceedsBudgetAboveFloor(t *testing.T) {
	// The budgets stay above the floor, where pare exceeds the budget on purpose.
	in := []byte(numbered(1000))
	for _, budget := range []int{200, 500, 1000, 2000, 4000} {
		res := Pare(in, Options{BudgetBytes: budget, Head: 10, Tail: 10, Context: 2, Matchers: defaultMatchers(t)})
		if len(res.Output) > budget {
			t.Fatalf("budget %d: output %d bytes exceeds it", budget, len(res.Output))
		}
		if !res.Truncated {
			t.Fatalf("budget %d: expected truncation of a 1000-line input", budget)
		}
	}
}

func TestPare_SingularMarkerGrammar(t *testing.T) {
	// Force exactly one line to be omitted and assert singular grammar. Lines
	// must be long enough that dropping one genuinely saves bytes (a marker is
	// ~24 bytes, so tiny lines would make omission counterproductive).
	long := strings.Repeat("x", 60)
	in := []byte(strings.Repeat(long+"\n", 5)) // 5 lines of 60 chars
	// head 2, tail 2 ⇒ the middle line (index 2) is the single gap. Budget sits
	// between "head+tail+marker" and the full input.
	res := Pare(in, Options{BudgetBytes: 290, Head: 2, Tail: 2})
	if !res.Truncated {
		t.Fatalf("expected truncation")
	}
	if !strings.Contains(string(res.Output), "1 line omitted") {
		t.Fatalf("expected singular grammar:\n%s", res.Output)
	}
}

func TestPare_DefaultPatternMatchesCommonDiagnostics(t *testing.T) {
	re := defaultMatchers(t)[0]
	for _, s := range []string{
		"ERROR: something", "build failed", "Segmentation fault (panic)",
		"fatal: not a git repository", "undefined symbol: _foo", "Traceback (most recent call last):",
		"assertion failed", "permission denied",
		"TypeError: x is not a function", "AssertionError: expected 1 to equal 2",
		"java.lang.NullPointerException: boom", "npm ERR! code 1",
	} {
		if !re.MatchString(s) {
			t.Errorf("default pattern should match %q", s)
		}
	}
	for _, s := range []string{"all good", "compiled successfully", "12 passed", "0 errors", "wrote stderr!"} {
		if re.MatchString(s) {
			t.Errorf("default pattern should NOT match %q", s)
		}
	}
}

// buried puts line in the middle of 600 lines of noise, far from head and tail.
func buried(line string) []byte {
	return []byte(numbered(300) + line + "\n" + numbered(299))
}

// hasLine reports whether out has line as a whole line, byte for byte.
func hasLine(out []byte, line string) bool {
	return slices.Contains(strings.Split(string(out), "\n"), line)
}

func TestPare_KeepsColoredAndClassNamedErrors(t *testing.T) {
	for _, line := range []string{
		"TypeError: x is not a function",
		"AssertionError: expected 1 to equal 2",
		"java.lang.NullPointerException: boom",
		"npm ERR! code 1",
		"\x1b[0m\x1b[1m\x1b[38;5;9merror[E0308]\x1b[0m\x1b[1m: mismatched types\x1b[0m", // rustc
		"\x1b[31mFAIL\x1b[0m src/a.test.js",                                             // jest
		"a.c:1:2: \x1b[01;31m\x1b[Kerror: \x1b[m\x1b[Kexpected ';'",                     // gcc
	} {
		in := buried(line)
		opts := Options{BudgetBytes: 1000, Head: 3, Tail: 3, Context: 1, Matchers: defaultMatchers(t)}
		res := Pare(in, opts)
		if !hasLine(res.Output, line) {
			t.Errorf("line not kept byte for byte: %q\n%s", line, res.Output)
		}
		assertInvariants(t, in, opts, res)
	}
}

func TestPare_MatchersSeeTheLineWithoutEscapes(t *testing.T) {
	// A caller's --match is written against the text on the screen. The color
	// parameters are not on it, so they must not match either.
	line := "\x1b[33mWARN\x1b[0m: disk at 91%"
	for _, tc := range []struct {
		pattern string
		want    bool
	}{{`^WARN: disk`, true}, {`33m`, false}} {
		res := Pare(buried(line), Options{
			BudgetBytes: 1000, Head: 3, Tail: 3,
			Matchers: []*regexp.Regexp{regexp.MustCompile(tc.pattern)},
		})
		if got := hasLine(res.Output, line); got != tc.want {
			t.Errorf("pattern %q: kept = %v, want %v", tc.pattern, got, tc.want)
		}
	}
}

func TestVisibleLines_StripsEscapes(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                                     "plain",
		"\x1b[1;31merror\x1b[0m: x":                 "error: x",
		"\x1b[01;31m\x1b[Kerror":                    "error",
		"\x1b[?25l\x1b[2Kspin":                      "spin",
		"\x1b(B\x1b[mFAIL":                          "FAIL", // tput sgr0
		"\x1b]8;;http://e/\x1b\\E1\x1b]8;;\x1b\\ x": "E1 x", // hyperlink closed by ST
		"\x1b]0;title\x07error":                     "error",
		"\x1b]8;;http://e error":                    "8;;http://e error", // unterminated: the text stays
		"\x1b[31":                                   "31",
		"tail\x1b":                                  "tail\x1b",
		"\x1b[31m\xff\xfe\x1b[0m":                   "\xff\xfe",
	} {
		if got := visibleLines([]string{in})[0]; got != want {
			t.Errorf("visibleLines(%q) = %q, want %q", in, got, want)
		}
	}
	lines := []string{"a", "\x1b[31mb\x1b[0m", "c"}
	visibleLines(lines)
	if lines[1] != "\x1b[31mb\x1b[0m" {
		t.Fatalf("visibleLines edited its input: %q", lines)
	}
	if plain := []string{"a", "b"}; &visibleLines(plain)[0] != &plain[0] {
		t.Fatalf("lines without an escape must not be copied")
	}
}

func TestMergeSpans_PartialOverlapExtends(t *testing.T) {
	// Spans left apart here would put an omission marker inside a kept region.
	got := mergeSpans([]span{{0, 5}, {4, 9}})
	if len(got) != 1 || got[0] != (span{0, 9}) {
		t.Fatalf("partial-overlap spans must merge to their union {0 9}: got %v", got)
	}
	// Touching spans would produce a marker for zero omitted lines.
	if got := mergeSpans([]span{{0, 3}, {3, 6}}); len(got) != 1 || got[0] != (span{0, 6}) {
		t.Fatalf("adjacent spans must merge to {0 6}: got %v", got)
	}
	if got := mergeSpans([]span{{0, 2}, {5, 7}}); len(got) != 2 {
		t.Fatalf("disjoint spans must stay separate: got %v", got)
	}
}

func TestPare_TrailingGapClosedByMarker(t *testing.T) {
	// With Tail 0 the last gap has no kept line after it, and still needs its
	// marker: without one the output would read as the end of the log.
	in := []byte(numbered(200))
	res := Pare(in, Options{BudgetBytes: 120, Head: 3, Tail: 0, Matchers: defaultMatchers(t)})
	if !res.Truncated {
		t.Fatalf("expected truncation")
	}
	if strings.Contains(string(res.Output), "line200") {
		t.Fatalf("tail=0 must drop the final line:\n%s", res.Output)
	}
	outLines := strings.Split(strings.TrimRight(string(res.Output), "\n"), "\n")
	last := outLines[len(outLines)-1]
	if !strings.HasPrefix(last, "[...") || !strings.HasSuffix(last, "...]") {
		t.Fatalf("last line should be a trailing omission marker, got %q", last)
	}
}

func TestPare_OrsAcrossMultipleMatchers(t *testing.T) {
	// A line matched only by the second matcher.
	var b strings.Builder
	for i := 1; i <= 80; i++ {
		switch i {
		case 20:
			b.WriteString("ALPHA sentinel one\n")
		case 60:
			b.WriteString("OMEGA sentinel two\n")
		default:
			fmt.Fprintf(&b, "filler %03d\n", i)
		}
	}
	res := Pare([]byte(b.String()), Options{
		BudgetBytes: 300, Head: 2, Tail: 2, Context: 0,
		Matchers: []*regexp.Regexp{regexp.MustCompile("ALPHA"), regexp.MustCompile("OMEGA")},
	})
	out := string(res.Output)
	for _, want := range []string{"ALPHA sentinel one", "OMEGA sentinel two"} {
		if !strings.Contains(out, want) {
			t.Fatalf("line matched by an OR-ed matcher was dropped: %q\n%s", want, out)
		}
	}
}

func TestDefaults_MatchDocumentedValues(t *testing.T) {
	// docs/algorithm.md quotes these numbers. Change the two together.
	d := Defaults()
	want := Options{BudgetBytes: 8192, Head: 15, Tail: 15, Context: 2, Extent: ExtentLine}
	if d.BudgetBytes != want.BudgetBytes || d.Head != want.Head || d.Tail != want.Tail || d.Context != want.Context || d.Extent != want.Extent || d.Matchers != nil || d.TeePath != "" {
		t.Fatalf("Defaults() = %+v, want %+v", d, want)
	}
}

func randomInput(r *rand.Rand, n int) []byte {
	var b strings.Builder
	for i := 0; i < n; i++ {
		switch r.Intn(6) {
		case 0:
			// empty line
		case 1:
			b.WriteString("error: boom ")
			b.WriteString(strings.Repeat("x", r.Intn(30)))
		default:
			b.WriteString(strings.Repeat("y", r.Intn(40)))
		}
		if i < n-1 || r.Intn(4) != 0 {
			b.WriteByte('\n')
		}
	}
	return []byte(b.String())
}

func TestLayout_MarkerLenMatchesMarker(t *testing.T) {
	for _, tee := range []string{"", "/tmp/full.log"} {
		lay := newLayout(nil, false, tee)
		for _, k := range []int{1, 2, 9, 10, 11, 99, 100, 101, 999, 1000, 12345, 1 << 30} {
			if got, want := lay.markerLen(k), len(marker(k, "line", tee)); got != want {
				t.Fatalf("markerLen(%d, tee=%q) = %d, want %d", k, tee, got, want)
			}
		}
	}
}

func TestLayout_SizeMatchesRender(t *testing.T) {
	// The bisection in Pare trusts size() as len(render()); check the equality
	// over random inputs and random plans, with and without a tee path.
	r := rand.New(rand.NewSource(1))
	for iter := 0; iter < 2000; iter++ {
		lines, trailingNL := splitLines(randomInput(r, 1+r.Intn(60)))
		n := len(lines)
		if n == 0 {
			continue // a lone empty line with no newline is the empty input
		}
		tee := ""
		if r.Intn(2) == 0 {
			tee = "/tmp/full.log"
		}
		lay := newLayout(lines, trailingNL, tee)
		var spans []span
		for i := r.Intn(4); i > 0; i-- {
			s := r.Intn(n)
			spans = append(spans, span{s, s + 1 + r.Intn(n-s)})
		}
		plan := mergeSpans(spans)
		if got, want := lay.size(plan), len(lay.render(plan, n).Output); got != want {
			t.Fatalf("size(%v) = %d, render = %d\nlines=%q", plan, got, want, lines)
		}
	}
}

func TestPare_DroppingLastBlockNeverGrowsOutput(t *testing.T) {
	// The monotonicity Phase B's bisection relies on: with context 0, for every
	// prefix of the merged error blocks, dropping the last block yields an
	// output no larger than before — unless the plan with it reconstructed the
	// whole input, which is over budget by definition and so never chosen.
	r := rand.New(rand.NewSource(2))
	re := regexp.MustCompile(`error`)
	for iter := 0; iter < 2000; iter++ {
		lines, trailingNL := splitLines(randomInput(r, 2+r.Intn(80)))
		n := len(lines)
		var idx []int
		for i, ln := range lines {
			if re.MatchString(ln) {
				idx = append(idx, i)
			}
		}
		tee := ""
		if r.Intn(2) == 0 {
			tee = "/tmp/full.log"
		}
		lay := newLayout(lines, trailingNL, tee)
		base := baseSpans(r.Intn(6), r.Intn(6), n)
		blocks := expandBlocks(coreSpans(lines, idx, ExtentLine), 0, n)
		for k := len(blocks); k > 0; k-- {
			with := combine(base, blocks[:k])
			if len(with) == 1 && with[0] == (span{0, n}) {
				continue // whole input: never fits, so its size is irrelevant
			}
			if a, b := lay.size(combine(base, blocks[:k-1])), lay.size(with); a > b {
				t.Fatalf("dropping block %d grew the output %d -> %d\nbase=%v blocks=%v lines=%q", k-1, b, a, base, blocks, lines)
			}
		}
	}
}

func TestPare_ALineLessOfASplitBlockNeverGrowsOutput(t *testing.T) {
	// What Pare relies on when it adds the rest of a split block: three bisections
	// and, before the last, a count. The blocks are random spans, apart from each
	// other as merged error blocks are. Each one in turn is split, with the blocks
	// before it kept: lead is its lines up to the first one that the head does not
	// show, and random spans of its lines after that stand for the runs of matched
	// lines. As in Pare, nothing is added from limit on, where the block ends or the
	// tail starts.
	//
	// The first bisection, with no run kept: of the lines after lead, one line less
	// from the first on gives an output no larger. It never adds the last line before
	// limit, so the line after the added ones is omitted. A random number of these
	// lines is then kept, up to first. The second bisection: runs that end one line
	// earlier give an output no larger. It never adds the last line before limit
	// either. The third one, with the runs kept: of the lines up to a run or up to
	// limit, one line less from first on gives an output no larger. It never adds the
	// last of those lines. The count: closing is the bytes by which the output grows
	// when all the lines up to a run are added.
	r := rand.New(rand.NewSource(4))
	compared, closed := 0, 0
	for iter := 0; iter < 3000; iter++ {
		lines, trailingNL := splitLines(randomInput(r, 2+r.Intn(80)))
		n := len(lines)
		tee := ""
		if r.Intn(2) == 0 {
			tee = "/tmp/full.log"
		}
		lay := newLayout(lines, trailingNL, tee)
		h, tl := r.Intn(6), r.Intn(6)
		base := baseSpans(h, tl, n)
		var spans []span
		for i := r.Intn(4); i > 0; i-- {
			s := r.Intn(n)
			spans = append(spans, span{s, s + 1 + r.Intn(n-s)})
		}
		blocks := mergeSpans(spans)
		for k, blk := range blocks {
			lead := span{blk.start, max(blk.start, h) + 1}
			limit := min(blk.end, n-tl)
			if limit <= lead.end {
				continue
			}
			spans = nil
			for i := r.Intn(4); i > 0; i-- {
				s := lead.end + r.Intn(limit-lead.end)
				spans = append(spans, span{s, s + 1 + r.Intn(limit-s)})
			}
			runs := mergeSpans(spans)
			fail := func(what string, at, shorter, longer int) {
				t.Helper()
				t.Fatalf("%s at %d instead of %d grew the output %d -> %d\nbase=%v blocks=%v block=%v runs=%v lines=%q",
					what, at-1, at, longer, shorter, base, blocks, blk, runs, lines)
			}
			plan := combine(base, blocks[:k], []span{lead})
			upTo := func(end int) int { return lay.size(combine(plan, []span{{lead.start, end}})) }
			for end := lead.end + 1; end < limit; end++ {
				compared++
				if shorter, longer := upTo(end-1), upTo(end); shorter > longer {
					fail("ending the first lines", end, shorter, longer)
				}
			}
			first := lead.end + r.Intn(limit-lead.end)
			held := combine(plan, []span{{lead.start, first}})
			for end := first + 1; end < limit; end++ {
				compared++
				shorter, longer := lay.size(combine(held, below(runs, end-1))), lay.size(combine(held, below(runs, end)))
				if shorter > longer {
					fail("ending the runs", end, shorter, longer)
				}
			}
			plan = combine(held, runs)
			from := first
			for _, run := range append(runs, span{limit, limit}) {
				for end := from + 1; end < run.start; end++ {
					compared++
					if shorter, longer := upTo(end-1), upTo(end); shorter > longer {
						fail("ending the other lines", end, shorter, longer)
					}
				}
				if from < run.start && run.start < limit {
					closed++
					if got, want := lay.closing(span{from, run.start}), upTo(run.start)-upTo(from); got != want {
						t.Fatalf("closing(%d, %d) = %d, and the output grows by %d\nbase=%v blocks=%v block=%v runs=%v lines=%q",
							from, run.start, got, want, base, blocks, blk, runs, lines)
					}
				}
				from = max(from, run.end)
			}
		}
	}
	if compared < 10000 || closed < 500 {
		t.Fatalf("only %d pairs compared and %d runs reached: the generator no longer reaches the rule", compared, closed)
	}
}

func TestPare_ALineLessAboveAHeldBlockNeverGrowsOutput(t *testing.T) {
	// The monotonicity the bisection over the lines above a held block relies on:
	// with the block kept from its header on, and any of the other blocks, one line
	// less of the lines above the header gives an output no larger. As in
	// that bisection, the first of those lines that the head does not show is never
	// kept, so the line before the kept ones is omitted. The blocks are random spans,
	// apart from each other as merged error blocks are, and a random line of each
	// block, but not its first, stands for the header.
	r := rand.New(rand.NewSource(11))
	compared := 0
	for iter := 0; iter < 2000; iter++ {
		lines, trailingNL := splitLines(randomInput(r, 2+r.Intn(80)))
		n := len(lines)
		tee := ""
		if r.Intn(2) == 0 {
			tee = "/tmp/full.log"
		}
		lay := newLayout(lines, trailingNL, tee)
		h, tl := r.Intn(6), r.Intn(6)
		base := baseSpans(h, tl, n)
		var spans []span
		for i := r.Intn(4); i > 0; i-- {
			s := r.Intn(n)
			spans = append(spans, span{s, s + 1 + r.Intn(n-s)})
		}
		blocks := mergeSpans(spans)
		for k, blk := range blocks {
			others := slices.Concat(blocks[:k], blocks[k+1:][:r.Intn(len(blocks)-k)])
			if blk.end-blk.start < 2 {
				continue
			}
			match := blk.start + 1 + r.Intn(blk.end-blk.start-1)
			held := combine(base, others, []span{{match, blk.end}})
			for start := max(blk.start, h) + 1; start < match; start++ {
				compared++
				shorter := lay.size(combine(held, []span{{start + 1, match + 1}}))
				longer := lay.size(combine(held, []span{{start, match + 1}}))
				if shorter > longer {
					t.Fatalf("starting the lines above line %d of block %v at %d instead of %d grew the output %d -> %d\nbase=%v blocks=%v lines=%q",
						match, blk, start+1, start, longer, shorter, base, blocks, lines)
				}
			}
		}
	}
	if compared < 10000 {
		t.Fatalf("only %d pairs compared: the generator no longer reaches the rule", compared)
	}
}

func TestPare_ALineOfHeadOrTailFreesAtMostItsBytes(t *testing.T) {
	// The bound that lets Pare skip measuring while head and tail give up lines:
	// with any blocks kept, one line less of the head or of the tail makes the
	// output smaller by at most the bytes of that line and its newline.
	r := rand.New(rand.NewSource(8))
	compared := 0
	for iter := 0; iter < 2000; iter++ {
		lines, trailingNL := splitLines(randomInput(r, 2+r.Intn(80)))
		n := len(lines)
		tee := ""
		if r.Intn(2) == 0 {
			tee = "/tmp/full.log"
		}
		lay := newLayout(lines, trailingNL, tee)
		var spans []span
		for i := r.Intn(4); i > 0; i-- {
			s := r.Intn(n)
			spans = append(spans, span{s, s + 1 + r.Intn(n-s)})
		}
		blocks := mergeSpans(spans)
		size := func(h, tl int) int { return lay.size(combine(baseSpans(h, tl, n), blocks)) }
		for i := 0; i < 20; i++ {
			h, tl := r.Intn(n+1), r.Intn(n+1)
			if h > 0 {
				compared++
				if freed := size(h, tl) - size(h-1, tl); freed > len(lines[h-1])+1 {
					t.Fatalf("line %d of the head freed %d bytes\nhead=%d tail=%d blocks=%v lines=%q", h-1, freed, h, tl, blocks, lines)
				}
			}
			if tl > 0 {
				compared++
				if freed := size(h, tl) - size(h, tl-1); freed > len(lines[n-tl])+1 {
					t.Fatalf("line %d of the tail freed %d bytes\nhead=%d tail=%d blocks=%v lines=%q", n-tl, freed, h, tl, blocks, lines)
				}
			}
		}
	}
	if compared < 10000 {
		t.Fatalf("only %d pairs compared: the generator no longer reaches the rule", compared)
	}
}
