param([switch]$Benchmarks,[int]$SoakSeconds=0)
$ErrorActionPreference = 'Stop'
$env:GOCACHE = Join-Path $PSScriptRoot 'data/go-cache'
Push-Location $PSScriptRoot
try {
    go vet ./...
    if ($LASTEXITCODE -ne 0) { throw 'Static checks failed.' }
    go test ./...
    if ($LASTEXITCODE -ne 0) { throw 'Tests failed.' }
    go build -o data/bin/course-chain.exe .
    if ($LASTEXITCODE -ne 0) { throw 'Build failed.' }
    & ./data/bin/course-chain.exe demo --soak "$($SoakSeconds)s"
    if ($LASTEXITCODE -ne 0) { throw 'Three-process demo failed.' }
    if ($Benchmarks) {
        go test -run '^$' -bench BenchmarkAccountQueries -benchmem -benchtime 100ms
        if ($LASTEXITCODE -ne 0) { throw 'Benchmarks failed.' }
    }
} finally { Pop-Location }
