package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/akira-toriyama/pare/v2/internal/budget"
)

func run(args []string, stdin string) (out string, err error) {
	root := newRootCmd()
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(args)
	err = root.Execute()
	return buf.String(), err
}

func numbered(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line%04d\n", i)
	}
	return b.String()
}

func TestFilter_PassthroughSmallInput(t *testing.T) {
	in := "alpha\nbeta\ngamma\n"
	out, err := run(nil, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != in {
		t.Fatalf("small input should pass through unchanged:\n got %q\nwant %q", out, in)
	}
}

func TestFilter_TruncatesLargeInput(t *testing.T) {
	in := numbered(1000)
	out, err := run([]string{"--budget-bytes", "400", "--head", "3", "--tail", "3"}, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(out) > 400 {
		t.Fatalf("output %d bytes exceeds budget 400", len(out))
	}
	for _, want := range []string{"line0001", "line1000", "omitted"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in output:\n%s", want, out)
		}
	}
}

func TestFilter_DefaultBudgetHoldsForLongLines(t *testing.T) {
	var progress strings.Builder
	for i := 0; i <= 10000; i++ {
		fmt.Fprintf(&progress, "\r\x1b[2Kdownloading %d/10000", i)
	}
	for name, in := range map[string]string{
		"one line of 5 MB":  strings.Repeat("x", 5_000_000),
		"progress over \\r": "start\n" + progress.String() + "\ndone\n",
	} {
		// A literal pattern, because the built-in one is slow on 5 MB under -race.
		out, err := run([]string{"--match", "ERROR"}, in)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", name, err)
		}
		if ceiling := budget.Defaults().BudgetBytes; len(out) > ceiling {
			t.Errorf("%s: output has %d bytes, over the default budget of %d", name, len(out), ceiling)
		}
		if !strings.Contains(out, " bytes omitted ...]") {
			t.Errorf("%s: no marker for the bytes left out", name)
		}
	}
}

func TestFilter_TeeWritesFullInputAndMarkerReferencesIt(t *testing.T) {
	dir := t.TempDir()
	teePath := filepath.Join(dir, "full.log")
	in := numbered(500)
	out, err := run([]string{"--budget-bytes", "400", "--head", "3", "--tail", "3", "--tee", teePath}, in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	full, err := os.ReadFile(teePath)
	if err != nil {
		t.Fatalf("tee file not written: %v", err)
	}
	if string(full) != in {
		t.Fatalf("tee file is not the full input (got %d bytes, want %d)", len(full), len(in))
	}
	if !strings.Contains(out, "(full: "+teePath+")") {
		t.Fatalf("marker does not reference the tee path:\n%s", out)
	}
}

func TestExecute_TeeOpenFailureReadsNoStdin(t *testing.T) {
	// A missing parent directory fails the open on every OS and for every user.
	unopenable := filepath.Join(t.TempDir(), "nope", "full.log")
	stdin := readerFunc(func([]byte) (int, error) {
		t.Error("stdin was read before the --tee file was opened")
		return 0, io.EOF
	})
	code, out, errb := runExecute([]string{"--tee", unopenable}, stdin)
	if code != codeInternal {
		t.Fatalf("exit = %d, want %d", code, codeInternal)
	}
	if out != "" {
		t.Fatalf("nothing was read, so stdout must be empty, got %q", out)
	}
	if !strings.Contains(errb, unopenable) {
		t.Fatalf("diagnostic must name the path, got %q", errb)
	}
}

func TestExecute_TeeWriteFailureKeepsOutput(t *testing.T) {
	// The --tee path is a named pipe whose read end closes while pare reads
	// stdin, so one write succeeds and the next one fails.
	teePath := filepath.Join(t.TempDir(), "full.fifo")
	if err := syscall.Mkfifo(teePath, 0o600); err != nil {
		t.Fatal(err)
	}
	// A raw descriptor: a read that finds nothing returns an error on every OS,
	// where an os.File waits for data on Linux.
	r, err := syscall.Open(teePath, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	const first = "line0000\n"
	breakPipe := readerFunc(func([]byte) (int, error) {
		got := make([]byte, len(first))
		if n, err := syscall.Read(r, got); err != nil || string(got[:max(n, 0)]) != first {
			// r stays open, and the input is smaller than a pipe's buffer: a pare
			// that opens and writes the pipe after this point must not block.
			t.Errorf("--tee received %q (%v) while stdin was open, want %q", got[:max(n, 0)], err, first)
			return 0, io.EOF
		}
		syscall.Close(r)
		return 0, io.EOF
	})
	stdin := io.MultiReader(strings.NewReader(first), breakPipe, strings.NewReader(numbered(200)))

	code, out, errb := runExecute([]string{"--budget-bytes", "400", "--tee", teePath}, stdin)
	if code != codeInternal {
		t.Fatalf("exit = %d, want %d", code, codeInternal)
	}
	for _, want := range []string{"line0000", "line0200", "omitted"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stdout must carry the trimmed input, missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "(full:") {
		t.Fatalf("a marker names an incomplete file as the full input:\n%s", out)
	}
	if !strings.Contains(errb, "--tee") {
		t.Fatalf("diagnostic must name --tee, got %q", errb)
	}
}

func TestExecute_StdinErrorKeepsTeeFile(t *testing.T) {
	teePath := filepath.Join(t.TempDir(), "full.log")
	const read = "one\ntwo\n"
	stdin := io.MultiReader(strings.NewReader(read), iotest.ErrReader(errors.New("boom")))
	code, _, errb := runExecute([]string{"--tee", teePath}, stdin)
	if code != codeInternal {
		t.Fatalf("exit = %d, want %d", code, codeInternal)
	}
	if !strings.Contains(errb, "boom") {
		t.Fatalf("diagnostic must carry the read error, got %q", errb)
	}
	got, err := os.ReadFile(teePath)
	if err != nil {
		t.Fatalf("tee file not written: %v", err)
	}
	if string(got) != read {
		t.Fatalf("tee file = %q, want what was read before the error %q", got, read)
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// runExecute goes through execute, where run stops at the command: only here are
// the exit code and the split between stdout and stderr visible.
func runExecute(args []string, stdin io.Reader) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = execute(args, stdin, &out, &errb)
	return code, out.String(), errb.String()
}

func TestExecute_ContractAndExitMapping(t *testing.T) {
	t.Run("valid subcommand exits ok on stdout", func(t *testing.T) {
		code, out, _ := runExecute([]string{"version"}, strings.NewReader(""))
		if code != codeOK {
			t.Fatalf("exit = %d, want %d", code, codeOK)
		}
		if !strings.HasPrefix(out, "pare ") {
			t.Fatalf("version output should go to stdout: %q", out)
		}
	})
	t.Run("validation error -> exit 2, diagnostic on stderr, stdout pure", func(t *testing.T) {
		code, out, errb := runExecute([]string{"--match", "("}, strings.NewReader("data\n"))
		if code != codeUsage {
			t.Fatalf("exit = %d, want %d", code, codeUsage)
		}
		if out != "" {
			t.Fatalf("stdout must stay pure on error, got %q", out)
		}
		if !strings.Contains(errb, "pare:") {
			t.Fatalf("diagnostic must go to stderr, got %q", errb)
		}
	})
	t.Run("unknown flag -> bare cobra error maps to usage", func(t *testing.T) {
		// cobra's own error carries no exit code, so it takes the fallback.
		code, _, errb := runExecute([]string{"--nope"}, strings.NewReader(""))
		if code != codeUsage {
			t.Fatalf("exit = %d, want %d", code, codeUsage)
		}
		if !strings.Contains(errb, "pare:") {
			t.Fatalf("diagnostic must go to stderr, got %q", errb)
		}
	})
}

func TestExecute_ArgumentsAreAnsweredWithThePipe(t *testing.T) {
	// Callers take pare for a command wrapper. Any argument has to be answered
	// with the pipe, also when the wrapped command brings flags of its own: an
	// error about one of those, or pare's own --help or --version with exit 0,
	// would hide that nothing ran.
	for _, args := range [][]string{
		{"--", "swift", "test"},
		{"python3", "-m", "unittest"},
		{"nix", "develop", ".#lint", "--command", "scripts/lint"},
		{"build.log"},
		{"--profile", "test", "swift", "test"},
		{"go", "test", "--help"},
		{"go", "--version"},
		{"two\nlines"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, out, errb := runExecute(args, strings.NewReader("x\n"))
			if code != codeUsage {
				t.Errorf("exit = %d, want %d", code, codeUsage)
			}
			if out != "" {
				t.Errorf("stdout must stay empty, got %q", out)
			}
			if !strings.HasPrefix(errb, "pare: ") || strings.Count(errb, "\n") != 1 {
				t.Errorf("want one stderr line that starts with %q, got %q", "pare: ", errb)
			}
			for _, want := range []string{"some-command 2>&1 | pare", "pare < file"} {
				if !strings.Contains(errb, want) {
					t.Errorf("stderr %q does not name %q", errb, want)
				}
			}
		})
	}

	t.Run("an unknown flag with no argument keeps its own error", func(t *testing.T) {
		code, _, errb := runExecute([]string{"--bogus"}, strings.NewReader(""))
		if want := "pare: unknown flag: --bogus\n"; code != codeUsage || errb != want {
			t.Errorf("got exit %d and %q, want exit %d and %q", code, errb, codeUsage, want)
		}
	})
}

func TestFilter_CustomMatchReplacesDefault(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 200; i++ {
		if i == 100 {
			b.WriteString("here-be-dragons marker line\n")
		} else {
			fmt.Fprintf(&b, "filler %04d\n", i)
		}
	}
	out, err := run([]string{"--budget-bytes", "300", "--head", "2", "--tail", "2", "--context", "0", "--match", "dragons"}, b.String())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "here-be-dragons marker line") {
		t.Fatalf("custom --match line not kept:\n%s", out)
	}
}

func TestFilter_ProfileTestKeepsAssertionBlock(t *testing.T) {
	var b strings.Builder
	emit := func(from, to int) {
		for i := from; i <= to; i++ {
			fmt.Fprintf(&b, "=== RUN   TestPass%03d\n--- PASS: TestPass%03d (0.00s)\n", i, i)
		}
	}
	emit(1, 60)
	b.WriteString("--- FAIL: TestBeta (0.00s)\n")
	b.WriteString("    beta_test.go:42: got 3, want 4\n")
	b.WriteString("        values differ at index 0\n")
	emit(61, 120)
	b.WriteString("FAIL\texample/pkg\t0.123s\n")

	out, err := run([]string{"--profile", "test", "--budget-bytes", "600", "--head", "3", "--tail", "3", "--context", "0"}, b.String())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{"beta_test.go:42: got 3, want 4", "values differ at index 0"} {
		if !strings.Contains(out, want) {
			t.Fatalf("--profile test dropped assertion detail %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "TestPass030") {
		t.Fatalf("a middle passing test should be omitted:\n%s", out)
	}
}

func TestFilter_ProfileTestKeepsSwiftXCTestFailure(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 200; i++ {
		if i == 100 {
			b.WriteString("/repo/Tests/FooTests.swift:12: error: -[FooTests testBar] : XCTAssertEqual failed: (\"1\") is not equal to (\"2\")\n")
		} else {
			fmt.Fprintf(&b, "Test Case '-[FooTests testPass%03d]' passed (0.001 seconds).\n", i)
		}
	}
	out, err := run([]string{"--profile", "test", "--budget-bytes", "800", "--head", "2", "--tail", "2", "--context", "0"}, b.String())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "XCTAssertEqual failed") {
		t.Fatalf("--profile test dropped the XCTest failure line:\n%s", out)
	}
	if strings.Contains(out, "testPass050") {
		t.Fatalf("a passing case should be omitted:\n%s", out)
	}
}

func TestResolveOptions(t *testing.T) {
	defaults := filterConfig{budgetBytes: 8192, head: 15, tail: 15, context: 2}
	with := func(mut func(c *filterConfig)) filterConfig { c := defaults; mut(&c); return c }
	cases := []struct {
		name     string
		cfg      filterConfig
		wantErr  string // substring of the usage error; "" means success
		wantPats []string
		wantExt  budget.Extent
	}{
		{name: "generic defaults", cfg: defaults, wantPats: []string{budget.DefaultPattern}, wantExt: budget.ExtentLine},
		{name: "profile test", cfg: with(func(c *filterConfig) { c.profile = "test" }), wantPats: []string{budget.TestPattern}, wantExt: budget.ExtentBlock},
		{name: "profile test keeps block extent under explicit match", cfg: with(func(c *filterConfig) { c.profile = "test"; c.match = []string{"MYTOKEN"} }), wantPats: []string{"MYTOKEN"}, wantExt: budget.ExtentBlock},
		{name: "several matches are all compiled", cfg: with(func(c *filterConfig) { c.match = []string{"ALPHA", "OMEGA"} }), wantPats: []string{"ALPHA", "OMEGA"}, wantExt: budget.ExtentLine},
		{name: "negative budget", cfg: with(func(c *filterConfig) { c.budgetBytes = -1 }), wantErr: "must be >= 0"},
		{name: "negative head", cfg: with(func(c *filterConfig) { c.head = -1 }), wantErr: "must be >= 0"},
		{name: "negative tail", cfg: with(func(c *filterConfig) { c.tail = -1 }), wantErr: "must be >= 0"},
		{name: "negative context", cfg: with(func(c *filterConfig) { c.context = -1 }), wantErr: "must be >= 0"},
		{name: "invalid regex", cfg: with(func(c *filterConfig) { c.match = []string{"("} }), wantErr: `invalid --match regex "("`},
		{name: "unknown profile lists the registry", cfg: with(func(c *filterConfig) { c.profile = "nope" }), wantErr: `unknown --profile "nope" (known: ` + strings.Join(budget.ProfileNames(), ", ") + ")"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts, err := resolveOptions(tc.cfg)
			if tc.wantErr != "" {
				assertExitCode(t, err, codeUsage)
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %q does not contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if opts.BudgetBytes != tc.cfg.budgetBytes || opts.Head != tc.cfg.head || opts.Tail != tc.cfg.tail || opts.Context != tc.cfg.context || opts.TeePath != tc.cfg.tee {
				t.Fatalf("numeric/tee fields not carried over: %+v from %+v", opts, tc.cfg)
			}
			if opts.Extent != tc.wantExt {
				t.Fatalf("extent = %v, want %v", opts.Extent, tc.wantExt)
			}
			var got []string
			for _, re := range opts.Matchers {
				got = append(got, re.String())
			}
			if strings.Join(got, "\x00") != strings.Join(tc.wantPats, "\x00") {
				t.Fatalf("matchers = %q, want %q", got, tc.wantPats)
			}
		})
	}
}

func TestHelp_ReportsBudgetDefaultsAndProfiles(t *testing.T) {
	// --help is the contract, so a literal default in a flag definition would
	// let it drift from what the core does.
	out, err := run([]string{"--help"}, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	d := budget.Defaults()
	for _, want := range []string{
		fmt.Sprintf("--budget-bytes int .*(default %d)", d.BudgetBytes),
		fmt.Sprintf("--head int .*(default %d)", d.Head),
		fmt.Sprintf("--tail int .*(default %d)", d.Tail),
		fmt.Sprintf("--context int .*(default %d)", d.Context),
		"--profile string .*extraction profile: " + budget.ProfileHelp(),
		"an error line is a line that matches:\n  " + budget.DefaultPattern + "\n",
		fmt.Sprintf("a line longer than 1/%d of the budget and than %d bytes", budget.LineShare, budget.MinLineBytes),
		fmt.Sprintf("the first and last %d lines are always kept", budget.FloorLines),
		fmt.Sprintf("never exceeds a budget of %d bytes or more", budget.CeilingHoldsFrom),
	} {
		// cobra pads flag columns; `.*` in want survives QuoteMeta as a wildcard.
		re := regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(want), `\.\*`, `.*`))
		if !re.MatchString(out) {
			t.Fatalf("--help missing %q:\n%s", want, out)
		}
	}
}

func TestFilter_ProfileTestBlockExtentAppliesToCustomMatch(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&b, "pass line %02d\n", i)
	}
	b.WriteString("MYTOKEN header line\n")
	b.WriteString("    indented body under my token\n")
	b.WriteString("    second indented body line\n")
	for i := 41; i <= 80; i++ {
		fmt.Fprintf(&b, "pass line %02d\n", i)
	}
	out, err := run([]string{"--profile", "test", "--match", "MYTOKEN", "--budget-bytes", "400", "--head", "1", "--tail", "1", "--context", "0"}, b.String())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "second indented body line") {
		t.Fatalf("block extent should apply around a custom --match under --profile test:\n%s", out)
	}
	if strings.Contains(out, "pass line 20") {
		t.Fatalf("a middle pass line should be omitted:\n%s", out)
	}
}

func TestVersion_JSON(t *testing.T) {
	out, err := run([]string{"version", "--json"}, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var info struct {
		Version string `json:"version"`
		Go      string `json:"go"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &info); err != nil {
		t.Fatalf("version --json is not valid JSON: %v\n%s", err, out)
	}
	if info.Version == "" || info.Go == "" {
		t.Fatalf("version JSON missing fields: %s", out)
	}
}

func TestVersion_Human(t *testing.T) {
	out, err := run([]string{"version"}, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(out, "pare ") {
		t.Fatalf("human version should start with 'pare ': %q", out)
	}
}

func TestVersionFlag(t *testing.T) {
	out, err := run([]string{"--version"}, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(out, "pare ") {
		t.Fatalf("--version should print 'pare ...': %q", out)
	}
}

func assertExitCode(t *testing.T, err error, want int) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error with exit code %d, got nil", want)
	}
	var ee *exitError
	if !errors.As(err, &ee) {
		t.Fatalf("error is not an *exitError: %v", err)
	}
	if ee.code != want {
		t.Fatalf("exit code = %d, want %d (err: %v)", ee.code, want, err)
	}
}
