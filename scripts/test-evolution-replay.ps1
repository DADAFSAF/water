#requires -Version 7.2
# Use an isolated loopback server and the repository's synthetic inline fixture.
$ErrorActionPreference='Stop'
$root=Join-Path ([IO.Path]::GetTempPath()) ('water-replay-'+[guid]::NewGuid().ToString('N'))
$null=New-Item -ItemType Directory -Path $root
$binary=Join-Path $root 'waterd.exe'
$archive=Join-Path $root 'sample.json'
$fixture=Join-Path $PSScriptRoot '../testdata/lifecycle/evolution.json'
$tool=Join-Path $PSScriptRoot 'replay-evolution.ps1'
$previous=$env:WATER_TOKEN
$server=$null

function Assert-ReplayRejected([scriptblock]$Action,[string]$Reason) {
    try { & $Action }
    catch {
        if ($_.Exception.Message -notlike "*$Reason*") { throw }
        return
    }
    throw "Expected rejection: $Reason"
}

Push-Location (Split-Path $PSScriptRoot)
try {
    go build -mod=readonly -o $binary ./cmd/waterd
    if ($LASTEXITCODE) { throw 'Water build failed' }
    $hash=(Get-FileHash $binary).Hash
    $listener=[Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback,0)
    $listener.Start()
    try { $port=$listener.LocalEndpoint.Port } finally { $listener.Stop() }
    $env:WATER_TOKEN=[guid]::NewGuid().ToString('N')
    $start=[Diagnostics.ProcessStartInfo]::new($binary)
    $start.UseShellExecute=$false
    $start.CreateNoWindow=$true
    $start.Environment['WATER_DSN']='postgres://localhost:1/unused?sslmode=disable'
    $start.Environment['WATER_LISTEN']="127.0.0.1:$port"
    $start.Environment['WATER_CLIENTS']=ConvertTo-Json -InputObject @(
        @{name='test';scope='fixed';token=$env:WATER_TOKEN;evolution=$true}
    ) -Compress
    $null=$start.Environment.Remove('WATER_TOKEN')
    $null=$start.Environment.Remove('WATER_SCOPE')
    $server=[Diagnostics.Process]::Start($start)
    for ($i=0; $i -lt 40; $i++) {
        if ($server.HasExited) { throw 'Server stopped' }
        try {
            $null=Invoke-WebRequest "http://127.0.0.1:$port/openapi.json" -NoProxy -TimeoutSec 1
            break
        } catch { Start-Sleep -Milliseconds 100 }
    }
    if ($server.HasExited -or $i -eq 40) { throw 'Server not ready' }
    $argsForRun=@{Port=$port;Snapshot=$archive;BuildSha256=$hash}
    $expected=& $tool @argsForRun -RequestFile $fixture
    if ((Get-FileHash $archive).Hash -ne $expected -or
        [IO.File]::ReadAllText($archive).Contains($env:WATER_TOKEN)) { throw 'Invalid archive' }
    & $tool @argsForRun -ExpectedSha256 $expected
    Assert-ReplayRejected { & $tool @argsForRun -RequestFile $fixture } 'already exists'
    $original=[IO.File]::ReadAllText($archive)
    $different=$original.Replace('water/evolution/v1;yi@','water/evolution/v2;yi@')
    $variant=Join-Path $root 'different.json'
    [IO.File]::WriteAllText($variant,$different)
    $argsForRun.Snapshot=$variant
    $variantHash=(Get-FileHash $variant).Hash
    Assert-ReplayRejected { & $tool @argsForRun -ExpectedSha256 $variantHash } 'algorithm_version'
    $argsForRun.Snapshot=$archive
    $argsForRun.BuildSha256='0'*64
    Assert-ReplayRejected { & $tool @argsForRun -ExpectedSha256 $expected } 'declared Water build'
    $argsForRun.BuildSha256=$hash
    [IO.File]::AppendAllText($archive,' ')
    Assert-ReplayRejected { & $tool @argsForRun -ExpectedSha256 $expected } 'checksum mismatch'
    Write-Output 'PASS no overwrite, no token, wrong build, algorithm drift and modified snapshot rejected'
} finally {
    if ($server -and !$server.HasExited) { $server.Kill(); $server.WaitForExit() }
    $env:WATER_TOKEN=$previous
    Pop-Location
    if ((Resolve-Path -LiteralPath $root).Path -eq $root -and
        (Split-Path $root -Leaf) -match '^water-replay-[0-9a-f]{32}$') {
        Remove-Item -LiteralPath $root -Recurse -Force
    }
}
