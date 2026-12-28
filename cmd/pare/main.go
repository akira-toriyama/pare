// Command pare trims command output to a byte budget while keeping the head,
// the tail, and error lines with surrounding context — the middle a blind
// `| tail` throws away. It is a composable pipe filter for AI coding agents.
//
// `pare --help` is the contract for its behavior, exit codes included.
package main

import (
	"os"

	"github.com/akira-toriyama/pare/v2/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
