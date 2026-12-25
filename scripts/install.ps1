# Install the spell CLI on Windows.
#
# Usage (PowerShell):
#   irm https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.ps1 | iex
#   & ([scriptblock]::Create((irm https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.ps1))) -Upgrade
#   & ([scriptblock]::Create((irm https://raw.githubusercontent.com/spell-cli/spell/master/scripts/install.ps1))) -Downgrade -Version v1.8.0
#   .\scripts\install.ps1 [-Upgrade | -Downgrade] [-Version v1.0.0] [-Dir "$env:LOCALAPPDATA\Programs\spell"] [-NoPath] [-NoCompletion] [-NoPredictor]
#
# Options:
#   -Upgrade               upgrade an existing install to the latest release
#                          (or to -Version when it is newer)
#   -Downgrade             downgrade an existing install to an older release;
#                          requires -Version vX.Y.Z (or SPELL_VERSION)
#   -Version vX.Y.Z        install a specific release tag
#   -Dir DIR               install directory
#
# Environment:
#   SPELL_VERSION          release tag to install (default: latest)
#   SPELL_INSTALL_DIR      install directory (default: %LOCALAPPDATA%\Programs\spell)
#   SPELL_NO_MODIFY_PATH   set to a non-empty value to skip PATH updates
#   SPELL_NO_COMPLETION    set to a non-empty value to skip PowerShell completion
#                          and the predictive IntelliSense module
#   SPELL_NO_PREDICTOR     set to a non-empty value to skip the SpellPredictor
#                          module only (tab completion is still installed)
#
# The installer adds the install directory to the user PATH and the current
# session PATH, installs PowerShell completion and the SpellPredictor module
# into the install directory, and adds a source block to the current user's
# profile. When PowerShell 7.2 or newer (pwsh) is available, the same block is
# added to the PowerShell 7 current user profile so PowerShell 7.2+ gets
# predictive IntelliSense while Windows PowerShell 5.1 keeps tab completion.
param(
    [string]$Version = $env:SPELL_VERSION,
    [string]$Dir = $env:SPELL_INSTALL_DIR,
    [switch]$Upgrade,
    [switch]$Downgrade,
    [switch]$NoPath,
    [switch]$NoCompletion,
    [switch]$NoPredictor
)

$ErrorActionPreference = 'Stop'
$repo = 'spell-cli/spell'

if (-not [string]::IsNullOrEmpty($env:SPELL_NO_MODIFY_PATH)) { $NoPath = $true }
if (-not [string]::IsNullOrEmpty($env:SPELL_NO_COMPLETION)) { $NoCompletion = $true }
if (-not [string]::IsNullOrEmpty($env:SPELL_NO_PREDICTOR)) { $NoPredictor = $true }

# Resolve a directory to a full path without a trailing separator (except for
# a drive or share root).
function Resolve-FullDirectory {
    param([string]$Path)
    $resolved = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Path)
    $full = [System.IO.Path]::GetFullPath($resolved)
    $root = [System.IO.Path]::GetPathRoot($full)
    if ($full.Length -gt $root.Length) {
        $full = $full.TrimEnd([char[]]@('\', '/'))
    }
    return $full
}

# Normalize a PATH entry for comparison: trim whitespace and quotes, and drop
# trailing separators. Comparison is case-insensitive on Windows.
function Get-PathEntryKey {
    param([string]$Entry)
    if ($null -eq $Entry) { return '' }
    $value = $Entry.Trim()
    if ($value.Length -ge 2 -and $value.StartsWith('"') -and $value.EndsWith('"')) {
        $value = $value.Substring(1, $value.Length - 2).Trim()
    }
    $trimmed = $value.TrimEnd([char[]]@('\', '/'))
    if ($trimmed -eq '') { return $value }
    return $trimmed
}

function Test-PathContains {
    param(
        [string[]]$Entries,
        [string]$Directory
    )
    $key = Get-PathEntryKey $Directory
    foreach ($entry in $Entries) {
        if ([string]::Equals((Get-PathEntryKey $entry), $key, [StringComparison]::OrdinalIgnoreCase)) {
            return $true
        }
    }
    return $false
}

# Append Directory to the user PATH in the registry when missing. Empty
# entries are dropped and the order of existing entries is preserved.
function Add-ToUserPath {
    param([string]$Directory)
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    $entries = @()
    if (-not [string]::IsNullOrEmpty($userPath)) {
        $entries = @($userPath -split ';' | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    }
    if (Test-PathContains -Entries $entries -Directory $Directory) { return $false }
    $newPath = (@($entries) + $Directory) -join ';'
    [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
    return $true
}

# Prepend Directory to the current process PATH when missing so spell works
# immediately in this session.
function Add-ToProcessPath {
    param([string]$Directory)
    $processPath = [Environment]::GetEnvironmentVariable('Path', 'Process')
    $entries = @()
    if (-not [string]::IsNullOrEmpty($processPath)) {
        $entries = @($processPath -split ';' | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    }
    if (Test-PathContains -Entries $entries -Directory $Directory) { return $false }
    $newPath = (@($Directory) + $entries) -join ';'
    [Environment]::SetEnvironmentVariable('Path', $newPath, 'Process')
    $env:Path = $newPath
    return $true
}

# Replace an existing "# >>> spell >>>" ... "# <<< spell <<<" block in
# FilePath with BlockLines, append it when missing, and drop duplicate or
# unterminated blocks. Returns $true when the file was changed.
function Update-MarkerBlock {
    param(
        [string]$FilePath,
        [string[]]$BlockLines
    )
    $existing = ''
    $hasBom = $false
    if ([System.IO.File]::Exists($FilePath)) {
        $bytes = [System.IO.File]::ReadAllBytes($FilePath)
        if ($bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF) {
            $hasBom = $true
        }
        $existing = [System.IO.File]::ReadAllText($FilePath)
    }

    $newline = [Environment]::NewLine
    if ($existing.Length -gt 0) {
        if ($existing.Contains("`r`n")) { $newline = "`r`n" }
        elseif ($existing.Contains("`n")) { $newline = "`n" }
    }

    $lines = New-Object System.Collections.Generic.List[string]
    if ($existing.Length -gt 0) {
        $split = [regex]::Split($existing, "\r?\n")
        $count = $split.Length
        if ($count -gt 0 -and $split[$count - 1] -eq '') { $count-- }
        for ($i = 0; $i -lt $count; $i++) {
            $lines.Add([string]$split[$i])
        }
    }

    $output = New-Object System.Collections.Generic.List[string]
    $pending = New-Object System.Collections.Generic.List[string]
    $inBlock = $false
    $replaced = $false
    foreach ($line in $lines) {
        if ($inBlock) {
            $pending.Add($line)
            if ($line -eq '# <<< spell <<<') {
                $inBlock = $false
                if (-not $replaced) {
                    $same = ($pending.Count -eq $BlockLines.Length)
                    if ($same) {
                        for ($i = 0; $i -lt $pending.Count; $i++) {
                            if ($pending[$i] -ne $BlockLines[$i]) {
                                $same = $false
                                break
                            }
                        }
                    }
                    if ($same) {
                        foreach ($item in $pending) { $output.Add($item) }
                    } else {
                        foreach ($item in $BlockLines) { $output.Add($item) }
                    }
                    $replaced = $true
                }
                $pending.Clear()
            }
            continue
        }
        if ($line -eq '# >>> spell >>>') {
            $inBlock = $true
            $pending.Add($line)
            continue
        }
        $output.Add($line)
    }
    if (-not $replaced) {
        foreach ($item in $BlockLines) { $output.Add($item) }
    }

    $text = ''
    if ($output.Count -gt 0) {
        $text = ($output -join $newline) + $newline
    }
    if ($text -eq $existing) { return $false }

    $parent = [System.IO.Path]::GetDirectoryName($FilePath)
    if ($parent -and -not [System.IO.Directory]::Exists($parent)) {
        [System.IO.Directory]::CreateDirectory($parent) | Out-Null
    }
    $encoding = New-Object System.Text.UTF8Encoding($hasBom)
    [System.IO.File]::WriteAllText($FilePath, $text, $encoding)
    return $true
}

# Return the lowercase SHA-256 digest recorded for FileName in a
# SHA256SUMS.txt file ("<sha256>  <filename>" lines), or $null when the entry
# is missing. A leading "*" binary marker before the filename is accepted too.
function Get-ChecksumEntry {
    param(
        [string]$SumsFile,
        [string]$FileName
    )
    $pattern = " [ *]$([regex]::Escape($FileName))$"
    $line = Get-Content -LiteralPath $SumsFile | Where-Object { $_ -match $pattern } | Select-Object -First 1
    if (-not $line) { return $null }
    return (($line -split '\s+')[0]).ToLowerInvariant()
}

# Compute the lowercase SHA-256 digest of Path.
function Get-Sha256 {
    param([string]$Path)
    return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

# Compare two release tags such as v1.8.1 and return -1, 0, or 1. Numeric
# major.minor.patch components compare in order and a prerelease suffix sorts
# before the corresponding final release.
function Compare-SemVer {
    param([string]$A, [string]$B)
    $left = ([string]$A).Trim()
    $right = ([string]$B).Trim()
    if ($left.StartsWith('v', [StringComparison]::OrdinalIgnoreCase)) { $left = $left.Substring(1) }
    if ($right.StartsWith('v', [StringComparison]::OrdinalIgnoreCase)) { $right = $right.Substring(1) }
    $leftPre = ''
    $rightPre = ''
    $idx = $left.IndexOf('-')
    if ($idx -ge 0) { $leftPre = $left.Substring($idx + 1); $left = $left.Substring(0, $idx) }
    $idx = $right.IndexOf('-')
    if ($idx -ge 0) { $rightPre = $right.Substring($idx + 1); $right = $right.Substring(0, $idx) }
    $idx = $left.IndexOf('+')
    if ($idx -ge 0) { $left = $left.Substring(0, $idx) }
    $idx = $right.IndexOf('+')
    if ($idx -ge 0) { $right = $right.Substring(0, $idx) }
    $av = @($left.Split('.'))
    $bv = @($right.Split('.'))
    $n = [Math]::Max($av.Length, $bv.Length)
    for ($i = 0; $i -lt $n; $i++) {
        $x = 0
        $y = 0
        if ($i -lt $av.Length) { [void][int]::TryParse($av[$i], [ref]$x) }
        if ($i -lt $bv.Length) { [void][int]::TryParse($bv[$i], [ref]$y) }
        if ($x -gt $y) { return 1 }
        if ($x -lt $y) { return -1 }
    }
    if ($leftPre -eq $rightPre) { return 0 }
    if ($leftPre -eq '') { return 1 }
    if ($rightPre -eq '') { return -1 }
    return [Math]::Sign([string]::CompareOrdinal($leftPre, $rightPre))
}

# Return the installed spell version tag from ExePath, or $null when no
# installed binary exists there or it cannot report a version.
function Get-InstalledSpellVersion {
    param([string]$ExePath)
    if (-not [System.IO.File]::Exists($ExePath)) { return $null }
    $oldEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $raw = & $ExePath --version 2>$null
        if ($null -ne $raw) {
            foreach ($line in @($raw)) {
                $text = ([string]$line).Trim()
                if ($text -match '(?i)^spell\s+(\S+)$') { return $Matches[1] }
            }
        }
    } catch {
        return $null
    } finally {
        $ErrorActionPreference = $oldEap
    }
    return $null
}

# Stop only background spell completion daemons so the Windows executable can
# be replaced. Interactive spell sessions keep running.
function Stop-SpellCompletionDaemon {
    try {
        $processes = Get-CimInstance Win32_Process -Filter "Name='spell.exe'" -ErrorAction Stop
        foreach ($proc in @($processes)) {
            $cmd = [string]$proc.CommandLine
            if ($cmd -match '(?i)\bcomplete\b.*\s--serve\b') {
                try {
                    Stop-Process -Id ([int]$proc.ProcessId) -Force -ErrorAction SilentlyContinue
                } catch {
                    # Best effort; the replacement attempt reports a real lock.
                }
            }
        }
    } catch {
        # CIM may be unavailable in constrained environments; try the copy.
    }
}

# Replace the installed executable. Stop completion daemons first, then retry
# through a rename when another process briefly holds the target file.
function Copy-SpellExecutable {
    param([string]$Source, [string]$Destination)
    Stop-SpellCompletionDaemon
    $firstError = $null
    try {
        [System.IO.File]::Copy($Source, $Destination, $true)
        return
    } catch {
        $firstError = $_.Exception.Message
    }
    Start-Sleep -Milliseconds 250
    try {
        [System.IO.File]::Copy($Source, $Destination, $true)
        return
    } catch {
        $secondError = $_.Exception.Message
    }
    $backup = $Destination + '.old'
    try {
        if ([System.IO.File]::Exists($backup)) { [System.IO.File]::Delete($backup) }
        if ([System.IO.File]::Exists($Destination)) { [System.IO.File]::Move($Destination, $backup) }
        [System.IO.File]::Copy($Source, $Destination, $false)
        if ([System.IO.File]::Exists($backup)) {
            try { [System.IO.File]::Delete($backup) } catch { }
        }
    } catch {
        if ([System.IO.File]::Exists($backup) -and -not [System.IO.File]::Exists($Destination)) {
            try { [System.IO.File]::Move($backup, $Destination) } catch { }
        }
        throw "Could not replace $Destination ($firstError; $secondError; $($_.Exception.Message))"
    }
}

# Download SpellPredictor.psd1 and SpellPredictor.dll from BaseUrl into
# TempDir, verify both against SumsFile, and only then publish them into
# TargetDir\SpellPredictor using temp files plus replace or move. Returns
# $true when both files were installed. Missing assets, missing checksums, and
# checksum mismatches print a warning and return $false without touching
# TargetDir, so older releases without the module keep working.
function Install-SpellPredictor {
    param(
        [string]$BaseUrl,
        [string]$SumsFile,
        [string]$TempDir,
        [string]$TargetDir
    )
    $names = @('SpellPredictor.psd1', 'SpellPredictor.dll')
    foreach ($name in $names) {
        $download = Join-Path $TempDir $name
        try {
            Invoke-WebRequest -Uri "$BaseUrl/$name" -OutFile $download -UseBasicParsing
        } catch {
            Write-Warning "SpellPredictor is not available in this release ($name): $($_.Exception.Message); skipping predictive IntelliSense."
            return $false
        }
        $expected = Get-ChecksumEntry -SumsFile $SumsFile -FileName $name
        if (-not $expected) {
            Write-Warning "checksum for $name is missing from SHA256SUMS.txt; skipping SpellPredictor predictive IntelliSense."
            return $false
        }
        $actual = Get-Sha256 -Path $download
        if ($actual -ne $expected) {
            Write-Warning "checksum mismatch for $name (expected $expected, got $actual); skipping SpellPredictor predictive IntelliSense."
            return $false
        }
    }

    $predictorDir = Join-Path $TargetDir 'SpellPredictor'
    $createdDir = $false
    $tempFiles = New-Object System.Collections.Generic.List[string]
    $placedFiles = New-Object System.Collections.Generic.List[string]
    try {
        if (-not [System.IO.Directory]::Exists($predictorDir)) {
            [System.IO.Directory]::CreateDirectory($predictorDir) | Out-Null
            $createdDir = $true
        }
        foreach ($name in $names) {
            $destination = Join-Path $predictorDir $name
            $tmpDestination = $destination + '.tmp'
            $tempFiles.Add($tmpDestination)
            [System.IO.File]::Copy((Join-Path $TempDir $name), $tmpDestination, $true)
            if ([System.IO.File]::Exists($destination)) {
                [System.IO.File]::Replace($tmpDestination, $destination, [NullString]::Value)
            } else {
                [System.IO.File]::Move($tmpDestination, $destination)
                $placedFiles.Add($destination)
            }
        }
        return $true
    } catch {
        $message = $_.Exception.Message
        foreach ($tmpFile in $tempFiles) {
            if ([System.IO.File]::Exists($tmpFile)) {
                Remove-Item -Force -LiteralPath $tmpFile -ErrorAction SilentlyContinue
            }
        }
        foreach ($placed in $placedFiles) {
            if ([System.IO.File]::Exists($placed)) {
                Remove-Item -Force -LiteralPath $placed -ErrorAction SilentlyContinue
            }
        }
        if ($createdDir -and [System.IO.Directory]::Exists($predictorDir)) {
            try {
                if (@([System.IO.Directory]::GetFileSystemEntries($predictorDir)).Count -eq 0) {
                    [System.IO.Directory]::Delete($predictorDir)
                }
            } catch {
                # Best effort cleanup only.
            }
        }
        Write-Warning "Could not install SpellPredictor module: $message; skipping predictive IntelliSense."
        return $false
    }
}

# Locate a PowerShell 7.2 or newer pwsh executable. Checks pwsh on PATH first,
# then the standard Windows install locations. Returns a hashtable with Path
# and Version, or $null when no suitable pwsh is available.
function Get-PwshRuntime {
    $candidates = New-Object System.Collections.Generic.List[string]
    try {
        $cmd = Get-Command pwsh -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($cmd) {
            $candidate = $null
            if ($cmd.PSObject.Properties['Path'] -and -not [string]::IsNullOrWhiteSpace([string]$cmd.Path)) {
                $candidate = [string]$cmd.Path
            } elseif ($cmd.PSObject.Properties['Source'] -and -not [string]::IsNullOrWhiteSpace([string]$cmd.Source)) {
                $candidate = [string]$cmd.Source
            }
            if (-not [string]::IsNullOrWhiteSpace($candidate)) { $candidates.Add($candidate) }
        }
    } catch {
        # Fall through to the standard install locations.
    }
    if (-not [string]::IsNullOrEmpty($env:ProgramFiles)) {
        $candidates.Add((Join-Path $env:ProgramFiles 'PowerShell\7\pwsh.exe'))
    }
    if (-not [string]::IsNullOrEmpty($env:LOCALAPPDATA)) {
        $candidates.Add((Join-Path $env:LOCALAPPDATA 'Microsoft\WindowsApps\pwsh.exe'))
    }

    $seen = @{}
    foreach ($candidate in $candidates) {
        if ([string]::IsNullOrWhiteSpace($candidate)) { continue }
        $key = $candidate.ToLowerInvariant()
        if ($seen.ContainsKey($key)) { continue }
        $seen[$key] = $true
        # Standard install locations are only usable when the file exists.
        if (-not (Test-Path -LiteralPath $candidate -PathType Leaf)) { continue }
        $versionText = $null
        $oldEap = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try {
            $raw = & $candidate -NoProfile -NonInteractive -Command '$PSVersionTable.PSVersion.ToString()' 2>$null
            if ($null -ne $raw) {
                $first = @($raw | Where-Object { -not [string]::IsNullOrWhiteSpace([string]$_) }) | Select-Object -First 1
                if ($null -ne $first) { $versionText = ([string]$first).Trim() }
            }
        } catch {
            $versionText = $null
        } finally {
            $ErrorActionPreference = $oldEap
        }
        if ([string]::IsNullOrWhiteSpace($versionText)) { continue }
        $parsed = $null
        if (-not [version]::TryParse($versionText, [ref]$parsed)) { continue }
        if ($parsed -lt [version]'7.2') { continue }
        return @{ Path = $candidate; Version = $parsed }
    }
    return $null
}

# Return the PowerShell 7 current user profile path reported by PwshPath.
# Falls back to Documents\PowerShell\Microsoft.PowerShell_profile.ps1 when the
# query fails or returns nothing.
function Get-PwshProfilePath {
    param([string]$PwshPath)
    $profilePath = $null
    $oldEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $raw = & $PwshPath -NoProfile -NonInteractive -Command '$PROFILE.CurrentUserCurrentHost' 2>$null
        if ($null -ne $raw) {
            $first = @($raw | Where-Object { -not [string]::IsNullOrWhiteSpace([string]$_) }) | Select-Object -First 1
            if ($null -ne $first) { $profilePath = ([string]$first).Trim() }
        }
    } catch {
        $profilePath = $null
    } finally {
        $ErrorActionPreference = $oldEap
    }
    if ([string]::IsNullOrWhiteSpace($profilePath)) {
        $documents = [Environment]::GetFolderPath('MyDocuments')
        if (-not [string]::IsNullOrWhiteSpace($documents)) {
            $profilePath = Join-Path $documents 'PowerShell\Microsoft.PowerShell_profile.ps1'
        }
    }
    return $profilePath
}

if (-not $Dir -or $Dir -eq '') {
    $Dir = Join-Path $env:LOCALAPPDATA 'Programs\spell'
}
if ([string]::IsNullOrWhiteSpace($Dir)) {
    throw 'install directory is empty; pass -Dir or set SPELL_INSTALL_DIR'
}
$Dir = Resolve-FullDirectory $Dir

if ($Upgrade -and $Downgrade) {
    throw 'Use either -Upgrade or -Downgrade, not both.'
}
$spellExe = Join-Path $Dir 'spell.exe'
$currentVersion = $null
if ($Upgrade -or $Downgrade) {
    $currentVersion = Get-InstalledSpellVersion -ExePath $spellExe
    if ([string]::IsNullOrWhiteSpace($currentVersion)) {
        throw "no existing spell installation found at $spellExe; run the installer without -Upgrade or -Downgrade"
    }
    if ($Downgrade -and ([string]::IsNullOrWhiteSpace($Version) -or $Version -eq 'latest')) {
        throw '-Downgrade requires -Version vX.Y.Z (or SPELL_VERSION).'
    }
}

if (-not $Version -or $Version -eq '') {
    # Follow the latest release page to find its tag. Windows PowerShell
    # exposes the final URI as BaseResponse.ResponseUri while PowerShell 7
    # exposes it as BaseResponse.RequestMessage.RequestUri. Fall back to the
    # GitHub API when neither is available.
    $location = ''
    try {
        $resp = Invoke-WebRequest -Uri "https://github.com/$repo/releases/latest" -UseBasicParsing -ErrorAction Stop
        try {
            $location = [string]$resp.BaseResponse.ResponseUri.AbsoluteUri
        } catch {
            $location = ''
        }
        if ([string]::IsNullOrWhiteSpace($location)) {
            try {
                $location = [string]$resp.BaseResponse.RequestMessage.RequestUri.AbsoluteUri
            } catch {
                $location = ''
            }
        }
    } catch {
        $location = ''
    }
    if ([string]::IsNullOrWhiteSpace($location)) {
        try {
            $apiResp = Invoke-WebRequest -Uri "https://api.github.com/repos/$repo/releases/latest" -UseBasicParsing -Headers @{ 'User-Agent' = 'spell-installer' } -ErrorAction Stop
            $apiTag = [string](($apiResp.Content | ConvertFrom-Json).tag_name)
            if (-not [string]::IsNullOrWhiteSpace($apiTag)) {
                $location = '/tag/' + $apiTag
            }
        } catch {
            $location = ''
        }
    }
    if ($location -match '/tag/([^/?#]+)') {
        $Version = $Matches[1]
    }
}
if (-not $Version -or $Version -eq 'latest') {
    throw 'could not resolve the latest release tag; pass -Version vX.Y.Z'
}

if ($Upgrade -or $Downgrade) {
    $cmp = Compare-SemVer -A $Version -B $currentVersion
    if ($Upgrade) {
        if ($cmp -le 0) {
            if ($cmp -eq 0) {
                Write-Host "spell is already up to date ($currentVersion)."
                return
            }
            throw "target $Version is older than installed $currentVersion; use -Downgrade -Version $Version"
        }
        Write-Host "Upgrading spell $currentVersion -> $Version..."
    } else {
        if ($cmp -ge 0) {
            if ($cmp -eq 0) {
                Write-Host "spell is already at $currentVersion."
                return
            }
            throw "target $Version is newer than installed $currentVersion; use -Upgrade"
        }
        Write-Host "Downgrading spell $currentVersion -> $Version..."
    }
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
    $expected = Get-ChecksumEntry -SumsFile (Join-Path $tmp 'SHA256SUMS.txt') -FileName $asset
    if (-not $expected) { throw "checksum for $asset is missing from SHA256SUMS.txt" }
    $actual = Get-Sha256 -Path (Join-Path $tmp $asset)
    if ($actual -ne $expected) {
        throw "checksum mismatch for $asset (expected $expected, got $actual)"
    }

    Expand-Archive -Path (Join-Path $tmp $asset) -DestinationPath $tmp -Force
    New-Item -ItemType Directory -Force -Path $Dir | Out-Null
    Copy-SpellExecutable -Source (Join-Path $tmp 'spell.exe') -Destination $spellExe
    Write-Host "Installed $spellExe ($Version)"

    $userPathOk = $false
    $sessionPathOk = $false
    if ($NoPath) {
        Write-Host 'PATH was not modified (-NoPath or SPELL_NO_MODIFY_PATH is set).'
        Write-Host "Add it manually: `$env:Path = `"$Dir;`$env:Path`""
    } else {
        try {
            if (Add-ToUserPath $Dir) {
                Write-Host "Added $Dir to your user PATH."
            } else {
                Write-Host "$Dir is already in your user PATH."
            }
            $userPathOk = $true
        } catch {
            Write-Warning "Could not update your user PATH: $($_.Exception.Message)"
        }
        try {
            if (Add-ToProcessPath $Dir) {
                Write-Host "Added $Dir to PATH for this session."
            } else {
                Write-Host "$Dir is already on PATH in this session."
            }
            $sessionPathOk = $true
        } catch {
            Write-Warning "Could not update PATH for this session: $($_.Exception.Message)"
        }
    }

    $predictorInstalled = $false
    $predictorDir = Join-Path $Dir 'SpellPredictor'
    if ($NoCompletion) {
        # Completion and predictive IntelliSense are both skipped.
    } elseif ($NoPredictor) {
        Write-Host 'SpellPredictor predictive IntelliSense was skipped (-NoPredictor or SPELL_NO_PREDICTOR is set).'
    } else {
        try {
            $predictorInstalled = Install-SpellPredictor -BaseUrl $base -SumsFile (Join-Path $tmp 'SHA256SUMS.txt') -TempDir $tmp -TargetDir $Dir
        } catch {
            Write-Warning "Could not install SpellPredictor module: $($_.Exception.Message); skipping predictive IntelliSense."
            $predictorInstalled = $false
        }
        if ($predictorInstalled) {
            Write-Host "Installed SpellPredictor module to $predictorDir."
        }
    }

    $completionInstalled = $false
    $profileOk = $false
    $pwshProfileOk = $false
    $completionFile = Join-Path $Dir 'completion.ps1'
    if ($NoCompletion) {
        Write-Host 'PowerShell completion was skipped (-NoCompletion or SPELL_NO_COMPLETION is set).'
    } else {
        $raw = $null
        $exitCode = 1
        $oldEap = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try {
            $raw = & $spellExe completion powershell 2>$null
            $exitCode = $LASTEXITCODE
        } catch {
            $raw = $null
            $exitCode = 1
        } finally {
            $ErrorActionPreference = $oldEap
        }
        # Older spell binaries treat "completion powershell" as an unknown
        # command and print unrelated text with exit status 0, so require the
        # output to look like a Register-ArgumentCompleter script for spell.
        $joined = ''
        if ($exitCode -eq 0 -and $null -ne $raw) {
            $joined = (@($raw) -join [Environment]::NewLine)
        }
        $validScript = (-not [string]::IsNullOrWhiteSpace($joined)) -and
            ($joined -match '(?i)Register-ArgumentCompleter') -and
            ($joined -match '(?i)spell')
        if (-not $validScript) {
            $joined = ''
        }
        if (-not [string]::IsNullOrWhiteSpace($joined)) {
            try {
                $text = $joined
                if (-not $text.EndsWith("`n")) { $text += [Environment]::NewLine }
                $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
                $tmpCompletion = $completionFile + '.tmp'
                [System.IO.File]::WriteAllText($tmpCompletion, $text, $utf8NoBom)
                if ([System.IO.File]::Exists($completionFile)) {
                    # [NullString]::Value passes a real null backup path on
                    # Windows PowerShell 5.1, where $null would become "".
                    [System.IO.File]::Replace($tmpCompletion, $completionFile, [NullString]::Value)
                } else {
                    [System.IO.File]::Move($tmpCompletion, $completionFile)
                }
                $completionInstalled = $true
                Write-Host "Installed PowerShell completion to $completionFile."
            } catch {
                Write-Warning "Could not write ${completionFile}: $($_.Exception.Message)"
                $tmpCompletion = $completionFile + '.tmp'
                if ([System.IO.File]::Exists($tmpCompletion)) {
                    Remove-Item -Force -LiteralPath $tmpCompletion -ErrorAction SilentlyContinue
                }
            }
        } else {
            Write-Warning "Could not install PowerShell completion (run: `"$spellExe`" completion powershell)."
        }

        if ($completionInstalled) {
            if ($PROFILE -and $PROFILE.Trim() -ne '') {
                try {
                    $profilePath = $PROFILE
                    $escapedCompletion = $completionFile.Replace("'", "''")
                    $block = @(
                        '# >>> spell >>>',
                        "if (Test-Path '$escapedCompletion') { . '$escapedCompletion' }",
                        '# <<< spell <<<'
                    )
                    if (Update-MarkerBlock -FilePath $profilePath -BlockLines $block) {
                        Write-Host "Updated PowerShell profile $profilePath."
                    } else {
                        Write-Host "PowerShell profile $profilePath is already up to date."
                    }
                    $profileOk = $true
                } catch {
                    Write-Warning "Could not update PowerShell profile ${PROFILE}: $($_.Exception.Message)"
                }
            } else {
                Write-Warning "PROFILE is not set; add this to your PowerShell profile: . '$completionFile'"
            }

            # PowerShell 7.2+ (pwsh) reads its own current user profile, so
            # add the same source block there when pwsh is available. Older
            # PowerShell 7 builds are skipped because they do not support
            # predictive IntelliSense.
            $pwshRuntime = $null
            try {
                $pwshRuntime = Get-PwshRuntime
            } catch {
                $pwshRuntime = $null
            }
            if ($null -ne $pwshRuntime) {
                Write-Host "Found PowerShell $($pwshRuntime.Version) at $($pwshRuntime.Path)."
                $pwshProfile = Get-PwshProfilePath -PwshPath $pwshRuntime.Path
                if (-not [string]::IsNullOrWhiteSpace($pwshProfile)) {
                    try {
                        $escapedPwshCompletion = $completionFile.Replace("'", "''")
                        $pwshBlock = @(
                            '# >>> spell >>>',
                            "if (Test-Path '$escapedPwshCompletion') { . '$escapedPwshCompletion' }",
                            '# <<< spell <<<'
                        )
                        if (Update-MarkerBlock -FilePath $pwshProfile -BlockLines $pwshBlock) {
                            Write-Host "Updated PowerShell 7 profile $pwshProfile."
                        } else {
                            Write-Host "PowerShell 7 profile $pwshProfile is already up to date."
                        }
                        $pwshProfileOk = $true
                    } catch {
                        Write-Warning "Could not update PowerShell 7 profile ${pwshProfile}: $($_.Exception.Message)"
                    }
                } else {
                    Write-Warning "Could not determine the PowerShell 7 profile path; add this to your pwsh profile: . '$completionFile'"
                }
            } else {
                Write-Host 'PowerShell 7.2 or newer was not found; skipping PowerShell 7 profile setup.'
            }
        }
    }

    Write-Host ''
    if ($NoPath) {
        Write-Host 'spell is not on PATH yet; add it manually with the command above.'
    } elseif ($userPathOk -and $sessionPathOk) {
        Write-Host 'spell is on PATH now in this session and in new terminals.'
    } elseif ($sessionPathOk) {
        Write-Host 'spell is on PATH in this session, but your user PATH was not updated; new terminals may not find it.'
    } elseif ($userPathOk) {
        Write-Host 'spell is on PATH in new terminals; restart this terminal to use it now.'
    } else {
        Write-Host 'spell is installed, but PATH could not be updated; add it manually with the command above.'
    }
    if ($profileOk) {
        Write-Host 'PowerShell completion is installed and will load the next time a PowerShell profile is loaded.'
    } elseif ($completionInstalled) {
        Write-Host "PowerShell completion was written to $completionFile but was not added to your profile."
    } elseif ($NoCompletion) {
        Write-Host 'PowerShell completion was skipped.'
    } else {
        Write-Host 'PowerShell completion was not installed.'
    }
    if ($NoCompletion) {
        Write-Host 'SpellPredictor predictive IntelliSense was skipped because completion was skipped.'
    } elseif ($predictorInstalled) {
        Write-Host "SpellPredictor predictive IntelliSense module installed in $predictorDir."
        if ($pwshProfileOk) {
            Write-Host 'PowerShell 7.2+ (PSReadLine 2.2.2+) now shows live suggestions as you type.'
            Write-Host 'Tab/Right/Up/Down navigate and accept suggestions; press F2 to switch between the dropdown list and inline ghost text.'
        } else {
            Write-Host 'PowerShell 7.2+ (PSReadLine 2.2.2+) will use it automatically once pwsh loads the completion script.'
        }
        Write-Host 'Windows PowerShell 5.1 keeps tab completion (for example: spell git comm<TAB>).'
    } elseif ($NoPredictor) {
        Write-Host 'SpellPredictor predictive IntelliSense was skipped; PowerShell 7.2+ falls back to tab completion and Windows PowerShell 5.1 keeps tab completion.'
    } else {
        Write-Host 'SpellPredictor predictive IntelliSense was not installed (unavailable or failed verification); PowerShell 7.2+ falls back to tab completion.'
    }
    Write-Host 'Restart PowerShell or open a new terminal, then run: spell list'
    Write-Host 'Next: spell add gh docker aws'
}
finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
