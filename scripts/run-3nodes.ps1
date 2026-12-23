param(
    [string]$WorkDir = ""
)
$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent $PSScriptRoot
$bin = Join-Path $repoRoot "data\bin\campus-chain.exe"
if (-not (Test-Path $bin)) {
    Push-Location $repoRoot
    go build -o $bin ./cmd/chain
    Pop-Location
}

if (-not $WorkDir) {
    $WorkDir = Join-Path $repoRoot ("data\multiprocess-" + (Get-Date -Format "yyyyMMdd-HHmmss"))
}
New-Item -ItemType Directory -Force -Path $WorkDir | Out-Null

$procs = @()
try {
    Write-Output "=== Launching 3 Independent OS Processes (Native TCP P2P + Isolated WAL Directories) ==="
    $n1 = Start-Process -FilePath $bin -ArgumentList @("node", "--p2p", "127.0.0.1:19101", "--rpc", "127.0.0.1:18101", "--data", (Join-Path $WorkDir "node-1"), "--fixed-diff") -PassThru -WindowStyle Hidden
    $procs += $n1
    Start-Sleep -Milliseconds 400

    $n2 = Start-Process -FilePath $bin -ArgumentList @("node", "--p2p", "127.0.0.1:19102", "--rpc", "127.0.0.1:18102", "--data", (Join-Path $WorkDir "node-2"), "--peer", "127.0.0.1:19101", "--fixed-diff") -PassThru -WindowStyle Hidden
    $procs += $n2
    Start-Sleep -Milliseconds 400

    $n3 = Start-Process -FilePath $bin -ArgumentList @("node", "--p2p", "127.0.0.1:19103", "--rpc", "127.0.0.1:18103", "--data", (Join-Path $WorkDir "node-3"), "--peer", "127.0.0.1:19102", "--fixed-diff") -PassThru -WindowStyle Hidden
    $procs += $n3
    Start-Sleep -Milliseconds 700

    Write-Output ("PIDs: Node1={0} (TCP :19101) | Node2={1} (TCP :19102) | Node3={2} (TCP :19103)" -f $n1.Id, $n2.Id, $n3.Id)

    $aliceWallet = Join-Path $WorkDir "alice.json"
    $bobWallet   = Join-Path $WorkDir "bob.json"
    Write-Output "`n[Step 1] Create AES-256-GCM encrypted wallet (Alice) & plaintext wallet (Bob)"
    $aliceInfo = & $bin wallet --file $aliceWallet --passphrase "campus-ic-arch" | ConvertFrom-Json
    $bobInfo   = & $bin wallet --file $bobWallet | ConvertFrom-Json
    Write-Output ("Alice ({0}, encrypted={1})" -f $aliceInfo.address, $aliceInfo.encrypted)
    Write-Output ("Bob   ({0}, encrypted={1})" -f $bobInfo.address, $bobInfo.encrypted)

    Write-Output "`n[Step 2] Mine Block #1 on Node 1 (Midstate SPMD PoW)"
    $b1 = & $bin mine --rpc http://127.0.0.1:18101 --address $aliceInfo.address
    Write-Output $b1
    Start-Sleep -Milliseconds 400

    Write-Output "`n[Step 3] Submit transfer on Node 1 (fee=10), then replace via RBF (fee=50)"
    $tx1 = & $bin send --rpc http://127.0.0.1:18101 --file $aliceWallet --passphrase "campus-ic-arch" --to $bobInfo.address --amount 10000 --fee 10 --nonce 0
    Write-Output ("Initial Tx: " + $tx1)
    $tx2Raw = & $bin send --rpc http://127.0.0.1:18101 --file $aliceWallet --passphrase "campus-ic-arch" --to $bobInfo.address --amount 12000 --fee 50 --nonce 0
    Write-Output ("RBF Tx:     " + $tx2Raw)
    $tx2 = $tx2Raw | ConvertFrom-Json
    Start-Sleep -Milliseconds 400

    Write-Output "`n[Step 4] Mine Block #2 on Node 2 (confirming RBF tx synced from Node 1)"
    $b2 = & $bin mine --rpc http://127.0.0.1:18102 --address $aliceInfo.address
    Write-Output $b2
    Start-Sleep -Milliseconds 500

    Write-Output "`n[Step 5] Query independent Node 3 status & balances"
    $s1 = & $bin status --rpc http://127.0.0.1:18101 | ConvertFrom-Json
    $s2 = & $bin status --rpc http://127.0.0.1:18102 | ConvertFrom-Json
    $s3 = & $bin status --rpc http://127.0.0.1:18103 | ConvertFrom-Json
    $balAlice = & $bin balance --rpc http://127.0.0.1:18103 --address $aliceInfo.address
    $balBob   = & $bin balance --rpc http://127.0.0.1:18103 --address $bobInfo.address
    Write-Output ("Node 1 Tip: height={0} hash={1} peers={2}" -f $s1.height, $s1.tip.Substring(0,12), ($s1.peers -join ","))
    Write-Output ("Node 2 Tip: height={0} hash={1} peers={2}" -f $s2.height, $s2.tip.Substring(0,12), ($s2.peers -join ","))
    Write-Output ("Node 3 Tip: height={0} hash={1} peers={2}" -f $s3.height, $s3.tip.Substring(0,12), ($s3.peers -join ","))
    Write-Output ("Alice on N3: " + $balAlice)
    Write-Output ("Bob   on N3: " + $balBob)

    if ($s1.tip -ne $s2.tip -or $s2.tip -ne $s3.tip -or $s3.height -ne 2) {
        throw "Nodes failed to converge!"
    }

    Write-Output "`n[Step 6] Standalone SPV Light Client verifies Bob's balance & tx inclusion against Node 3 (TCP :19103)"
    $lightOut = & $bin light --peer 127.0.0.1:19103 --address $bobInfo.address --tx $tx2.hash --fixed-diff
    Write-Output $lightOut

    Write-Output "`n[PASS] 3-Independent-Process TCP P2P + RBF + SPV Verification Complete."
} finally {
    foreach ($p in $procs) {
        if ($p -and -not $p.HasExited) {
            Stop-Process -Id $p.Id -Force -ErrorAction SilentlyContinue
        }
    }
}
