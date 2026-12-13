#!/bin/sh
# Export only the Git index or the exact ref tip, never unstaged files.
set -eu
export PATH="$PWD/.cache/tools:$PATH"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
mkdir "$tmp/tree"
if [ "$1" = push ]; then
  export WATER_REPORT_DIR="$PWD/reports/go/$2"
  export GIT_INDEX_FILE="$tmp/index"
  git read-tree "$2"
fi
git checkout-index --all --prefix="$tmp/tree/"
(
  unset $(git rev-parse --local-env-vars)
  cd "$tmp/tree"
  test -f go.mod || { echo 'Water: snapshot missing go.mod' >&2; exit 1; }
  git init -q
  git -c core.autocrlf=false add -f .
  sh scripts/quality.sh "$1-snapshot"
)
