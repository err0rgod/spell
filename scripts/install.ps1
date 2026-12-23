# Install the spell CLI on Windows.
#
# Usage (PowerShell):
#   irm https://raw.githubusercontent.com/err0rgod/spell/master/scripts/install.ps1 | iex
#   .\scripts\install.ps1 [-Version v1.0.0] [-Dir "$env:LOCALAPPDATA\Programs\spell"] [-NoPath] [-NoCompletion]
#
# Environment:
#   SPELL_VERSION          release tag to install (default: latest)
#   SPELL_INSTALL_DIR      install directory (default: %LOCALAPPDATA%\Programs\spell)
#   SPELL_NO_MODIFY_PATH   set to a non-empty value to skip PATH updates
#   SPELL_NO_COMPLETION    set to a non-empty value to skip PowerShell completion
#
# The installer adds the install directory to the user PATH and the current
# session PATH, and installs PowerShell completion into the current user's
# profile.
param(
    [string]$Version = $env:SPELL_VERSION,
    [string]$Dir = $env:SPELL_INSTALL_DIR,
    [switch]$NoPath,
    [switch]$NoCompletion
)

$ErrorActionPreference = 'Stop'
$repo = 'err0rgod/spell'

if (-not [string]::IsNullOrEmpty($env:SPELL_NO_MODIFY_PATH)) { $NoPath = $true }
if (-not [string]::IsNullOrEmpty($env:SPELL_NO_COMPLETION)) { $NoCompletion = $true }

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

if (-not $Dir -or $Dir -eq '') {
    $Dir = Join-Path $env:LOCALAPPDATA 'Programs\spell'
}
if ([string]::IsNullOrWhiteSpace($Dir)) {
    throw 'install directory is empty; pass -Dir or set SPELL_INSTALL_DIR'
}
$Dir = Resolve-FullDirectory $Dir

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
    $spellExe = Join-Path $Dir 'spell.exe'
    Copy-Item (Join-Path $tmp 'spell.exe') $spellExe -Force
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

    $completionInstalled = $false
    $profileOk = $false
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
    Write-Host 'Restart PowerShell or open a new terminal, then run: spell list'
    Write-Host 'Next: spell add gh docker aws'
}
finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
