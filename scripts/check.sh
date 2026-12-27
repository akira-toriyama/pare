#!/bin/sh
# check.sh — the full local verification, runnable by you or by Claude Code with
# no TTY. Mirrors what CI enforces (build.yml → shared go-ci reusable: module
# hygiene / build / vet / race-test / lint; plus docs guard, smoke, govulncheck),
# so a green run here means a green CI.
set -eu
cd "$(dirname "$0")/.."
export GOTOOLCHAIN=local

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
  # Each worktree has its own cache. From the default cache, which all worktrees
  # share, golangci-lint 2.12.2 (the one in `nix develop`) repeats the findings
  # of a deleted worktree with the same code, without its //nolint comments.
  # 2.14.0 does not.
  GOLANGCI_LINT_CACHE="$(pwd)/tmp/golangci-lint" golangci-lint run ./...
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
