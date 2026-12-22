# Recapture fixtures and rebuild the spellbook snapshot for one or more tools.
# Usage: ./scripts/refresh.ps1 -Tools git,gh
param(
    [string]$Tools = ""
)

$ErrorActionPreference = 'Stop'

if ($Tools -eq "") {
    go run ./tools/spellgen -refresh
} else {
    go run ./tools/spellgen -refresh -only $Tools
}
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

go run ./tools/spellgen
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

go run ./tools/spellgen -check
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
