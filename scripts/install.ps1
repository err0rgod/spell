# Install the spell CLI on Windows.
#
# Usage (PowerShell):
#   irm https://raw.githubusercontent.com/err0rgod/spell/master/scripts/install.ps1 | iex
#   .\scripts\install.ps1 [-Version v1.0.0] [-Dir "$env:LOCALAPPDATA\Programs\spell"]
#
# Environment:
#   SPELL_VERSION      release tag to install (default: latest)
#   SPELL_INSTALL_DIR  install directory (default: %LOCALAPPDATA%\Programs\spell)
param(
    [string]$Version = $env:SPELL_VERSION,
    [string]$Dir = $env:SPELL_INSTALL_DIR
)

$ErrorActionPreference = 'Stop'
$repo = 'err0rgod/spell'

if (-not $Dir -or $Dir -eq '') {
    $Dir = Join-Path $env:LOCALAPPDATA 'Programs\spell'
}

if (-not $Version -or $Version -eq '') {
    # Follow the latest release redirect to find its tag.
    $resp = Invoke-WebRequest -Uri "https://github.com/$repo/releases/latest" -MaximumRedirection 0 -UseBasicParsing -ErrorAction SilentlyContinue
    $location = $resp.Headers['Location']
    if (-not $location) {
        $resp = Invoke-WebRequest -Uri "https://github.com/$repo/releases/latest" -UseBasicParsing
        $location = $resp.BaseResponse.ResponseUri.AbsoluteUri
    }
    $Version = ($location -split '/tag/')[-1]
}
if (-not $Version -or $Version -eq 'latest') {
    throw 'could not resolve the latest release tag; pass -Version vX.Y.Z'
}

$arch = 'amd64'
if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64' -or $env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') {
    $arch = 'arm64'
}

$asset = "spell_${Version}_windows_${arch}.zip"
$base = "https://github.com/$repo/releases/download/$Version"
$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("spell-install-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $tmp | Out-Null

try {
    Write-Host "Downloading $asset ($Version)..."
    Invoke-WebRequest -Uri "$base/$asset" -OutFile (Join-Path $tmp $asset) -UseBasicParsing
    Invoke-WebRequest -Uri "$base/SHA256SUMS.txt" -OutFile (Join-Path $tmp 'SHA256SUMS.txt') -UseBasicParsing

    Write-Host 'Verifying checksum...'
    $line = Get-Content (Join-Path $tmp 'SHA256SUMS.txt') | Where-Object { $_ -match "  $([regex]::Escape($asset))$" } | Select-Object -First 1
    if (-not $line) { throw "checksum for $asset is missing from SHA256SUMS.txt" }
    $expected = ($line -split '\s+')[0].ToLowerInvariant()
    $actual = (Get-FileHash (Join-Path $tmp $asset) -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actual -ne $expected) {
        throw "checksum mismatch for $asset (expected $expected, got $actual)"
    }

    Expand-Archive -Path (Join-Path $tmp $asset) -DestinationPath $tmp -Force
    New-Item -ItemType Directory -Force -Path $Dir | Out-Null
    Copy-Item (Join-Path $tmp 'spell.exe') (Join-Path $Dir 'spell.exe') -Force
    Write-Host "Installed $(Join-Path $Dir 'spell.exe') ($Version)"

    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (-not $userPath) { $userPath = '' }
    $entries = $userPath -split ';' | Where-Object { $_ -ne '' }
    if ($entries -notcontains $Dir) {
        [Environment]::SetEnvironmentVariable('Path', (($entries + $Dir) -join ';'), 'User')
        Write-Host "Added $Dir to your user PATH (restart your terminal to pick it up)."
    }
    Write-Host 'Next: spell list, then spell add gh docker aws'
}
finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
