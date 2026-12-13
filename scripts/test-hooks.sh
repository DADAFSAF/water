#!/bin/sh
# Standalone hook smoke test. All refs and the index belong to a temporary repository.
set -eu
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
cp -R .githooks scripts "$tmp/"
export PATH="$PWD/.cache/tools:$PATH"
cp .golangci.yml .pre-commit-config.yaml .gitattributes "$tmp/"
(
  cd "$tmp"
  git init -q
  git config core.hooksPath .githooks
  git config user.email test@example.invalid
  git config user.name WaterTest
  chmod +x .githooks/*
  printf 'module example.org/fixture\n\ngo 1.26.10\n' >go.mod
  printf 'package fixture\n\n// Value is the valid hook fixture.\nfunc Value() int { return 1 }\n' >sample.go
  git add .
  git hook run pre-commit
  tree=$(git write-tree)
  good=$(git commit-tree "$tree" -m 'valid fixture')
  printf 'package fixture;func bad(){}\n' >sample.go
  git add sample.go
  bad=$(git commit-tree "$(git write-tree)" -m 'bad fixture')
  git restore --source="$good" --worktree sample.go
  reject() {
    if "$@"; then echo "Expected rejection: $*" >&2; exit 1; fi
  }
  reject git hook run pre-commit
  git read-tree "$good"
  echo dummy >.env
  git add -f .env
  reject git hook run pre-commit
  git read-tree "$good"
  echo update >message
  reject git hook run commit-msg -- message
  echo 'Preserve observation order at equal timestamps' >message
  git hook run commit-msg -- message
  zero=0000000000000000000000000000000000000000
  echo "refs/heads/demo $bad refs/heads/demo $zero" >refs
  reject git hook run --to-stdin=refs pre-push
  echo "refs/heads/demo $good refs/heads/demo $zero" >refs
  git hook run --to-stdin=refs pre-push
  echo "Hook smoke tests passed"
)
