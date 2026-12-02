$ErrorActionPreference = 'Stop'
$projectRoot = $PSScriptRoot
$env:GOCACHE = Join-Path $projectRoot 'data/go-cache'
$binaryDirectory = Join-Path $projectRoot 'data/bin'
$stateDirectory = Join-Path $projectRoot 'data/course-v2'
New-Item -ItemType Directory -Path $binaryDirectory, $stateDirectory -Force | Out-Null
$executable = Join-Path $binaryDirectory 'course-chain.exe'
Push-Location $projectRoot
try {
    go build -o $executable .
    if ($LASTEXITCODE -ne 0) { throw 'Go build failed.' }
} finally { Pop-Location }
$reservations = @()
try {
    foreach ($port in 9001..9003) {
        $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, $port)
        $listener.Start()
        $reservations += $listener
    }
} finally { foreach ($listener in $reservations) { $listener.Stop() } }
$processes = @()
try {
    foreach ($port in 9001..9003) {
        $arguments = @('node', '--port', "$port", '--data', "data/course-v2/node-$port.json")
        foreach ($peerPort in 9001..9003) {
            if ($peerPort -ne $port) { $arguments += @('--peer', "http://127.0.0.1:$peerPort") }
        }
        $processes += Start-Process -FilePath $executable -ArgumentList $arguments -WorkingDirectory $projectRoot -WindowStyle Hidden -RedirectStandardOutput (Join-Path $stateDirectory "node-$port.stdout.log") -RedirectStandardError (Join-Path $stateDirectory "node-$port.stderr.log") -PassThru
    }
    foreach ($port in 9001..9003) {
        $deadline = [DateTime]::UtcNow.AddSeconds(15)
        $ready = $false
        while ([DateTime]::UtcNow -lt $deadline) {
            if ($processes | Where-Object { $_.HasExited }) { throw 'A node exited; inspect data/course-v2/*.stderr.log.' }
            try {
                $status = Invoke-RestMethod -Uri "http://127.0.0.1:$port/status" -TimeoutSec 1
                if ($status.version -ne 2) { throw 'Unexpected node version.' }
                $ready = $true
                break
            } catch { Start-Sleep -Milliseconds 100 }
        }
        if (-not $ready) { throw "Node $port startup timed out." }
    }
    Write-Host 'Three Go nodes ready on ports 9001-9003. Press Enter to stop all nodes.'
    Read-Host | Out-Null
} finally {
    $processes | Where-Object { -not $_.HasExited } | Stop-Process
}
