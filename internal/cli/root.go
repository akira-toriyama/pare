// Package cli is pare's cobra adapter. It owns the streams and the exit codes and
// holds no truncation logic: that belongs in internal/budget, which does no I/O.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/akira-toriyama/pare/v2/internal/budget"
	"github.com/akira-toriyama/pare/v2/internal/version"
	"github.com/spf13/cobra"
)

// The exit codes --help states. There is none for a failed producer: pare is a
// filter and never sees that exit status.
const (
	codeOK       = 0
	codeUsage    = 2
	codeInternal = 3
)

type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func usageErr(format string, a ...any) error {
	return &exitError{code: codeUsage, err: fmt.Errorf(format, a...)}
}

func internalErr(format string, a ...any) error {
	return &exitError{code: codeInternal, err: fmt.Errorf(format, a...)}
}

// Execute runs pare on the process streams. execute takes them as parameters so
// that the exit-code mapping is testable without swapping os.*.
func Execute() int {
	return execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
}

func execute(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	root := newRootCmd()
	root.SetArgs(args)
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	err := root.Execute()
	if err == nil {
		return codeOK
	}
	fmt.Fprintln(stderr, "pare: "+err.Error())
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	// A bare error here is a cobra flag/usage problem → usage by contract.
	return codeUsage
}

func newRootCmd() *cobra.Command {
	var cfg filterConfig

	root := &cobra.Command{
		Use:   "pare",
		Short: "Trim command output to a byte budget, keeping head, tail, and error lines",
		Long: "pare — context-budget-aware output truncation for AI coding agents.\n\n" +
			"Reads stdin and writes a trimmed version to stdout that fits within a byte\n" +
			"budget, keeping the first lines (head), the last lines (tail), and any lines\n" +
			"matching error patterns (with surrounding context) — the middle a blind\n" +
			"`| tail` would throw away. Gaps are shown as `[... N lines omitted ...]`.\n" +
			"Input that fits the budget is printed unchanged.\n\n" +
			fmt.Sprintf("Over the budget, a line longer than 1/%d of the budget and than %d bytes is cut.\n"+
				"It keeps its start, its end and the text around its first error match, and each\n"+
				"gap in it is shown as `[... N bytes omitted ...]`. If the output is still over\n"+
				"the budget, the context goes first, then the latest error lines, then lines of\n"+
				"the head and the tail. The first error line that the head and the tail do not\n"+
				"show goes last: it is dropped only if it does not fit beside the error lines\n"+
				"before it and a head and a tail of %d lines each. To make room for it, the head\n"+
				"gives up lines before the tail gives up an error line.\n\n",
				budget.LineShare, budget.MinLineBytes, budget.FloorLines) +
			fmt.Sprintf("The output never exceeds a budget of %d bytes or more. It can exceed a smaller\n"+
				"one, because the first and last %d lines are always kept (fewer if --head or\n"+
				"--tail is lower). A long --tee path raises that number and the length at which\n"+
				"a line is cut, because each marker names the file.\n\n", budget.CeilingHoldsFrom, budget.FloorLines) +
			"Use pare on a log: the output of a build, a test run or a CI job. Do not use\n" +
			"it on text that is read in full, such as a diff, a file or a `--help` page.\n" +
			"pare cuts lines from such text, and the reader has to fetch them again.\n\n" +
			"pare is a filter: it takes no arguments, starts no command and opens no input\n" +
			"file. It never sees the producer's exit status, so pipe stderr in with `2>&1`\n" +
			"and use `set -o pipefail` if the upstream exit code matters.\n\n" +
			"Without --match and --profile, an error line is a line that matches:\n" +
			"  " + budget.DefaultPattern + "\n\n" +
			fmt.Sprintf("--tee opens its file before pare reads stdin, and empties a file that is\n"+
				"already there. If the file cannot be opened, pare exits %[1]d and reads nothing.\n"+
				"The input is written as it arrives: if pare is stopped, the file holds the\n"+
				"input read so far. If a write fails, pare still prints the trimmed text,\n"+
				"names no file in the markers, and exits %[1]d.\n\n", codeInternal) +
			fmt.Sprintf("Exit codes: %d pare ran, whatever the producer's result was · %d usage (an\n"+
				"argument, an unknown flag, a negative number, an invalid --match regex, an\n"+
				"unknown --profile) · %d I/O (stdin could not be read, stdout could not be\n"+
				"written, or the --tee file could not be opened or written). An error is one\n"+
				"line on stderr; stdout carries only the trimmed text.", codeOK, codeUsage, codeInternal),
		Example: "  # keep a build's errors visible instead of a blind tail\n" +
			"  npm run build 2>&1 | pare\n\n" +
			"  # test runs: keep the whole failing assertion block, collapse passes\n" +
			"  go test -v ./... 2>&1 | pare --profile test\n\n" +
			"  # tighter budget, capture the full log, replace the error pattern\n" +
			"  make 2>&1 | pare --budget-bytes 4096 --tee /tmp/build.log --match WARN\n\n" +
			"  # keep upstream failure visible to the shell\n" +
			"  set -o pipefail; go test ./... 2>&1 | pare",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageErr("unexpected argument %q: pare takes no arguments and reads stdin; use `some-command 2>&1 | pare` or `pare < file`", args[0])
			}
			return nil
		},
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runFilter(cmd, cfg)
		},
	}

	// In `pare go test --help` the flag belongs to the wrapped command. Read as
	// pare's own, it would fail as unknown or print pare's help with exit 0, and
	// Args would never see the arguments.
	root.Flags().SetInterspersed(false)

	d := budget.Defaults()
	root.Flags().IntVar(&cfg.budgetBytes, "budget-bytes", d.BudgetBytes, "byte ceiling for the output (0 disables the budget)")
	root.Flags().IntVar(&cfg.head, "head", d.Head, fmt.Sprintf("lines to keep from the top; a short budget lowers this, to %d at the least", budget.FloorLines))
	root.Flags().IntVar(&cfg.tail, "tail", d.Tail, fmt.Sprintf("lines to keep from the bottom; a short budget lowers this, to %d at the least", budget.FloorLines))
	root.Flags().IntVar(&cfg.context, "context", d.Context, "lines of context to keep around each matched line")
	root.Flags().StringArrayVar(&cfg.match, "match", nil, "error-line regex in RE2 syntax (repeatable); replaces the built-in pattern")
	root.Flags().StringVar(&cfg.profile, "profile", "", "extraction profile: "+budget.ProfileHelp())
	root.Flags().StringVar(&cfg.tee, "tee", "", "write the full, untruncated input to this file as it arrives, and name the file in markers")

	root.Version = version.Get().Human()
	root.SetVersionTemplate("pare {{.Version}}\n")

	root.AddCommand(newVersionCmd())
	return root
}

type filterConfig struct {
	budgetBytes int
	head        int
	tail        int
	context     int
	match       []string
	profile     string
	tee         string
}

// resolveOptions is apart from runFilter so that validation is testable without a
// stdin. Every error it returns is a usageErr.
func resolveOptions(cfg filterConfig) (budget.Options, error) {
	if cfg.budgetBytes < 0 || cfg.head < 0 || cfg.tail < 0 || cfg.context < 0 {
		return budget.Options{}, usageErr("--budget-bytes, --head, --tail and --context must be >= 0")
	}

	// --match replaces the profile's pattern but not its extent: a caller who
	// names their own failure line still wants the block under it.
	prof, ok := budget.LookupProfile(cfg.profile)
	if !ok {
		return budget.Options{}, usageErr("unknown --profile %q (known: %s)", cfg.profile, strings.Join(budget.ProfileNames(), ", "))
	}

	patterns := cfg.match
	if len(patterns) == 0 {
		patterns = []string{prof.Pattern}
	}
	matchers := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return budget.Options{}, usageErr("invalid --match regex %q: %v", p, err)
		}
		matchers = append(matchers, re)
	}

	return budget.Options{
		BudgetBytes: cfg.budgetBytes,
		Head:        cfg.head,
		Tail:        cfg.tail,
		Context:     cfg.context,
		Matchers:    matchers,
		Extent:      prof.Extent,
		TeePath:     cfg.tee,
	}, nil
}

// runFilter resolves the options and opens the --tee file before it reads, so a
// bad flag or path fails at once and not after the producer has finished. The
// options come first: a usage error must not empty an existing --tee file.
func runFilter(cmd *cobra.Command, cfg filterConfig) error {
	opts, err := resolveOptions(cfg)
	if err != nil {
		return err
	}

	stdin := cmd.InOrStdin()
	tee := &teeFile{}
	if opts.TeePath != "" {
		if tee.f, err = os.OpenFile(opts.TeePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644); err != nil {
			return internalErr("opening the --tee file: %v", err)
		}
		stdin = io.TeeReader(stdin, tee)
	}

	input, err := io.ReadAll(stdin)
	teeErr := tee.close()
	if err != nil {
		return internalErr("reading stdin: %v", err)
	}
	if teeErr != nil {
		opts.TeePath = "" // a marker must not call an incomplete file the full input
	}

	res := budget.Pare(input, opts)
	if _, err := cmd.OutOrStdout().Write(res.Output); err != nil {
		return internalErr("writing stdout: %v", err)
	}
	if teeErr != nil {
		return internalErr("the --tee file is incomplete: %v", teeErr)
	}
	return nil
}

// teeFile receives stdin while it is read. Write reports success after a failed
// write and leaves the error to close: an error from Write would end the read
// and lose the rest of the producer's output.
type teeFile struct {
	f   *os.File // nil without --tee
	err error
}

func (t *teeFile) Write(p []byte) (int, error) {
	if t.err == nil {
		_, t.err = t.f.Write(p)
	}
	return len(p), nil
}

func (t *teeFile) close() error {
	if t.f == nil {
		return nil
	}
	if err := t.f.Close(); t.err == nil {
		t.err = err
	}
	return t.err
}
