$ErrorActionPreference = 'Stop'
$projectRoot = Split-Path -Parent $PSScriptRoot
$binaryDirectory = Join-Path $projectRoot 'data/bin'
New-Item -ItemType Directory -Path $binaryDirectory -Force | Out-Null
$executable = Join-Path $binaryDirectory 'campus-chain.exe'
$env:GOCACHE = Join-Path $projectRoot 'data/go-cache'
Push-Location $PSScriptRoot
try {
    go build -o $executable .
    if ($LASTEXITCODE -ne 0) { throw 'Go build failed.' }
} finally { Pop-Location }
$processes = @()
try {
    foreach ($port in 9001..9003) {
        $arguments = @('node', '--port', "$port", '--data', "data/go-node-$port.json")
        foreach ($peerPort in 9001..9003) {
            if ($peerPort -ne $port) { $arguments += @('--peer', "http://127.0.0.1:$peerPort") }
        }
        $processes += Start-Process -FilePath $executable -ArgumentList $arguments -WorkingDirectory $projectRoot -WindowStyle Hidden -PassThru
    }
    foreach ($process in $processes) {
        if ($process.HasExited) { throw 'A node exited. Check whether ports 9001-9003 are already occupied.' }
    }
    Write-Host 'Go nodes: http://127.0.0.1:9001/ through :9003/. Press Enter to stop.'
    Read-Host | Out-Null
} finally {
    $processes | Where-Object { -not $_.HasExited } | Stop-Process
}
