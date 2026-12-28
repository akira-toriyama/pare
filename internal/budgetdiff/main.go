// Command budgetdiff counts how the output of internal/budget differs between two
// commits, over random logs that are the same on every run:
//
//	go run ./internal/budgetdiff <old commit> <new commit>
//
// It takes commits and not the working tree, so that a table names what it measured.
// The seed, the number of logs and their kinds are fixed in the code: whoever compares
// the same two commits gets the same numbers. docs/algorithm.md explains the table. No
// CI job runs budgetdiff.
package main

import (
	_ "embed"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
)

const (
	seed        = 1
	logsPerKind = 5000
)

//go:embed runner/main.go
var runnerSource []byte

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: go run ./internal/budgetdiff <old commit> <new commit>")
		os.Exit(2)
	}
	if err := compare(os.Stdout, [2]string(os.Args[1:])); err != nil {
		fmt.Fprintln(os.Stderr, "budgetdiff: "+err.Error())
		os.Exit(1)
	}
}

// compare writes the table as Markdown, for a commit message, a pull request or a
// document.
func compare(w io.Writer, commits [2]string) error {
	dir, err := os.MkdirTemp("", "budgetdiff-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	var names, runners [2]string
	for i, c := range commits {
		if names[i], err = command("", "git", "rev-parse", "--verify", "--short=7", c+"^{commit}"); err != nil {
			return fmt.Errorf("%q is not a commit here: %w", c, err)
		}
		if runners[i], err = buildRunner(filepath.Join(dir, strconv.Itoa(i)), names[i]); err != nil {
			return err
		}
	}

	tallies, errs := make([]tally, len(kinds)), make([]error, len(kinds))
	var wg sync.WaitGroup
	slots := make(chan struct{}, max(1, runtime.NumCPU()/2)) // a kind keeps two runners busy
	for i, k := range kinds {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if tallies[i], errs[i] = measure(k, runners[0], runners[1]); errs[i] != nil {
				errs[i] = fmt.Errorf("%s: %w", k.name, errs[i])
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}

	fmt.Fprintf(w, "%s → %s, %d logs of each kind\n\n", names[0], names[1], logsPerKind)
	fmt.Fprintln(w, "| Log | Cut | Differ | No error line | Not every error line | More error lines | Fewer error lines | Only lines lost |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|---|")
	for i, k := range kinds {
		t := tallies[i]
		fmt.Fprintf(w, "| %s | %d | %d | %d → %d | %d → %d | %d | %d | %d |\n",
			k.name, t.cut, t.differ, t.noneOld, t.noneNew, t.someOld, t.someNew, t.more, t.fewer, t.onlyLost)
	}
	return nil
}

// buildRunner builds the runner of this tree with the internal/budget of commit.
// That commit does not need to have budgetdiff.
func buildRunner(dir, commit string) (string, error) {
	src := filepath.Join(dir, "internal", "budgetdiff", "runner")
	if err := os.MkdirAll(src, 0o755); err != nil {
		return "", err
	}
	tar := filepath.Join(dir, "commit.tar")
	if _, err := command("", "git", "archive", "--format=tar", "--output="+tar, commit, "go.mod", "go.sum", "internal/budget"); err != nil {
		return "", err
	}
	if _, err := command(dir, "tar", "-xf", tar); err != nil {
		return "", err
	}
	// The runner imports budget by the module path of this tree. The go.mod of a commit
	// from before a new major version names another path.
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", errors.New("this binary holds no build information, so its module path is not known")
	}
	if _, err := command(dir, "go", "mod", "edit", "-module="+info.Main.Path); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(src, "main.go"), runnerSource, 0o644); err != nil {
		return "", err
	}
	bin := filepath.Join(dir, "runner")
	if _, err := command(dir, "go", "build", "-o", bin, "./internal/budgetdiff/runner"); err != nil {
		return "", fmt.Errorf("the runner does not build with the internal/budget of %s: %w", commit, err)
	}
	return bin, nil
}

// command returns the stdout of a command, and its stderr in the error.
func command(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...) //nolint:gosec // G204: the caller is the developer who typed the arguments
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w\n%s", name, args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// tally is the counts of one row of the table.
type tally struct {
	cut              int // logs that at least one of the two versions cuts
	differ           int // of those: the two outputs differ
	noneOld, noneNew int // no error line is in the output
	someOld, someNew int // at least one error line is not in the output
	more, fewer      int // the new output holds more, or fewer, error lines
	onlyLost         int // the new output holds some of the old output's lines and no other
}

func measure(k kind, oldBin, newBin string) (tally, error) {
	var t tally
	oldRun, err := start(oldBin, k.profile)
	if err != nil {
		return t, err
	}
	defer oldRun.stop()
	newRun, err := start(newBin, k.profile)
	if err != nil {
		return t, err
	}
	defer newRun.stop()

	// Each kind has a source of its own, so that a change to one kind leaves the
	// numbers of the others as they are. math/rand and not v2: Go keeps the values of
	// its seeded source the same from version to version.
	r := rand.New(rand.NewSource(seed))
	for i := range logsPerKind {
		l := k.generate(r)
		input := l.bytes()
		if err := errors.Join(oldRun.send(input), newRun.send(input)); err != nil {
			return t, err
		}
		oldOut, oldErr := oldRun.receive()
		newOut, newErr := newRun.receive()
		if err := errors.Join(oldErr, newErr); err != nil {
			return t, err
		}
		if err := t.count(l, string(oldOut), string(newOut)); err != nil {
			return t, fmt.Errorf("log %d: %w", i, err)
		}
	}
	return t, nil
}

func (t *tally) count(l logText, oldOut, newOut string) error {
	oldKept, err := keptLines(l.lines, oldOut)
	if err != nil {
		return fmt.Errorf("the old output: %w", err)
	}
	newKept, err := keptLines(l.lines, newOut)
	if err != nil {
		return fmt.Errorf("the new output: %w", err)
	}
	if input := string(l.bytes()); oldOut == input && newOut == input {
		return nil
	}
	t.cut++
	if oldOut != newOut {
		t.differ++
	}
	marked, oldErrors, newErrors, lost, gained := 0, 0, 0, 0, 0
	for i := range l.lines {
		if l.isError[i] {
			marked++
		}
		if l.isError[i] && oldKept[i] {
			oldErrors++
		}
		if l.isError[i] && newKept[i] {
			newErrors++
		}
		if oldKept[i] && !newKept[i] {
			lost++
		}
		if newKept[i] && !oldKept[i] {
			gained++
		}
	}
	if oldErrors == 0 {
		t.noneOld++
	}
	if newErrors == 0 {
		t.noneNew++
	}
	if oldErrors < marked {
		t.someOld++
	}
	if newErrors < marked {
		t.someNew++
	}
	if newErrors > oldErrors {
		t.more++
	}
	if newErrors < oldErrors {
		t.fewer++
	}
	if lost > 0 && gained == 0 {
		t.onlyLost++
	}
	return nil
}

var lineMarker = regexp.MustCompile(`^\[\.\.\. (\d+) lines? omitted`)

// keptLines tells for each line of the input whether out holds it. The count in each
// marker gives the place of the lines after it, so a log can hold equal lines. An
// output that the markers do not account for is an error and not a count: it means
// that the marker of that version is one that keptLines cannot read.
func keptLines(input []string, out string) ([]bool, error) {
	kept := make([]bool, len(input))
	i := 0
	for ln := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		if m := lineMarker.FindStringSubmatch(ln); m != nil {
			k, err := strconv.Atoi(m[1])
			if err != nil {
				return nil, err
			}
			i += k
			continue
		}
		// A long line is cut inside, and keeps its start.
		text, _, wasCut := strings.Cut(ln, "[... ")
		if i >= len(input) || !strings.HasPrefix(input[i], text) || (!wasCut && text != input[i]) {
			return nil, fmt.Errorf("line %d of the log is not where the markers put it: %q", i+1, ln)
		}
		kept[i] = true
		i++
	}
	if i != len(input) {
		return nil, fmt.Errorf("the output and its markers stand for %d lines, and the log has %d", i, len(input))
	}
	return kept, nil
}

// process is a runner that is running.
type process struct {
	cmd   *exec.Cmd
	stdin io.Closer
	in    *gob.Encoder
	out   *gob.Decoder
}

func start(bin, profile string) (*process, error) {
	cmd := exec.Command(bin, profile) //nolint:gosec // G204: buildRunner has just built bin
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &process{cmd: cmd, stdin: stdin, in: gob.NewEncoder(stdin), out: gob.NewDecoder(stdout)}, nil
}

func (p *process) send(input []byte) error { return p.in.Encode(input) }

func (p *process) receive() (out []byte, err error) {
	err = p.out.Decode(&out)
	return out, err
}

// stop ends the runner. Every output has been read by then, or an error is on its way
// to the user, so the exit status adds nothing.
func (p *process) stop() {
	_ = p.stdin.Close()
	_ = p.cmd.Wait()
}
