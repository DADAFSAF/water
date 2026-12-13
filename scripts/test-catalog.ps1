$ErrorActionPreference = 'Stop'
$root = Join-Path ([IO.Path]::GetTempPath()) ("water-pg-" + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $root
$data = Join-Path $root 'data'
$pw = Join-Path $root 'pw'
$port = Get-Random -Minimum 49152 -Maximum 64000
$secret = [guid]::NewGuid().ToString('N')
$old = $env:WATER_TEST_DSN
$oldPassword = $env:PGPASSWORD
$started = $false
Push-Location (Split-Path $PSScriptRoot)
try {
    [IO.File]::WriteAllText($pw,$secret)
    initdb -D $data -U water_admin --encoding=UTF8 --locale=C --auth=scram-sha-256 --pwfile=$pw
    if ($LASTEXITCODE) { throw 'initdb failed' }
    pg_ctl -D $data -l (Join-Path $root 'server.log') -o "-h 127.0.0.1 -p $port" -w start
    if ($LASTEXITCODE) { throw 'start failed' }
    $started = $true
    $env:PGPASSWORD = $secret
    foreach ($pass in 1,2) {
        psql -X -q -h 127.0.0.1 -p $port -U water_admin -d postgres -f scripts/bootstrap-water.sql
        if ($LASTEXITCODE) { throw "bootstrap failed on pass $pass" }
    }
    $ledger = psql -X -At -h 127.0.0.1 -p $port -U water_admin -d water -c "SELECT name || ':' || digest FROM water_migrations ORDER BY name"
    $expected = Get-ChildItem migrations/*.sql | Sort-Object Name | ForEach-Object {
        $_.Name + ':' + (Get-FileHash $_.FullName).Hash.ToLowerInvariant()
    }
    if ($LASTEXITCODE -or ($expected -join ',') -ne ($ledger -join ',')) { throw 'migration ledger mismatch' }
    createdb -h 127.0.0.1 -p $port -U water_admin water_test
    if ($LASTEXITCODE) { throw 'createdb failed' }
    $env:WATER_TEST_DSN = "host=127.0.0.1 port=$port user=water_admin dbname=water_test sslmode=disable"
    go test -tags=integration -count=1 -v ./tests/integration/...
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