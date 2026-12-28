#!/bin/sh
# check.sh — the local verification, runnable by you or by Claude Code with no
# TTY. Mirrors these checks of CI: build.yml → shared go-ci reusable (module
# hygiene / build / vet / race-test / lint), plus docs guard, smoke, govulncheck.
# It does not run Vale, which CI runs on the Markdown files: after a change to
# one, run `vale .` too. Like CI, it leaves GOTOOLCHAIN unset so go honors
# go.mod's `toolchain` line.
set -eu
cd "$(dirname "$0")/.."

echo "→ module hygiene (go mod tidy -diff + verify)"
go mod tidy -diff
go mod verify

echo "→ go build"
go build ./...

echo "→ go vet"
go vet ./...

echo "→ go test -race (+ coverage)"
go test -race -covermode=atomic -coverprofile=coverage.out ./...
go tool cover -func=coverage.out | tail -1

echo "→ docs guard (README version-agnostic)"
sh scripts/check-docs.sh

if command -v golangci-lint >/dev/null 2>&1; then
  echo "→ golangci-lint"
  golangci-lint run ./...
else
  echo "→ golangci-lint (skipped — not installed; CI runs it)"
fi

if command -v govulncheck >/dev/null 2>&1; then
  echo "→ govulncheck"
  govulncheck ./...
else
  echo "→ govulncheck (skipped — not installed; CI runs it)"
fi

echo "→ build binary for live checks"
go build -o bin/pare ./cmd/pare
BIN="$(pwd)/bin/pare"

if command -v govulncheck >/dev/null 2>&1; then
  echo "→ govulncheck -mode binary (shipped artifact)"
  govulncheck -mode binary "$BIN"
fi

echo "→ smoke: version / passthrough / buried-error survives a small budget"
sh scripts/smoke.sh "$BIN"
echo "✓ all checks passed"
