#requires -Version 7.2
param(
    [ValidateRange(1,32)][int]$Burst = 32,
    [ValidateRange(1,24)][int]$Cycles = 1,
    [switch]$WaitForExpiry,
    [switch]$Rolling
)
$ErrorActionPreference = 'Stop'
if ($Rolling -and ($WaitForExpiry -or $Cycles -gt 1 -or $PSBoundParameters.ContainsKey('Burst'))) {
    throw 'Use -Rolling alone. It controls the submission rate and expiration checks.'
}
if ($Cycles -gt 1) { $WaitForExpiry = $true }
if (!$IsWindows) { throw 'Windows process counters required' }

function Write-MemorySample([string]$Phase) {
    $server.Refresh()
    if ($server.HasExited) { throw 'waterd exited' }
    Write-Host ('{0} t={1:N1}s acceptedTotal={2} workingMiB={3:N2} peakWorkingMiB={4:N2} privateMiB={5:N2} cycle={6} acceptedCycle={7} handles={8} threads={9}' -f
        $Phase,$clock.Elapsed.TotalSeconds,$seen.Count,($server.WorkingSet64/1MB),
        ($server.PeakWorkingSet64/1MB),($server.PrivateMemorySize64/1MB),
        $cycle,$ids.Count,$server.HandleCount,$server.Threads.Count)
}

function Start-Submission([int]$Number) {
    $request = [Net.Http.HttpRequestMessage]::new('POST', "$url/v1/tasks/evolution")
    $request.Headers.Add('Prefer','respond-async')
    $request.Headers.Add('Idempotency-Key',"measure-$Number")
    $request.Content = [Net.Http.ByteArrayContent]::new($bytes)
    $request.Content.Headers.ContentType = [Net.Http.Headers.MediaTypeHeaderValue]::new('application/json')
    return @{ Request = $request; Pending = $client.SendAsync($request) }
}

function Receive-Submission($Job) {
    try {
        $response = $Job.Pending.GetAwaiter().GetResult()
        try {
            if ($response.StatusCode -eq 429) {
                $reason = $response.Content.ReadAsStringAsync().GetAwaiter().GetResult().Trim()
                if ($reason -cne 'run capacity reached') { throw "Unexpected rejection: $reason" }
                return $null
            }
            if ($response.StatusCode -ne 202) { throw "POST returned $($response.StatusCode)" }
            $id = ($response.Content.ReadAsStringAsync().GetAwaiter().GetResult() | ConvertFrom-Json).run_id
            if (!$id -or !$seen.Add($id) -or !$ids.Add($id)) { throw 'Missing or duplicate run ID' }
            return $id
        } finally { $response.Dispose() }
    } finally { $Job.Request.Dispose() }
}

function Wait-Result([string]$Id) {
    $timer = [Diagnostics.Stopwatch]::StartNew()
    while ($timer.Elapsed.TotalSeconds -lt 30) {
        $body = $client.GetStringAsync("$url/v1/runs/$Id").GetAwaiter().GetResult()
        $doc = [Text.Json.JsonDocument]::Parse($body)
        try {
            $root = $doc.RootElement
            $state = $root.GetProperty('state').GetString()
            if ($state -eq 'succeeded') {
                $result = $root.GetProperty('result')
                $digest = $result.GetProperty('provenance').GetProperty('result_digest').GetString()
                if ($root.GetProperty('run_id').GetString() -cne $Id -or
                    $result.GetProperty('applied').GetArrayLength() -ne $steps -or
                    $result.GetProperty('final_state').GetString() -cne 'A' -or
                    !$digest -or ($expectedDigest -and $expectedDigest -cne $digest)) {
                    throw "Unexpected result for $Id"
                }
                return $digest
            }
            if ($state -notin 'queued','running') { throw "Unexpected status $body" }
        } finally { $doc.Dispose() }
        Start-Sleep -Milliseconds 30
    }
    throw "Run $Id timed out"
}

function Assert-Expired($RunIds) {
    foreach ($id in $RunIds) {
        $response = $client.GetAsync("$url/v1/runs/$id").GetAwaiter().GetResult()
        try { if ($response.StatusCode -ne 404) { throw "Expected expired run $id" } }
        finally { $response.Dispose() }
    }
}

function Test-RollingExpiry {
    # Fixed regression fixture: four cohorts of 22 completed tasks fill the byte budget.
    $old = [Collections.Generic.List[string]]::new()
    $expectedDigest = $null
    $cycle = 1
    foreach ($n in 1..88) {
        $id = Receive-Submission (Start-Submission $n)
        if (!$id) { throw "Capacity exhausted at original task $n" }
        $expectedDigest = Wait-Result $id
        $old.Add($id)
        if ($n % 22 -eq 0) {
            Write-MemorySample "original-$n"
            if ($n -lt 88) { Start-Sleep -Seconds 15 }
        }
    }
    if (Receive-Submission (Start-Submission 89)) { throw 'Expected 88 retained results to fill capacity' }
    Write-MemorySample 'retained-429'
    $cycle = 2
    $ids.Clear()
    $rejections = 1
    foreach ($n in 1..88) {
        # Retry the rejected key, then replace expired results without draining the process.
        do {
            if ($clock.Elapsed.TotalSeconds -gt 480) { throw "No turnover at replacement $n" }
            $id = Receive-Submission (Start-Submission (88+$n))
            if (!$id) {
                $rejections++
                Start-Sleep -Seconds 3
            }
        } until ($id)
        $null = Wait-Result $id
        if ($n % 22 -ne 0) { continue }
        Assert-Expired ($old.GetRange($n-22,22))
        # Every younger original must still be readable at this checkpoint.
        for ($j = $n; $j -lt 88; $j++) { $null = Wait-Result $old[$j] }
        Write-MemorySample "replaced-$n"
    }
    foreach ($id in $ids) { $null = Wait-Result $id }
    if (Receive-Submission (Start-Submission 177)) { throw 'Replacement cohort exceeded initial capacity' }
    Write-MemorySample 'rolling-full'
    Write-Host "oldExpired=88 replacementsVerified=88 capacityRejections=$($rejections+1)"
}

$steps = 8000
$data = Get-Content "$PSScriptRoot/../testdata/lifecycle/evolution.json" -Raw | ConvertFrom-Json
$data.window_end_us = $data.as_of_us = $steps + 1
$data.changes = @(for ($i = 1; $i -le $steps; $i++) {
    $from,$to = if ($i % 2) { 'A','B' } else { 'B','A' }
    [ordered]@{id="c$i";revision=1;occurred_at_us=$i;available_at_us=$i;from=$from;to=$to}
})
$bytes = [Text.Encoding]::UTF8.GetBytes(($data | ConvertTo-Json -Depth 6 -Compress))
Write-Host "steps=$steps requestBytes=$($bytes.Length) rolling=$Rolling"
$seen = [Collections.Generic.HashSet[string]]::new()
$ids = [Collections.Generic.HashSet[string]]::new()
$cycle = 0
$capacity = $null
$expectedDigest = $null
$binary = Join-Path ([IO.Path]::GetTempPath()) "waterd-$([guid]::NewGuid()).exe"
$server = $client = $null
$oldWork = $env:GOWORK
Push-Location "$PSScriptRoot/.."
try {
    $env:GOWORK = 'off'
    go build -mod=readonly -o $binary ./cmd/waterd
    if ($LASTEXITCODE) { throw 'waterd build failed' }
    $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback,0)
    $listener.Start()
    try { $port = $listener.LocalEndpoint.Port } finally { $listener.Stop() }
    $url = "http://127.0.0.1:$port"
    $token = [guid]::NewGuid().ToString('N')
    $start = [Diagnostics.ProcessStartInfo]::new($binary)
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    foreach ($key in @($start.Environment.Keys)) {
        if ($key -like 'WATER_*') { $null = $start.Environment.Remove($key) }
    }
    $start.Environment['WATER_DSN'] = 'postgres://127.0.0.1:1/unused?sslmode=disable'
    $start.Environment['WATER_LISTEN'] = "127.0.0.1:$port"
    $start.Environment['WATER_CLIENTS'] = ConvertTo-Json -InputObject @(
        @{name='measure';scope='fixed';token=$token;evolution=$true}
    ) -Compress
    $handler = [Net.Http.HttpClientHandler]::new()
    $handler.UseProxy = $handler.AllowAutoRedirect = $false
    $client = [Net.Http.HttpClient]::new($handler)
    $client.Timeout = [TimeSpan]::FromSeconds(15)
    $server = [Diagnostics.Process]::Start($start)
    $clock = [Diagnostics.Stopwatch]::StartNew()
    while ($true) {
        if ($server.HasExited) { throw 'waterd startup failed' }
        try { $null = $client.GetStringAsync("$url/openapi.json").GetAwaiter().GetResult(); break }
        catch { if ($clock.Elapsed.TotalSeconds -gt 10) { throw }; Start-Sleep -Milliseconds 100 }
    }
    $client.DefaultRequestHeaders.Authorization = [Net.Http.Headers.AuthenticationHeaderValue]::new('Bearer',$token)
    Write-MemorySample 'startup'
    if ($Rolling) {
        Test-RollingExpiry
        return
    }
    Write-Host "burst=$Burst cycles=$Cycles"
    for ($cycle = 1; $cycle -le $Cycles; $cycle++) {
        $ids.Clear()
        $fill = [Diagnostics.Stopwatch]::StartNew()
        # Keep the first 32 tasks identical across different submission batch sizes.
        while ($ids.Count -lt 32) {
            $first = $ids.Count + 1
            $last = [Math]::Min(32, $ids.Count + $Burst)
            $jobs = @($first..$last | ForEach-Object { Start-Submission $_ })
            $batch = @(foreach ($job in $jobs) {
                $id = Receive-Submission $job
                if (!$id) { throw 'Initial burst rejected' }
                $id
            })
            if ($ids.Count -eq 32) { Write-MemorySample 'accepted' }
            foreach ($id in $batch) { $expectedDigest = Wait-Result $id }
        }
        Write-MemorySample 'burst-complete'
        while ($ids.Count -le 128) {
            $id = Receive-Submission (Start-Submission ($ids.Count+1))
            if (!$id) { break }
            $null = Wait-Result $id
        }
        if ($ids.Count -ge 128 -or $id -or $fill.Elapsed.TotalSeconds -ge 300) { throw 'Capacity check inconclusive' }
        Write-MemorySample 'retained-429'
        if ($null -eq $capacity) { $capacity = $ids.Count }
        if ($ids.Count -ne $capacity) { throw "Capacity changed from $capacity to $($ids.Count)" }
        if ($WaitForExpiry) {
            Start-Sleep -Seconds 240
            Write-MemorySample 'idle-retained'
            Start-Sleep -Seconds 62
            Write-MemorySample 'idle-before-lookup'
            Assert-Expired $ids
            Write-MemorySample 'expired-404'
        }
        # The next cycle reuses every key. Probe key 1 separately only at the end.
        if ($cycle -lt $Cycles) { continue }
        if (!$WaitForExpiry) { break }
        $fresh = Receive-Submission (Start-Submission 1)
        if (!$fresh) { throw 'No capacity after expiry' }
        $null = Wait-Result $fresh
        Write-MemorySample 'key-reused'
    }
} finally {
    if ($client) { $client.Dispose() }
    if ($server) {
        if (!$server.HasExited) { $server.Kill(); $server.WaitForExit() }
        $server.Dispose()
    }
    $env:GOWORK = $oldWork
    Pop-Location
    if (Test-Path -LiteralPath $binary) { Remove-Item -LiteralPath $binary }
}
