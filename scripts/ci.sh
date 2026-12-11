#!/usr/bin/env bash
# CI entry point for moo-monitor-go. Runs identically on a laptop and in CI.
# Keep it boring: format gate, build, vet, tests. No network beyond module cache.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

# A workspace file in a parent checkout would silently inject local replace
# directives, so every check runs against the published module versions.
export GOWORK=off
export GOTOOLCHAIN=local

echo "== toolchain =="
go version

echo "== gofmt =="
unformatted="$(gofmt -l . | grep -v '^vendor/' || true)"
if [ -n "$unformatted" ]; then
  printf '%s\n' "$unformatted"
  echo "gofmt: the files above are not formatted" >&2
  exit 1
fi

echo "== go build =="
go build ./...

echo "== go vet =="
go vet ./...

echo "== go test =="
go test ./... -count=1

echo "ci moo-monitor-go: ok"
