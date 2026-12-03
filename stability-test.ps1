param([double]$Hours = 7)
$ErrorActionPreference = 'Stop'
if ($Hours -le 0 -or $Hours -gt 7) { throw 'Hours must be greater than zero and at most seven.' }
$binary = Join-Path $PSScriptRoot 'data/bin/stability-chain.exe'
if (-not (Test-Path -LiteralPath $binary)) { throw 'Build data/bin/stability-chain.exe before running.' }
$run = Join-Path $PSScriptRoot ('data/stability/' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
New-Item -ItemType Directory -Path $run -Force | Out-Null
$started = [DateTimeOffset]::Now
$deadline = $started.AddHours($Hours).AddMinutes(10)
$seconds = [int][Math]::Ceiling($Hours * 3600)
$metadata = [ordered]@{ started_at = $started.ToString('o'); hard_deadline = $deadline.ToString('o'); planned_seconds = $seconds; interval_seconds = 1; artifact_directory = $run; commit = (git -C $PSScriptRoot rev-parse HEAD); working_tree = @(git -C $PSScriptRoot status --porcelain); binary_sha256 = (Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash }
$metadata | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $run 'run.json') -Encoding UTF8
$relativeOutput = 'data/stability/' + (Split-Path $run -Leaf) + '/demo'
$process = Start-Process -FilePath $binary -ArgumentList @('demo', '--output', $relativeOutput, '--soak', ($seconds.ToString() + 's'), '--soak-interval', '1s') -WorkingDirectory $PSScriptRoot -WindowStyle Hidden -PassThru -RedirectStandardOutput (Join-Path $run 'stdout.log') -RedirectStandardError (Join-Path $run 'stderr.log')
$outcome = 'RUNNING'
Write-Output ("Started stability run: {0}; PID {1}; hard deadline {2}" -f $run, $process.Id, $deadline.ToString('o'))
try {
    while (-not $process.WaitForExit(1000)) {
        if ([DateTimeOffset]::Now -ge $deadline) {
            $outcome = 'TIMEOUT'
            throw 'Stability run exceeded its hard deadline.'
        }
        if (-not $nextSample -or [DateTimeOffset]::Now -ge $nextSample) {
            $samples = @(Get-Process -Name 'stability-chain' -ErrorAction SilentlyContinue | Select-Object Id, CPU, WorkingSet64, PrivateMemorySize64, HandleCount, Threads)
            $resource = [ordered]@{ time = [DateTimeOffset]::Now.ToString('o'); processes = @($samples | ForEach-Object { [ordered]@{ pid = $_.Id; cpu_seconds = $_.CPU; working_set_bytes = $_.WorkingSet64; private_bytes = $_.PrivateMemorySize64; handles = $_.HandleCount; threads = $_.Threads.Count } }); disk_bytes = (Get-ChildItem -LiteralPath $run -Recurse -File | Measure-Object -Property Length -Sum).Sum }
            $resource | ConvertTo-Json -Depth 5 -Compress | Add-Content -LiteralPath (Join-Path $run 'resources.jsonl') -Encoding UTF8
            $nextSample = [DateTimeOffset]::Now.AddMinutes(1)
        }
    }
    $process.WaitForExit()
    $process.Refresh()
    if ($process.ExitCode -ne 0) { $outcome = 'FAIL'; throw "Stability process exited with code $($process.ExitCode)." }
    $result = Get-Content -LiteralPath (Join-Path $run 'demo/result.json') -Raw | ConvertFrom-Json
    if ($result.result -ne 'PASS') { $outcome = 'FAIL'; throw 'Demo result is not PASS.' }
    $outcome = 'PASS'
    Write-Output ("PASS: " + $run)
} finally {
    if (-not $process.HasExited) {
        & taskkill.exe /PID $process.Id /T /F | Out-Null
        $process.WaitForExit(10000) | Out-Null
    }
    if ($outcome -eq 'RUNNING') { $outcome = 'ABORTED' }
    [ordered]@{ result = $outcome; finished_at = [DateTimeOffset]::Now.ToString('o'); elapsed_seconds = ([DateTimeOffset]::Now - $started).TotalSeconds; exit_code = $process.ExitCode } | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $run 'completion.json') -Encoding UTF8
}
