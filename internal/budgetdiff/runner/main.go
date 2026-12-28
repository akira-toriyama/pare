// Command runner cuts logs with the internal/budget it is built with. budgetdiff
// embeds this file and builds it once in the tree of each commit it compares, so it
// uses only the part of budget that each of those commits has.
//
// The argument is a --profile value. The logs come on stdin and the outputs go to
// stdout, one gob value of type []byte each, in the same order.
package main

import (
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"

	"github.com/akira-toriyama/pare/v2/internal/budget"
)

func main() {
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "runner: "+err.Error())
		os.Exit(1)
	}
}

// run sets the options that internal/cli resolves for a call with no other flag.
func run(profile string) error {
	p, ok := budget.LookupProfile(profile)
	if !ok {
		return fmt.Errorf("unknown profile %q", profile)
	}
	opts := budget.Defaults()
	opts.Matchers = []*regexp.Regexp{regexp.MustCompile(p.Pattern)}
	opts.Extent = p.Extent

	in, out := gob.NewDecoder(os.Stdin), gob.NewEncoder(os.Stdout)
	for {
		var input []byte
		if err := in.Decode(&input); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if err := out.Encode(budget.Pare(input, opts).Output); err != nil {
			return err
		}
	}
}
