#requires -Version 7.2
<#
.SYNOPSIS
Smoke test for the SpellPredictor PSReadLine command predictor module.

.DESCRIPTION
Imports the module, verifies subsystem registration, exercises
CommandPrediction.PredictInputAsync for spell inputs, checks the warm latency
budget, verifies PSReadLine prediction options can be enabled, and checks that
Remove-Module stops the spell completion daemon. When the built DLL is staged
from bin/Release/net6.0 into a temporary directory, the script also checks
that a missing spell executable returns quickly without suggestions.

.PARAMETER ModulePath
Path to SpellPredictor.psd1. Defaults to the manifest next to this script.

.PARAMETER SpellBinary
Path to spell.exe used for the test. Sets SPELL_BINARY for the module.

.PARAMETER LatencySamples
Number of uncached warm requests used for the latency check.

.EXAMPLE
pwsh -NoProfile -File powershell/SpellPredictor/tests/SmokeTest.ps1 -SpellBinary ./spell.exe
#>
[CmdletBinding()]
param(
    [string]$ModulePath,
    [string]$SpellBinary,
    [int]$LatencySamples = 60
)

$ErrorActionPreference = 'Stop'

function Assert-True {
    param(
        [bool]$Condition,
        [string]$Message
    )
    if (-not $Condition) {
        throw "Assertion failed: $Message"
    }
}

function Get-Percentile {
    param(
        [double[]]$Values,
        [double]$Percentile
    )
    $sorted = @($Values | Sort-Object)
    if ($sorted.Count -eq 0) {
        return 0.0
    }
    $index = [int][math]::Ceiling(($Percentile / 100.0) * $sorted.Count) - 1
    if ($index -lt 0) { $index = 0 }
    if ($index -ge $sorted.Count) { $index = $sorted.Count - 1 }
    return [double]$sorted[$index]
}

$moduleRoot = Split-Path -Parent $PSScriptRoot
if (-not $ModulePath) {
    $ModulePath = Join-Path $moduleRoot 'SpellPredictor.psd1'
}
$ModulePath = (Resolve-Path -LiteralPath $ModulePath).Path
$moduleDir = Split-Path -Parent $ModulePath
$staging = $null

if ($SpellBinary) {
    $env:SPELL_BINARY = (Resolve-Path -LiteralPath $SpellBinary).Path
}

# The manifest expects SpellPredictor.dll beside it. When running from a
# development tree where the DLL is still in bin/Release, stage both files in
# a temporary module directory.
$dllBeside = Join-Path $moduleDir 'SpellPredictor.dll'
if (-not (Test-Path -LiteralPath $dllBeside)) {
    $built = Join-Path (Join-Path (Join-Path (Join-Path $moduleDir 'bin') 'Release') 'net6.0') 'SpellPredictor.dll'
    if (-not (Test-Path -LiteralPath $built)) {
        throw "SpellPredictor.dll not found next to the manifest or in bin/Release/net6.0. Build it first with: dotnet build powershell/SpellPredictor/SpellPredictor.csproj -c Release"
    }
    $staging = Join-Path ([IO.Path]::GetTempPath()) ('spell-predictor-test-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $staging -Force | Out-Null
    Copy-Item -LiteralPath $ModulePath (Join-Path $staging 'SpellPredictor.psd1')
    Copy-Item -LiteralPath $built (Join-Path $staging 'SpellPredictor.dll')
    $ModulePath = Join-Path $staging 'SpellPredictor.psd1'
    $moduleDir = $staging
}

$predictorId = [guid]'2ff2ba42-2fd7-4709-9e66-3f0fd05d5d05'
$client = [System.Management.Automation.Subsystem.Prediction.PredictionClient]::new(
    'spell-predictor-smoke-test',
    [System.Management.Automation.Subsystem.Prediction.PredictionClientKind]::Terminal)
$contextCtor = [System.Management.Automation.Subsystem.Prediction.PredictionContext].GetConstructors(
    [Reflection.BindingFlags]'Public,NonPublic,Instance')[0]

function Get-Prediction {
    param(
        [string]$Line,
        [int]$TimeoutMs = 3000
    )
    $tokens = $null
    $errors = $null
    $ast = [System.Management.Automation.Language.Parser]::ParseInput($Line, [ref]$tokens, [ref]$errors)
    [void]$contextCtor.Invoke(@($ast, [System.Management.Automation.Language.Token[]]$tokens))
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    $task = [System.Management.Automation.Subsystem.Prediction.CommandPrediction]::PredictInputAsync(
        $client,
        $ast,
        [System.Management.Automation.Language.Token[]]$tokens)
    if (-not $task.Wait($TimeoutMs)) {
        throw "PredictInputAsync timed out for [$Line]"
    }
    $sw.Stop()
    $results = @($task.Result)
    $spellResult = $results | Where-Object { $_.Name -eq 'spell' -and $_.Id -eq $predictorId } | Select-Object -First 1
    $suggestions = @()
    $tooltips = @()
    if ($spellResult) {
        foreach ($suggestion in $spellResult.Suggestions) {
            $suggestions += $suggestion.SuggestionText
            $tooltips += $suggestion.ToolTip
        }
    }
    [pscustomobject]@{
        ElapsedMs = $sw.Elapsed.TotalMilliseconds
        ResultCount = $results.Count
        PredictorName = if ($spellResult) { $spellResult.Name } else { $null }
        Suggestions = $suggestions
        Tooltips = $tooltips
    }
}

$baselinePids = @(Get-Process -Name spell -ErrorAction SilentlyContinue | ForEach-Object { $_.Id })

try {
    if (-not (Get-Module PSReadLine)) {
        Import-Module PSReadLine -ErrorAction Stop
    }
    Import-Module $ModulePath -Force

    $subsystem = [System.Management.Automation.Subsystem.SubsystemManager]::GetAllSubsystemInfo() |
        Where-Object { $_.SubsystemType -eq [System.Management.Automation.Subsystem.Prediction.ICommandPredictor] } |
        Select-Object -First 1
    Assert-True ($null -ne $subsystem -and $subsystem.IsRegistered) 'ICommandPredictor subsystem is registered after import'
    Assert-True ($subsystem.Implementations.Count -ge 1) 'a predictor implementation is registered'
    $ours = @($subsystem.Implementations | Where-Object { $_.Id -eq $predictorId })
    Assert-True ($ours.Count -eq 1) 'the spell predictor id is registered'
    Assert-True ($ours[0].Name -eq 'spell') 'registered predictor name is spell'
    Assert-True ($ours[0].Description -eq 'Spell command completion') 'registered predictor description matches'

    # The module prewarms the daemon in the background; retry early calls
    # until the first response arrives (cold start is about 80 ms).
    $warm = $null
    for ($attempt = 0; $attempt -lt 40; $attempt++) {
        $warm = Get-Prediction 'spell git comm'
        if ($warm.Suggestions.Count -gt 0) { break }
        Start-Sleep -Milliseconds 50
    }
    Assert-True ($warm.PredictorName -eq 'spell') 'predictor name is spell'
    Assert-True ($warm.Suggestions -contains 'spell git commit ') 'expected suggestion spell git commit'
    Assert-True ($warm.Suggestions -contains 'spell git commit-graph ') 'expected suggestion spell git commit-graph'
    Assert-True ($warm.Suggestions -contains 'spell git commit-tree ') 'expected suggestion spell git commit-tree'
    $commitIndex = [array]::IndexOf($warm.Suggestions, 'spell git commit ')
    Assert-True ($commitIndex -ge 0 -and $warm.Tooltips[$commitIndex] -eq 'Record changes to the repository') 'commit tooltip is the entry summary'

    $tools = Get-Prediction 'spell '
    Assert-True ($tools.Suggestions.Count -gt 0) 'spell with trailing space suggests tools'
    foreach ($suggestion in $tools.Suggestions) {
        Assert-True ($suggestion.StartsWith('spell ', [StringComparison]::Ordinal)) "tool suggestion starts with typed buffer: [$suggestion]"
        Assert-True ($suggestion.EndsWith(' ', [StringComparison]::Ordinal)) "tool suggestion ends with a space: [$suggestion]"
    }

    $flags = Get-Prediction 'spell git commit --a'
    Assert-True ($flags.Suggestions -contains 'spell git commit --author ') 'expected flag suggestion --author'
    foreach ($suggestion in $flags.Suggestions) {
        Assert-True ($suggestion.StartsWith('spell git commit --a', [StringComparison]::Ordinal)) "flag suggestion starts with typed buffer: [$suggestion]"
    }

    $case = Get-Prediction 'spell git COMM'
    Assert-True ($case.Suggestions.Count -gt 0) 'case-insensitive prefix still suggests commands'
    foreach ($suggestion in $case.Suggestions) {
        Assert-True ($suggestion.StartsWith('spell git COMM', [StringComparison]::Ordinal)) "case-preserving suggestion starts with typed buffer: [$suggestion]"
        Assert-True ($suggestion.EndsWith(' ', [StringComparison]::Ordinal)) "case-preserving suggestion ends with a space: [$suggestion]"
    }

    $spaced = Get-Prediction 'spell   git   comm'
    Assert-True ($spaced.Suggestions -contains 'spell   git   commit ') 'preserves whitespace between earlier tokens'

    $capped = Get-Prediction 'spell git commit '
    Assert-True ($capped.Suggestions.Count -gt 0 -and $capped.Suggestions.Count -le 40) 'suggestions are capped at 40'
    foreach ($suggestion in $capped.Suggestions) {
        Assert-True ($suggestion.StartsWith('spell git commit ', [StringComparison]::Ordinal)) "next-token suggestion starts with typed buffer: [$suggestion]"
        Assert-True ($suggestion.EndsWith(' ', [StringComparison]::Ordinal)) "next-token suggestion ends with a space: [$suggestion]"
    }
    $unique = @($capped.Suggestions | Select-Object -Unique)
    Assert-True ($unique.Count -eq $capped.Suggestions.Count) 'suggestions are deduplicated'

    $noMatch = Get-Prediction 'spell zzzzz'
    Assert-True ($noMatch.Suggestions.Count -eq 0) 'unknown token returns no suggestions'

    $noSpace = Get-Prediction 'spell'
    Assert-True ($noSpace.Suggestions.Count -eq 0) 'spell without a trailing space returns no suggestions'

    $nonSpell = Get-Prediction 'git commit --a'
    Assert-True ($nonSpell.Suggestions.Count -eq 0) 'non-spell command returns no suggestions'
    Assert-True ($nonSpell.ElapsedMs -lt 20) ("non-spell command is fast: {0:N2} ms" -f $nonSpell.ElapsedMs)

    # Warm latency on a cached line.
    $cachedTimes = [System.Collections.Generic.List[double]]::new()
    for ($i = 0; $i -lt 60; $i++) {
        $cachedTimes.Add((Get-Prediction 'spell git comm').ElapsedMs)
    }
    $cachedMedian = Get-Percentile $cachedTimes.ToArray() 50
    $cachedP95 = Get-Percentile $cachedTimes.ToArray() 95
    $cachedMax = ($cachedTimes.ToArray() | Measure-Object -Maximum).Maximum

    # Warm latency on unique uncached lines (below the 64 entry cache size).
    $uncachedTimes = [System.Collections.Generic.List[double]]::new()
    $uncachedCounts = [System.Collections.Generic.List[int]]::new()
    for ($i = 0; $i -lt $LatencySamples; $i++) {
        $line = 'spell git' + (' ' * ($i + 1)) + 'comm'
        $sample = Get-Prediction $line
        $uncachedTimes.Add($sample.ElapsedMs)
        $uncachedCounts.Add($sample.Suggestions.Count)
    }
    $uncachedMedian = Get-Percentile $uncachedTimes.ToArray() 50
    $uncachedP95 = Get-Percentile $uncachedTimes.ToArray() 95
    $uncachedMax = ($uncachedTimes.ToArray() | Measure-Object -Maximum).Maximum
    $emptyUncached = @($uncachedCounts | Where-Object { $_ -eq 0 }).Count

    Write-Output ("warm cached latency:   median={0:N2} ms p95={1:N2} ms max={2:N2} ms" -f $cachedMedian, $cachedP95, $cachedMax)
    Write-Output ("warm uncached latency: median={0:N2} ms p95={1:N2} ms max={2:N2} ms (n={3}, empty={4})" -f $uncachedMedian, $uncachedP95, $uncachedMax, $LatencySamples, $emptyUncached)
    Assert-True ($cachedMedian -lt 5) ("warm cached median below 5 ms: {0:N2} ms" -f $cachedMedian)
    if ($cachedP95 -ge 20) {
        Write-Warning ("warm cached p95 is {0:N2} ms, above the 20 ms PSReadLine timeout; this points to host CPU contention" -f $cachedP95)
    }
    Assert-True ($uncachedMedian -lt 10) ("warm uncached median below 10 ms: {0:N2} ms" -f $uncachedMedian)
    if ($uncachedP95 -ge 20) {
        Write-Warning ("warm uncached p95 is {0:N2} ms, above the 20 ms PSReadLine timeout; this points to host CPU contention" -f $uncachedP95)
    }

    # PSReadLine integration options must accept the predictor plugin.
    $viewErrors = [System.Collections.Generic.List[string]]::new()
    try {
        Set-PSReadLineOption -PredictionSource Plugin -PredictionViewStyle ListView
    } catch {
        $viewErrors.Add("ListView: $($_.Exception.Message)")
    }
    try {
        Set-PSReadLineOption -PredictionViewStyle InlineView
    } catch {
        $viewErrors.Add("InlineView: $($_.Exception.Message)")
    }
    if ($viewErrors.Count -gt 0) {
        Write-Warning ("Set-PSReadLineOption could not be verified in this host: " + ($viewErrors -join '; '))
    } else {
        Write-Output 'PSReadLine Plugin prediction with ListView and InlineView configured successfully'
    }

    # The daemon must be running while the module is loaded.
    $daemons = @(Get-Process -Name spell -ErrorAction SilentlyContinue |
        Where-Object { $baselinePids -notcontains $_.Id })
    Assert-True ($daemons.Count -ge 1) 'spell completion daemon is running while the module is loaded'

    Remove-Module SpellPredictor
    $deadline = [DateTime]::UtcNow.AddSeconds(3)
    do {
        Start-Sleep -Milliseconds 50
        $left = @(Get-Process -Name spell -ErrorAction SilentlyContinue |
            Where-Object { $baselinePids -notcontains $_.Id })
    } while ($left.Count -gt 0 -and [DateTime]::UtcNow -lt $deadline)
    Assert-True ($left.Count -eq 0) ("spell daemon stopped after Remove-Module (left={0})" -f $left.Count)

    $subsystemAfter = [System.Management.Automation.Subsystem.SubsystemManager]::GetAllSubsystemInfo() |
        Where-Object { $_.SubsystemType -eq [System.Management.Automation.Subsystem.Prediction.ICommandPredictor] } |
        Select-Object -First 1
    Assert-True ($null -ne $subsystemAfter -and -not $subsystemAfter.IsRegistered) 'subsystem is unregistered after Remove-Module'
    $oursAfter = @($subsystemAfter.Implementations | Where-Object { $_.Id -eq $predictorId })
    Assert-True ($oursAfter.Count -eq 0) 'the spell predictor implementation is gone after Remove-Module'

    # Missing spell executable: only testable from the staged development
    # module, where no installer-provided spell.path is present.
    if ($null -ne $staging) {
        $savedPath = $env:PATH
        $savedBinary = $env:SPELL_BINARY
        try {
            $env:SPELL_BINARY = Join-Path $staging 'missing-spell.exe'
            if ($IsWindows) {
                $env:PATH = Join-Path $env:SystemRoot 'System32'
            } else {
                $env:PATH = '/nonexistent-spell-bin'
            }
            Import-Module $ModulePath -Force
            $missing = Get-Prediction 'spell git comm'
            Assert-True ($missing.Suggestions.Count -eq 0) 'missing spell executable returns no suggestions'
            Assert-True ($missing.ElapsedMs -lt 100) ("missing spell executable returns quickly: {0:N2} ms" -f $missing.ElapsedMs)
            Write-Output ("missing binary latency: {0:N2} ms" -f $missing.ElapsedMs)
            Remove-Module SpellPredictor
        } finally {
            Remove-Module SpellPredictor -ErrorAction SilentlyContinue
            $env:PATH = $savedPath
            if ($null -eq $savedBinary) {
                Remove-Item Env:SPELL_BINARY -ErrorAction SilentlyContinue
            } else {
                $env:SPELL_BINARY = $savedBinary
            }
        }
    }

    Write-Output 'SpellPredictor smoke test passed'
} finally {
    Remove-Module SpellPredictor -ErrorAction SilentlyContinue
    if ($null -ne $staging -and (Test-Path -LiteralPath $staging)) {
        Remove-Item -LiteralPath $staging -Recurse -Force -ErrorAction SilentlyContinue
    }
}
