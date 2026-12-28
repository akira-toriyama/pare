package main

import (
	"crypto/sha256"
	"encoding/hex"
	"math/rand"
	"regexp"
	"strings"
	"testing"

	"github.com/akira-toriyama/pare/v2/internal/budget"
)

func TestKinds_GenerateTheSameLogsOnEveryRun(t *testing.T) {
	// Two people compare the same numbers only if their logs are the same bytes. A
	// change to the logs is allowed, and makes the table in docs/algorithm.md stale.
	const want = "a7eb7440e2b6559d0878047c491403f838cbcd6a7b06d1ed976c7c0e446b2265"
	h := sha256.New()
	for _, k := range kinds {
		r := rand.New(rand.NewSource(seed))
		for range 50 {
			l := k.generate(r)
			h.Write(l.bytes())
		}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		t.Fatalf("the logs have the hash %s, want %s: run budgetdiff again and update the table in docs/algorithm.md", got, want)
	}
}

func TestKinds_MarkTheLinesTheMatcherHits(t *testing.T) {
	// A line that is marked and does not match would count as an error line that no
	// version of pare can keep. Two kinds of line match and are not marked, because
	// they do not say which test failed: the summary of a test run, and a logged line
	// with a diagnostic.
	for _, k := range kinds {
		p, ok := budget.LookupProfile(k.profile)
		if !ok {
			t.Fatalf("%s: unknown profile %q", k.name, k.profile)
		}
		re := regexp.MustCompile(p.Pattern)
		r := rand.New(rand.NewSource(seed))
		for range 5 {
			l := k.generate(r)
			marked := 0
			for i, ln := range l.lines {
				if l.isError[i] {
					marked++
				}
				unmarked := k.profile == "test" && (strings.HasPrefix(ln, "FAIL") || strings.Contains(ln, diagnostic))
				if want := l.isError[i] || unmarked; re.MatchString(ln) != want || (l.isError[i] && unmarked) {
					t.Fatalf("%s: isError is %v for %q", k.name, l.isError[i], ln)
				}
			}
			if marked == 0 {
				t.Fatalf("%s: a log has no error line", k.name)
			}
		}
	}
}

func TestTally_Count(t *testing.T) {
	// Lines 2 and 4 are the error lines. The log has equal lines, and one that is cut.
	l := logText{lines: []string{"a", "E1", "a", "E2 long", "a", "a"}, isError: []bool{false, true, false, true, false, false}}
	const whole = "a\nE1\na\nE2 long\na\na\n"
	for _, tc := range []struct {
		name, oldOut, newOut string
		want                 tally
	}{
		{"neither version cuts the log", whole, whole, tally{}},
		{"same output", "a\n[... 5 lines omitted ...]\n", "a\n[... 5 lines omitted ...]\n", tally{cut: 1, noneOld: 1, noneNew: 1, someOld: 1, someNew: 1}},
		{"an error line more", "a\n[... 4 lines omitted ...]\na\n", "a\nE1\n[... 3 lines omitted ...]\na\n", tally{cut: 1, differ: 1, noneOld: 1, someOld: 1, someNew: 1, more: 1}},
		{"an error line for another", "[... 1 line omitted ...]\nE1\n[... 4 lines omitted ...]\n", "[... 3 lines omitted ...]\nE2[... 5 bytes omitted ...]\n[... 2 lines omitted ...]\n", tally{cut: 1, differ: 1, someOld: 1, someNew: 1}},
		{"every error line for one", "a\nE1\n[... 4 lines omitted ...]\n", "a\nE1\na\nE2 long\n[... 2 lines omitted ...]\n", tally{cut: 1, differ: 1, someOld: 1, more: 1}},
		{"an error line less", whole, "a\nE1\na\n[... 1 line omitted ...]\na\na\n", tally{cut: 1, differ: 1, someNew: 1, fewer: 1, onlyLost: 1}},
		{"another line less", whole, "a\nE1\na\nE2 long\na\n[... 1 line omitted ...]\n", tally{cut: 1, differ: 1, onlyLost: 1}},
		{"the same lines, one cut shorter", "a\nE1\na\nE2 l[... 3 bytes omitted ...]\na\na\n", "a\nE1\na\nE2[... 5 bytes omitted ...]\na\na\n", tally{cut: 1, differ: 1}},
	} {
		var got tally
		if err := got.count(l, tc.oldOut, tc.newOut); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		} else if got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}

	for _, out := range []string{
		"a\n[... 4 lines omitted ...]\n", // the markers account for 5 of the 6 lines
		"a\n(5 lines omitted)\n",         // a marker keptLines cannot read
		whole + "a\n",                    // a line more than the log has
		"a\n[... 1 line omitted ...]\nE1\n[... 3 lines omitted ...]\n", // E1 is not line 3
	} {
		if err := new(tally).count(l, whole, out); err == nil {
			t.Errorf("no error for an output that the log does not explain: %q", out)
		}
	}
}
