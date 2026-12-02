param(
    [Parameter(Mandatory = $true)][string[]]$NodeUrls
)
$ErrorActionPreference = 'Stop'
if ($NodeUrls.Count -ne 3) { throw 'Provide exactly three independently started node URLs.' }
$projectRoot = $PSScriptRoot
$env:GOCACHE = Join-Path $projectRoot 'data/go-cache'
$outputRoot = Join-Path $projectRoot ('data/network-checks/' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $outputRoot | Out-Null
$executable = Join-Path $outputRoot 'course-chain.exe'
Push-Location $projectRoot
try {
    go build -o $executable .
    if ($LASTEXITCODE -ne 0) { throw 'Build failed.' }
    function Invoke-Chain([string[]]$Arguments) {
        $text = & $executable @Arguments
        if ($LASTEXITCODE -ne 0) { throw "CLI failed: $($Arguments -join ' ')" }
        return ($text | ConvertFrom-Json)
    }
    $probeArguments = @('probe', '--timeout', '30s')
    foreach ($url in $NodeUrls) { $probeArguments += @('--peer', $url) }
    $initial = Invoke-Chain $probeArguments
    $aliceFile = Join-Path $outputRoot 'alice.json'
    $bobFile = Join-Path $outputRoot 'bob.json'
    $alice = Invoke-Chain @('wallet', '--file', $aliceFile)
    $bob = Invoke-Chain @('wallet', '--file', $bobFile)
    $null = Invoke-Chain @('mine', '--node', $NodeUrls[0], '--address', $alice.address)
    $null = Invoke-Chain $probeArguments
    $tx = Invoke-Chain @('send', '--node', $NodeUrls[0], '--file', $aliceFile, '--to', $bob.address, '--amount', '12')
    $deadline = [DateTime]::UtcNow.AddSeconds(30)
    do {
        $ready = $true
        foreach ($url in $NodeUrls) {
            try {
                $known = Invoke-Chain @('tx', '--node', $url, '--hash', $tx.hash)
                if ($known.status -ne 'pending') { $ready = $false }
            } catch { $ready = $false }
        }
        if ($ready) { break }
        Start-Sleep -Milliseconds 200
    } while ([DateTime]::UtcNow -lt $deadline)
    if (-not $ready) { throw 'Transaction did not reach every node.' }
    $null = Invoke-Chain @('mine', '--node', $NodeUrls[1], '--address', $alice.address)
    $final = Invoke-Chain $probeArguments
    foreach ($url in $NodeUrls) {
        $balance = Invoke-Chain @('balance', '--node', $url, '--address', $bob.address)
        $confirmed = Invoke-Chain @('tx', '--node', $url, '--hash', $tx.hash)
        if ($balance.balance -ne 12 -or $confirmed.status -ne 'confirmed') { throw 'Remote balances or transaction state differ.' }
    }
    $result = [ordered]@{ result = 'PASS'; nodes = $NodeUrls; transaction = $tx.hash; initial = $initial; final = $final }
    $result | ConvertTo-Json -Depth 20 | Set-Content -LiteralPath (Join-Path $outputRoot 'result.json') -Encoding utf8
    Write-Output "PASS: $outputRoot"
} finally { Pop-Location }
