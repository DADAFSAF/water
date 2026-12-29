#Requires -Version 7.3
# Exercise the same pinned modules and build entry point as the release binary.
[CmdletBinding()]
param(
    [ValidateSet('Check','Integration','Trace','Snapshot','Isolation','Build')][string]$Mode = 'Check',
    [string]$OutputFile
)

$ErrorActionPreference = 'Stop'
if ($Mode -in 'Integration','Trace','Snapshot','Isolation' -and !$env:WATER_TEST_DSN) {
    throw 'Set WATER_TEST_DSN for the isolated water_test database.'
}
if ($Mode -eq 'Build') {
    if (!$OutputFile -or (Test-Path -LiteralPath $OutputFile)) { throw 'Supply a new output file.' }
    $OutputFile = [IO.Path]::GetFullPath($OutputFile,(Get-Location).Path)
}
$originalWork = $env:GOWORK
Push-Location -LiteralPath (Join-Path $PSScriptRoot '..')
try {
    $env:GOWORK = 'off'
    switch ($Mode) {
        'Check' { go test -mod=readonly -count=1 -run '^TestGateway(Startup|Boundary|Payload|Receipts|OptionalResult|WrappedExtension|IncompatibleRegistration)$' ./cmd/waterd }
        'Integration' { go test -mod=readonly -count=1 -timeout=120s -tags=integration -run '^TestGatewayRelease$' ./tests/integration }
        'Trace' { go test -mod=readonly -count=1 -timeout=120s -tags=integration -run '^TestGatewayTraceRecovery$' ./tests/integration }
        'Snapshot' { go test -mod=readonly -count=1 -timeout=120s -tags=integration -run '^TestGateway(SnapshotRead|InputRecovery)$' ./tests/integration }
        'Isolation' { go test -mod=readonly -count=1 -timeout=120s -tags=integration -run '^TestGatewaySourceIsolation$' ./tests/integration }
        'Build' { go build -mod=readonly -trimpath -o $OutputFile ./cmd/waterd }
    }
    if ($LASTEXITCODE) { throw "MCP $Mode failed ($LASTEXITCODE)" }
} finally {
    $env:GOWORK = $originalWork
    Pop-Location
}
