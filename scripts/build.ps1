# Build the spell binary and run the full test suite.
# Usage: ./scripts/build.ps1 [-Generate]
param(
    [switch]$Generate
)

$ErrorActionPreference = 'Stop'

Write-Host "== go build =="
go build ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "== go vet =="
go vet ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "== go test =="
go test ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

if ($Generate) {
    Write-Host "== spellgen =="
    go run ./tools/spellgen
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    Write-Host "== spellgen -check =="
    go run ./tools/spellgen -check
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

Write-Host "== binary =="
go build -o spell.exe ./cmd/spell
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
Write-Host "Built spell.exe"
