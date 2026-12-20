#requires -Version 7.2
# Local caller tool. Never take a server URL, credentials or executable from a snapshot.
[CmdletBinding(DefaultParameterSetName='Capture')]
param(
    [Parameter(Mandatory,ParameterSetName='Capture')][string]$RequestFile,
    [Parameter(Mandatory,ParameterSetName='Replay')][ValidatePattern('^[a-fA-F0-9]{64}$')][string]$ExpectedSha256,
    [Parameter(Mandatory)][string]$Snapshot,
    [Parameter(Mandatory)][ValidatePattern('^[a-fA-F0-9]{64}$')][string]$BuildSha256,
    [ValidateRange(1,65535)][int]$Port=8096
)
Set-StrictMode -Version Latest
$ErrorActionPreference='Stop'

function Get-EvolutionHash([byte[]]$Bytes) {
    [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($Bytes))
}

function Read-EvolutionBytes([string]$Path,[int]$Limit) {
    $file=Get-Item -LiteralPath $Path
    if ($file.Length -gt $Limit) { throw 'Input exceeds size limit' }
    $bytes=[IO.File]::ReadAllBytes($file.FullName)
    if (!$bytes.Length -or $bytes.Length -gt $Limit) { throw 'Invalid input length' }
    return ,$bytes
}

function Invoke-EvolutionRequest([byte[]]$Body) {
    if (!$env:WATER_TOKEN) { throw 'Missing WATER_TOKEN' }
    $uri="http://127.0.0.1:$Port/v1/tasks/evolution"
    $headers=@{Authorization="Bearer $env:WATER_TOKEN"}
    $reply=Invoke-WebRequest -Uri $uri -NoProxy -MaximumRedirection 0 -TimeoutSec 20 `
        -Method Post -ContentType 'application/json' -Headers $headers -Body $Body
    if ($reply.StatusCode -ne 200) { throw 'Evolution request failed' }
    $result=$reply.Content | ConvertFrom-Json
    if ($result.provenance.algorithm_version -notmatch 'yi@v[^#]+#h1:') {
        throw 'Cannot verify the linked Yi version'
    }
    return $reply.Content
}

$schema='water-evolution-snapshot/1'
if ($PSCmdlet.ParameterSetName -eq 'Replay') {
    $bytes=Read-EvolutionBytes $Snapshot (16MB)
    if ((Get-EvolutionHash $bytes) -ne $ExpectedSha256) { throw 'Snapshot checksum mismatch' }
    $saved=[Text.Encoding]::UTF8.GetString($bytes) | ConvertFrom-Json
    if ($saved.schema -cne $schema -or $saved.build_sha256 -ne $BuildSha256) {
        throw 'Wrong snapshot format or declared Water build'
    }
    $body=[Convert]::FromBase64String($saved.request_base64)
    if (!$body.Length -or $body.Length -gt 1MB) { throw 'Invalid request length' }
    $actual=Invoke-EvolutionRequest $body
    $prior=$saved.response | ConvertFrom-Json
    $current=$actual | ConvertFrom-Json
    foreach ($name in 'data_version','rule_version','algorithm_version','input_digest','result_digest') {
        if ($prior.provenance.$name -cne $current.provenance.$name) { throw "Replay mismatch in $name" }
    }
    if (![string]::Equals($saved.response,$actual,[StringComparison]::Ordinal)) {
        throw 'Replay response differs'
    }
    Write-Output 'PASS Water evolution replay'
    return
}

$path=$ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Snapshot)
if (Test-Path -LiteralPath $path) { throw 'Snapshot already exists' }
$body=Read-EvolutionBytes $RequestFile (1MB)
$response=Invoke-EvolutionRequest $body
$record=[ordered]@{
    schema=$schema
    build_sha256=$BuildSha256.ToUpperInvariant()
    request_base64=[Convert]::ToBase64String($body)
    response=$response
}
$bytes=[Text.Encoding]::UTF8.GetBytes(($record | ConvertTo-Json -Compress))
if ($bytes.Length -gt 16MB) { throw 'Snapshot exceeds replay size limit' }
$stream=[IO.File]::Open($path,[IO.FileMode]::CreateNew,[IO.FileAccess]::Write,[IO.FileShare]::None)
try { $stream.Write($bytes,0,$bytes.Length); $stream.Flush($true) }
finally { $stream.Dispose() }
Get-EvolutionHash $bytes
