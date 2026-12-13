#!/bin/sh
# Common local and CI checks. Run from the module root.
set -eu
cd "$(git rev-parse --show-toplevel)"
export GOWORK=off
mode=${1:-push}

stage() {
  label=$1
  shift
  start=$(date +%s)
  status=0
  "$@" || status=$?
  echo "Water: $label elapsed=$(($(date +%s)-start))s exit=$status"
  return "$status"
}
export PATH="$PWD/.cache/tools:$PATH"
case "$mode" in commit|push|ci|push-snapshot|commit-snapshot) ;; *) echo "usage: quality.sh [commit|push|ci]" >&2; exit 2 ;; esac
if [ "$mode" != commit ]; then
  stage static pre-commit run --all-files
  if [ "$mode" = commit-snapshot ]; then exit 0; fi
else
echo "Water: formatting and package boundaries"
bad=$(gofmt -l .)
if [ -n "$bad" ]; then printf 'Run gofmt on:\n%s\n' "$bad" >&2; exit 1; fi
go run -mod=readonly ./scripts/check
bad=$(goimports -l .)
if [ -n "$bad" ]; then printf "Run goimports on:\n%s\n" "$bad" >&2; exit 1; fi
golangci-lint run -j "${WATER_LINT_JOBS:-5}" ./...
exit 0
fi
echo "Water: modules, vet, build and uncached tests"
stage tidy go mod tidy -diff
stage verify go mod verify
stage vet go vet -tags=integration ./...
stage build go build ./...
if [ "$mode" = ci ]; then
  stage vulnerability govulncheck -tags=integration -test ./...
  stage unit sh scripts/test-go.sh unit -race
  stage integration sh scripts/test-go.sh integration -race
else
  stage unit sh scripts/test-go.sh unit
fi
