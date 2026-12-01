$ErrorActionPreference = 'Stop'
$pythonPath = Join-Path $PSScriptRoot '.venv/Scripts/python.exe'
if (-not (Test-Path -LiteralPath $pythonPath)) { throw 'Run python -m venv .venv and install requirements.txt first.' }
$processes = @()
try {
    foreach ($port in 8001..8003) {
        $oldData = Join-Path $PSScriptRoot "data/node-$port.json"
        $newData = Join-Path $PSScriptRoot "data/node-$port.sqlite3"
        if ((Test-Path -LiteralPath $oldData) -and -not (Test-Path -LiteralPath $newData)) {
            & $pythonPath (Join-Path $PSScriptRoot 'migrate.py') $oldData $newData
            if ($LASTEXITCODE -ne 0) { throw "Migration failed for node $port" }
        }
        $arguments = @('node.py', '--port', "$port", '--data', "data/node-$port.sqlite3")
        foreach ($peerPort in 8001..8003) {
            if ($peerPort -ne $port) { $arguments += @('--peer', "http://127.0.0.1:$peerPort") }
        }
        $processes += Start-Process -FilePath $pythonPath -ArgumentList $arguments -WorkingDirectory $PSScriptRoot -WindowStyle Hidden -PassThru
    }
    Write-Host 'Nodes running on ports 8001, 8002, 8003. Press Enter to stop all nodes.'
    Read-Host | Out-Null
} finally {
    $processes | Where-Object { -not $_.HasExited } | Stop-Process
}
