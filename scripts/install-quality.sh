#!/bin/sh
# Pin tool versions outside the application module.
set -eu
export GOWORK=off
export GOBIN="$(go env GOMOD | sed 's/go.mod$//').cache/tools"
go install golang.org/x/tools/cmd/goimports@v0.45.0
go install golang.org/x/vuln/cmd/govulncheck@v1.3.0
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2
pre-commit validate-config
