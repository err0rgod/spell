# SpellPredictor

PSReadLine command predictor plugin for [spell](../..). It implements
`System.Management.Automation.Subsystem.Prediction.ICommandPredictor` so
PSReadLine's predictive IntelliSense shows `spell ...` completions as you type
in PowerShell 7.2+.

## Requirements

- PowerShell 7.2 or newer (Core edition) with PSReadLine 2.2.2 or newer.
  PowerShell 7.2 ships PSReadLine 2.1.0 by default; update PSReadLine if
  `Set-PSReadLineOption -PredictionSource Plugin` is not available.
- A `spell` binary built from this repository. `spell complete --serve` is the
  persistent JSON-line completion daemon used by the predictor.
- The .NET SDK (6.0 or newer) to build the module DLL.

Windows PowerShell 5.1 and PSReadLine 2.0 do not support command predictors.
On those hosts keep using the existing `spell completion powershell` tab
completion script; the module manifest requires PowerShell 7.2 and will not
load on Windows PowerShell 5.1.

## Build

From the repository root:

```powershell
dotnet build powershell/SpellPredictor/SpellPredictor.csproj -c Release
```

The build produces `powershell/SpellPredictor/bin/Release/net6.0/SpellPredictor.dll`.
It is a small AnyCPU assembly that references the `System.Management.Automation`
already loaded by PowerShell; no extra runtime files are needed. Do not commit
the DLL, `bin/`, or `obj/`; release packaging builds it.

To import the module, place `SpellPredictor.psd1` and `SpellPredictor.dll`
together in a module directory, for example:

```powershell
$moduleDir = Join-Path $HOME 'Documents/PowerShell/Modules/SpellPredictor/0.1.0'
New-Item -ItemType Directory -Force $moduleDir | Out-Null
Copy-Item powershell/SpellPredictor/SpellPredictor.psd1 $moduleDir
Copy-Item powershell/SpellPredictor/bin/Release/net6.0/SpellPredictor.dll $moduleDir
```

## Locating spell

On every daemon start or restart the module resolves the spell executable in
this order:

1. The `SPELL_BINARY` environment variable, when it names an existing file.
2. A `spell.path` file next to `SpellPredictor.dll` containing the absolute path
   to the executable (one line, optional UTF-8 BOM and whitespace). Installers
   write this file.
3. `spell.exe`, `spell.cmd`, `spell.bat`, or `spell` on `PATH` on Windows;
   `spell` on `PATH` on Unix-like systems.

A `.cmd` or `.bat` launcher found on Windows is run through `cmd.exe /d /s /c`
with the same redirected stdin/stdout/stderr pipes. A failed resolution or
start is retried at most once every 2 seconds.

## Enable prediction

Add this to your PowerShell 7 profile (`$PROFILE`):

```powershell
Import-Module SpellPredictor
Set-PSReadLineOption -PredictionSource Plugin
Set-PSReadLineOption -PredictionViewStyle InlineView   # or ListView
```

With the module imported, typing `spell git comm` predicts
`spell git commit `, `spell git commit-graph `, `spell git commit-tree `, and
so on. Accepted suggestions include a trailing space so the next token can be
typed immediately. The suggestion tooltip is the spellbook entry description
(falling back to the display text).

## How it works

- `Init.OnImport` registers one `SpellPredictor` predictor with
  `SubsystemManager.RegisterSubsystem<ICommandPredictor, SpellPredictor>` and
  starts warming the daemon on a worker thread.
- `SpellPredictor.GetSuggestion` only handles single-line input whose first
  token is `spell` or `spell.exe` (optionally a quoted or rooted path) followed
  by whitespace, with the cursor at the end of the line. The text after the
  command word (at most 256 characters and 1024 UTF-8 bytes) and its UTF-8 byte
  cursor are sent to `spell complete --serve` as one JSON request. Other input
  returns no suggestions without touching the daemon.
- `DaemonClient` keeps one `spell complete --serve` process alive with UTF-8
  redirected pipes and no console window. A background reader thread matches
  JSON responses to pending requests by request id, drains stderr
  asynchronously, and fills a 64-entry LRU cache keyed by line and byte cursor.
- Each prediction has a 12 ms budget measured from method entry with
  `Stopwatch`. PSReadLine enforces a hard 20 ms timeout around the predictor
  call. Warm cached responses return in under 0.5 ms and warm daemon requests
  typically take 0.1 to 6 ms. The waiter spins briefly and yields instead of
  using an OS wait timer, whose timeout is rounded up to the system timer
  granularity (about 15.6 ms on Windows) and would overshoot the PSReadLine
  limit.
- A request that misses the deadline returns no suggestions for that keystroke
  but stays pending, so the reader still completes it and caches the answer for
  the next keystroke. Responses are matched by id, so stale responses are
  discarded.
- Starting or restarting the daemon always happens on a worker thread, never on
  the prediction thread: process creation can be slow (for example antivirus
  scanning on Windows). A cold or restarted daemon therefore yields no
  suggestions for a keystroke or two until it is warm; the import prewarm makes
  this invisible in normal use. The very first spell prediction after import
  can also be dropped once while the runtime JIT-compiles the predictor.
- If the daemon exits or crashes, pending requests fail immediately, the cache
  is kept, and a restart is allowed after the 2 second backoff. A daemon that
  accepts requests but stops answering is killed when a later prediction finds
  pending requests older than 2 seconds, and a restart is scheduled after the
  backoff. At most 16 requests stay in flight; the oldest is dropped when that
  limit is reached.
- `Init.OnRemove` unregisters the predictor, closes the daemon's stdin so it
  exits on EOF, and kills it if it does not exit within 150 ms. A process exit
  hook does the same when the shell closes. The child also exits on stdin EOF if
  the parent process terminates abruptly.
- Suggestions are capped at 40, deduplicated, and sanitized: tokens that are
  empty or contain whitespace or control characters are skipped. The full
  suggestion always starts with the current input buffer; when the typed prefix
  differs from the engine token only in case, the typed case is preserved and
  only the missing suffix is appended.

The predictor is deterministic and offline. It never calls the network or an
LLM, never writes to stdout/stderr, and swallows all exceptions in
`GetSuggestion`, returning the default (no) suggestion package.

## Limitations

- Only `spell ...` command lines with the cursor at the end of the line are
  predicted. Multi-line input, mid-line cursors, and non-spell commands return
  no suggestions.
- The predictor does not handle PowerShell invocation operators such as
  `& spell ...`; type `spell ...` directly.
- The command line is capped at 256 characters after `spell`; longer lines are
  ignored to bound request size and daemon work.
- On Windows PowerShell 5.1 and PSReadLine 2.0, keep the existing tab completion
  script instead.
- PSReadLine's prediction options require an interactive console with virtual
  terminal support. Setting `-PredictionSource Plugin` in a host with redirected
  output fails in PSReadLine itself, independently of this module.

## Smoke test

`tests/SmokeTest.ps1` imports the module (staging the manifest and the Release
DLL into a temporary directory when the DLL is still under `bin/Release/net6.0`),
checks subsystem registration, exercises `CommandPrediction.PredictInputAsync`,
measures cached and uncached warm latency, verifies `Remove-Module` stops the
daemon, and checks that a missing spell executable returns quickly. Run it with
PowerShell 7.2+:

```powershell
pwsh -NoProfile -File powershell/SpellPredictor/tests/SmokeTest.ps1 -SpellBinary /path/to/spell
```

Pass `-ModulePath` to point at an installed `SpellPredictor.psd1` instead, and
`-LatencySamples` to change the number of uncached warm requests (default 60).
In a non-interactive host the script reports a warning for
`Set-PSReadLineOption -PredictionSource Plugin` because the console has no
virtual terminal support; that warning is expected outside an interactive
terminal.
