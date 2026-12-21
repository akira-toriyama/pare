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

	"github.com/akira-toriyama/pare/internal/budget"
	"github.com/akira-toriyama/pare/internal/version"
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
			"`| tail` would throw away. Gaps are shown as `[... N lines omitted ...]`.\n\n" +
			"Use pare on a log: the output of a build, a test run or a CI job. Do not use\n" +
			"it on text that is read in full, such as a diff, a file or a `--help` page.\n" +
			"pare cuts lines from such text, and the reader has to fetch them again.\n\n" +
			"pare is a filter: it never sees the producer's exit status, so pipe stderr in\n" +
			"with `2>&1` and use `set -o pipefail` if the upstream exit code matters.\n\n" +
			"Without --match and --profile, an error line is a line that matches:\n" +
			"  " + budget.DefaultPattern + "\n\n" +
			fmt.Sprintf("Exit codes: %d pare ran, whatever the producer's result was · %d usage (an\n"+
				"unknown flag, a negative number, an invalid --match regex, an unknown\n"+
				"--profile) · %d I/O (stdin could not be read, or stdout or the --tee file\n"+
				"could not be written). An error is one line on stderr; stdout carries only\n"+
				"the trimmed text.", codeOK, codeUsage, codeInternal),
		Example: "  # keep a build's errors visible instead of a blind tail\n" +
			"  npm run build 2>&1 | pare\n\n" +
			"  # test runs: keep the whole failing assertion block, collapse passes\n" +
			"  go test -v ./... 2>&1 | pare --profile test\n\n" +
			"  # tighter budget, capture the full log, add an extra matcher\n" +
			"  make 2>&1 | pare --budget-bytes 4096 --tee /tmp/build.log --match WARN\n\n" +
			"  # keep upstream failure visible to the shell\n" +
			"  set -o pipefail; go test ./... 2>&1 | pare",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runFilter(cmd, cfg)
		},
	}

	d := budget.Defaults()
	root.Flags().IntVar(&cfg.budgetBytes, "budget-bytes", d.BudgetBytes, "byte ceiling for the output (0 disables the budget)")
	root.Flags().IntVar(&cfg.head, "head", d.Head, "lines to always keep from the top")
	root.Flags().IntVar(&cfg.tail, "tail", d.Tail, "lines to always keep from the bottom")
	root.Flags().IntVar(&cfg.context, "context", d.Context, "lines of context to keep around each matched line")
	root.Flags().StringArrayVar(&cfg.match, "match", nil, "error-line regex in RE2 syntax (repeatable); replaces the built-in pattern")
	root.Flags().StringVar(&cfg.profile, "profile", "", "extraction profile: "+budget.ProfileHelp())
	root.Flags().StringVar(&cfg.tee, "tee", "", "write the full, untruncated input to this file and reference it in markers")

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

// runFilter resolves the options before it reads, so a bad flag fails at once
// and not after the producer has finished.
func runFilter(cmd *cobra.Command, cfg filterConfig) error {
	opts, err := resolveOptions(cfg)
	if err != nil {
		return err
	}

	input, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return internalErr("reading stdin: %v", err)
	}

	if opts.TeePath != "" {
		if err := os.WriteFile(opts.TeePath, input, 0o644); err != nil {
			return internalErr("writing --tee file %q: %v", opts.TeePath, err)
		}
	}

	res := budget.Pare(input, opts)
	if _, err := cmd.OutOrStdout().Write(res.Output); err != nil {
		return internalErr("writing stdout: %v", err)
	}
	return nil
}
