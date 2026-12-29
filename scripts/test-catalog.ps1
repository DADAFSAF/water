param([switch]$Rolling, [switch]$RollingBurst, [switch]$ConsoleSmoke, [switch]$ElasticSmoke, [switch]$OrderExport, [switch]$StreamSmoke)
if (@($Rolling, $RollingBurst, $ConsoleSmoke, $ElasticSmoke, $OrderExport, $StreamSmoke).Where({ $_ }).Count -gt 1) {
    throw 'Choose one optional test suite at a time'
}
$ErrorActionPreference = 'Stop'
$root = Join-Path ([IO.Path]::GetTempPath()) ("water-pg-" + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $root
$data = Join-Path $root 'data'
$pw = Join-Path $root 'pw'
$secret = [guid]::NewGuid().ToString('N')
$old = $env:WATER_TEST_DSN
$oldPassword = $env:PGPASSWORD
$started = $false
Push-Location (Split-Path $PSScriptRoot)
try {
    [IO.File]::WriteAllText($pw,$secret)
    initdb -D $data -U water_admin --encoding=UTF8 --locale=C --auth=scram-sha-256 --pwfile=$pw
    if ($LASTEXITCODE) { throw 'initdb failed' }
    # Let Windows select a loopback port outside the reserved ranges.
    $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    try {
        $listener.Start()
        $port = $listener.LocalEndpoint.Port
    } finally {
        $listener.Stop()
    }
    $log = Join-Path $root 'server.log'
    if ($env:OS -eq 'Windows_NT') {
        # Keep postgres from inheriting a redirected PowerShell pipeline.
        # Wait for pg_ctl only, not its long-running child.
        $arguments = @('-D', ('"{0}"' -f $data), '-l', ('"{0}"' -f $log),
            '-o', ('"-h 127.0.0.1 -p {0}"' -f $port), '-w', 'start')
        $pgCtl = Get-Command pg_ctl.exe -CommandType Application | Select-Object -First 1
        $control = Start-Process -FilePath $pgCtl.Source -ArgumentList $arguments -WindowStyle Hidden -PassThru
        try {
            $control.WaitForExit()
            $startCode = $control.ExitCode
        } finally {
            $control.Dispose()
        }
    } else {
        pg_ctl -D $data -l $log -o "-h 127.0.0.1 -p $port" -w start
        $startCode = $LASTEXITCODE
    }
    if ($startCode) {
        Get-Content -LiteralPath (Join-Path $root 'server.log') -Tail 10 -ErrorAction SilentlyContinue
        throw "temporary PostgreSQL start failed on loopback port $port"
    }
    $started = $true
    $env:PGPASSWORD = $secret
    foreach ($installer in 'sql/bootstrap-water.sql','scripts/bootstrap-water.sql') {
        psql -X -q -h 127.0.0.1 -p $port -U water_admin -d postgres -f $installer
        if ($LASTEXITCODE) { throw "bootstrap failed: $installer" }
    }
    $ledger = psql -X -At -h 127.0.0.1 -p $port -U water_admin -d water -c "SELECT name || ':' || digest FROM water_migrations ORDER BY name"
    $expected = Get-ChildItem migrations/*.sql | Sort-Object Name | ForEach-Object {
        $_.Name + ':' + (Get-FileHash $_.FullName).Hash.ToLowerInvariant()
    }
    if ($LASTEXITCODE -or ($expected -join ',') -ne ($ledger -join ',')) { throw 'migration ledger mismatch' }
    & "$PSScriptRoot/test-catalog-restore.ps1" -Port $port -Archive (Join-Path $root 'catalog.dump')
    createdb -h 127.0.0.1 -p $port -U water_admin water_test
    if ($LASTEXITCODE) { throw 'createdb failed' }
    $env:WATER_TEST_DSN = "host=127.0.0.1 port=$port user=water_admin dbname=water_test sslmode=disable"
    if ($StreamSmoke) {
        go test '-tags=integration,stream_smoke' -count=1 -timeout=9m -v -run '^TestPayment(Stream|Recovery|Failover)$' ./tests/integration/...
    } elseif ($OrderExport) {
        go test '-tags=integration,order_export' -timeout=70m -count=1 -v -run '^TestOrderExport$' ./tests/integration/...
    } elseif ($ElasticSmoke) {
        go test '-tags=integration,elastic_smoke' -count=1 -v -run '^TestLiveElasticsearch(PIT)?$' ./tests/integration/...
    } elseif ($ConsoleSmoke) {
        go test '-tags=integration,console_smoke' -count=1 -timeout=5m -v -run '^TestConsole(Configuration|Parity|Gateway|Environment)Smoke$' ./tests/integration/...
    } elseif ($Rolling -or $RollingBurst) {
        $testName = if ($RollingBurst) { '^TestListingRollingBurst$' } else { '^TestListingRolling$' }
        go test '-tags=integration,rolling' -count=1 -timeout=12m -v -run $testName ./tests/integration/...
    } else {
        go test -tags=integration -count=1 -v ./cmd/waterd ./tests/integration/...
    }
    if ($LASTEXITCODE) { throw 'integration failed' }
} finally {
    Pop-Location
    $env:PGPASSWORD = $oldPassword
    $env:WATER_TEST_DSN = $old
    if ($started) {
        pg_ctl -D $data -m fast -w stop
        if ($LASTEXITCODE) { throw "stop failed: $root" }
    }
    if ((Resolve-Path -LiteralPath $root).Path -eq $root -and (Split-Path $root -Leaf) -match '^water-pg-[a-f0-9]{32}$') {
        Remove-Item -LiteralPath $root -Recurse -Force
    }
}
