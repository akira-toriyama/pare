package budget

import "strings"

// TestPattern matches the failure anchors of common test runners. Unlike
// DefaultPattern it keys off line structure and not the word "error", because the
// names and the log lines of passing tests often contain that word.
const TestPattern = `^\s*--- FAIL:` + // Go (sub)test failure header
	`|^FAIL\b` + //             Go package summary + bare FAIL
	`|^panic:` + //             Go / runtime panic
	`|^\s*[✘✗●✕×]` + //         Swift Testing / jest / vitest fail marks
	`|: error:` + //            XCTest, clang/gcc: "file:line: error:"
	`|^FAILED\b` + //           pytest short-summary line
	`|^E {2,}` + //             pytest error-detail lines ("E   assert ...")
	`|\.\w+:\d+:\d+:` //        Go build / file:line:col diagnostics

// Profile preselects the matcher and the Extent for one kind of input. The table
// lives here and not in the CLI because the extent belongs to the pattern: which
// lines carry a failure's detail depends on what the pattern anchors on. A profile never changes the budget policy, only which lines
// are selected.
type Profile struct {
	Name    string // flag value; "" is the generic profile
	Doc     string // one clause for --help, after the quoted name
	Pattern string // matcher used when the caller supplies none
	Extent  Extent
}

// profiles is in help order. The generic profile is unnamed so that a caller
// passing no profile lands on it.
var profiles = []Profile{
	{Name: "", Pattern: DefaultPattern, Extent: ExtentLine},
	{
		Name:    "test",
		Doc:     "tunes matching for test-runner failures and keeps the whole indented assertion block",
		Pattern: TestPattern,
		Extent:  ExtentBlock,
	},
}

func LookupProfile(name string) (Profile, bool) {
	for _, p := range profiles {
		if p.Name == name {
			return p, true
		}
	}
	return Profile{}, false
}

// ProfileNames leaves the generic profile out: it has no name to pass.
func ProfileNames() []string {
	names := make([]string, 0, len(profiles))
	for _, p := range profiles {
		if p.Name != "" {
			names = append(names, p.Name)
		}
	}
	return names
}

// ProfileHelp is the flag's usage text, built from the table so that the two
// cannot disagree.
func ProfileHelp() string {
	var parts []string
	for _, p := range profiles {
		if p.Name != "" {
			parts = append(parts, "'"+p.Name+"' "+p.Doc)
		}
	}
	return strings.Join(parts, "; ") + "; empty = generic"
}
