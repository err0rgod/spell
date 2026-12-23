using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Management.Automation;
using System.Management.Automation.Language;
using System.Management.Automation.Subsystem;
using System.Management.Automation.Subsystem.Prediction;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;
using System.Threading;
using System.Threading.Tasks;

namespace SpellPredictor
{
    /// <summary>
    /// Registers the spell command predictor when the module is imported and
    /// unregisters it, releasing the background daemon, when the module is
    /// removed or the process exits.
    /// </summary>
    public sealed class Init : IModuleAssemblyInitializer, IModuleAssemblyCleanup
    {
        private static readonly object Sync = new object();
        private static SpellPredictor? s_predictor;

        /// <summary>
        /// Registers the singleton predictor with the PowerShell subsystem
        /// manager and starts warming the spell completion daemon in the
        /// background.
        /// </summary>
        public void OnImport()
        {
            SpellPredictor? created = null;
            try
            {
                lock (Sync)
                {
                    if (s_predictor == null)
                    {
                        s_predictor = new SpellPredictor();
                        created = s_predictor;
                    }
                    SubsystemManager.RegisterSubsystem<ICommandPredictor, SpellPredictor>(s_predictor);
                }
            }
            catch
            {
                // Never break module import because of a predictor problem.
            }

            if (created != null)
            {
                try
                {
                    AppDomain.CurrentDomain.ProcessExit += OnProcessExit;
                }
                catch
                {
                    // Process exit hooks are best effort.
                }

                try
                {
                    created.Prewarm();
                }
                catch
                {
                    // Prewarming is best effort.
                }
            }
        }

        /// <summary>
        /// Unregisters the predictor and disposes it so the daemon process is
        /// stopped when the module is removed.
        /// </summary>
        /// <param name="module">The module being removed.</param>
        public void OnRemove(PSModuleInfo module)
        {
            SpellPredictor? old;
            lock (Sync)
            {
                old = s_predictor;
                s_predictor = null;
                try
                {
                    SubsystemManager.UnregisterSubsystem<ICommandPredictor>(SpellPredictor.PredictorId);
                }
                catch
                {
                    // Ignore cleanup errors during module removal.
                }
            }

            if (old != null)
            {
                try
                {
                    AppDomain.CurrentDomain.ProcessExit -= OnProcessExit;
                }
                catch
                {
                    // Ignore cleanup errors during process shutdown.
                }

                try
                {
                    old.Dispose();
                }
                catch
                {
                    // Ignore cleanup errors during module removal.
                }
            }
        }

        private static void OnProcessExit(object? sender, EventArgs e)
        {
            SpellPredictor? old;
            lock (Sync)
            {
                old = s_predictor;
                s_predictor = null;
            }

            try
            {
                old?.Dispose();
            }
            catch
            {
                // The operating system closes the daemon pipes on exit anyway.
            }
        }
    }

    /// <summary>
    /// PSReadLine command predictor that completes "spell ..." command lines
    /// using the persistent "spell complete --serve" daemon. Suggestions are
    /// returned within a small time budget so PSReadLine's 20 ms prediction
    /// timeout is met while the daemon is warm.
    /// </summary>
    public sealed class SpellPredictor : ICommandPredictor, IDisposable
    {
        private static readonly Guid IdValue = new Guid("2ff2ba42-2fd7-4709-9e66-3f0fd05d5d05");

        /// <summary>Maximum number of characters after the command word that are completed.</summary>
        private const int MaxRestLength = 256;

        /// <summary>Maximum UTF-8 bytes of the rest passed to the daemon in one request.</summary>
        private const int MaxRestBytes = 1024;

        /// <summary>Maximum number of suggestions handed back to PSReadLine.</summary>
        private const int MaxSuggestions = 40;

        private readonly DaemonClient _client = new DaemonClient();
        private int _disposed;

        /// <summary>
        /// Gets the stable predictor identifier used to register and
        /// unregister the subsystem.
        /// </summary>
        public static Guid PredictorId => IdValue;

        /// <summary>Gets the unique identifier of this predictor.</summary>
        public Guid Id => IdValue;

        /// <summary>Gets the predictor name shown in PowerShell subsystem listings.</summary>
        public string Name => "spell";

        /// <summary>Gets the predictor description shown in PowerShell subsystem listings.</summary>
        public string Description => "Spell command completion";

        /// <summary>
        /// Returns spell completion suggestions for the current command line.
        /// Only single-line input with the cursor at the end of the line and
        /// a leading "spell" command word is considered. Any failure or
        /// timeout returns the default (no) suggestion package.
        /// </summary>
        /// <param name="client">The prediction client requesting suggestions.</param>
        /// <param name="context">The current input AST, tokens, and cursor position.</param>
        /// <param name="cancellationToken">Cancels the prediction request.</param>
        /// <returns>A suggestion package, or default when nothing is available.</returns>
        public SuggestionPackage GetSuggestion(PredictionClient client, PredictionContext context, CancellationToken cancellationToken)
        {
            try
            {
                if (Volatile.Read(ref _disposed) != 0 || cancellationToken.IsCancellationRequested)
                {
                    return default;
                }

                if (context == null)
                {
                    return default;
                }

                string? text = context.InputAst?.Extent?.Text;
                if (string.IsNullOrEmpty(text))
                {
                    return default;
                }

                if (text.IndexOf('\n') >= 0 || text.IndexOf('\r') >= 0)
                {
                    return default;
                }

                IScriptPosition? position = context.CursorPosition;
                if (position == null)
                {
                    return default;
                }

                int cursorOffset = position.Offset;
                if (cursorOffset < 0)
                {
                    return default;
                }
                if (cursorOffset > text.Length)
                {
                    cursorOffset = text.Length;
                }
                if (cursorOffset != text.Length)
                {
                    return default;
                }

                if (!TryParseSpellLine(text, out int restStart, out string rest))
                {
                    return default;
                }

                if (rest.Length > MaxRestLength)
                {
                    return default;
                }

                int byteCursor = Encoding.UTF8.GetByteCount(rest);
                if (byteCursor > MaxRestBytes)
                {
                    return default;
                }

                long deadline = Stopwatch.GetTimestamp() + (Stopwatch.Frequency * DaemonClient.BudgetMs / 1000);
                SuggestionItem[]? items = _client.TryGetSuggestions(rest, byteCursor, deadline, cancellationToken);
                if (items == null || items.Length == 0)
                {
                    return default;
                }

                // Locate the token currently being typed so each suggestion can
                // replace that token in the full command line.
                int tokenStart = rest.Length;
                while (tokenStart > 0)
                {
                    char c = rest[tokenStart - 1];
                    if (c == ' ' || c == '\t')
                    {
                        break;
                    }
                    tokenStart--;
                }

                string head = text.Substring(0, restStart) + rest.Substring(0, tokenStart);
                var suggestions = new List<PredictiveSuggestion>(Math.Min(items.Length, MaxSuggestions));
                var seen = new HashSet<string>(StringComparer.Ordinal);
                foreach (SuggestionItem item in items)
                {
                    if (suggestions.Count >= MaxSuggestions)
                    {
                        break;
                    }

                    string? token = item.Text;
                    if (string.IsNullOrEmpty(token) || HasWhitespaceOrControl(token))
                    {
                        continue;
                    }

                    // Accepted suggestions include a trailing space so the next
                    // token can be typed immediately.
                    string full = head + token + " ";
                    if (!full.StartsWith(text, StringComparison.Ordinal))
                    {
                        // The typed prefix differed from the engine token only
                        // in case (or Unicode folding). Preserve the typed text
                        // and append only the missing suffix so PSReadLine sees
                        // a suggestion that starts with the current buffer.
                        string append = item.Append ?? string.Empty;
                        if (append.Length <= token.Length && token.EndsWith(append, StringComparison.Ordinal))
                        {
                            full = text + append + " ";
                        }
                        else
                        {
                            continue;
                        }
                    }

                    if (!seen.Add(full))
                    {
                        continue;
                    }

                    string tooltip = !string.IsNullOrWhiteSpace(item.Description)
                        ? item.Description!
                        : (!string.IsNullOrWhiteSpace(item.Display) ? item.Display! : token);
                    suggestions.Add(new PredictiveSuggestion(full, tooltip));
                }

                if (suggestions.Count == 0)
                {
                    return default;
                }

                return new SuggestionPackage(suggestions);
            }
            catch
            {
                return default;
            }
        }

        /// <summary>
        /// Feedback is not needed; spell suggestions are deterministic and
        /// never adapt to usage.
        /// </summary>
        /// <param name="client">The prediction client sending feedback.</param>
        /// <param name="feedback">The feedback kind.</param>
        /// <returns>Always false.</returns>
        public bool CanAcceptFeedback(PredictionClient client, PredictorFeedbackKind feedback)
        {
            return false;
        }

        /// <summary>Ignores suggestion display notifications.</summary>
        /// <param name="client">The prediction client.</param>
        /// <param name="sessionId">The prediction session identifier.</param>
        /// <param name="suggestionIndex">The displayed suggestion index.</param>
        public void OnSuggestionDisplayed(PredictionClient client, uint sessionId, int suggestionIndex)
        {
        }

        /// <summary>Ignores suggestion acceptance notifications.</summary>
        /// <param name="client">The prediction client.</param>
        /// <param name="sessionId">The prediction session identifier.</param>
        /// <param name="acceptedSuggestion">The accepted suggestion text.</param>
        public void OnSuggestionAccepted(PredictionClient client, uint sessionId, string acceptedSuggestion)
        {
        }

        /// <summary>Ignores accepted command line notifications.</summary>
        /// <param name="client">The prediction client.</param>
        /// <param name="history">The current command line history.</param>
        public void OnCommandLineAccepted(PredictionClient client, IReadOnlyList<string> history)
        {
        }

        /// <summary>Ignores command execution notifications.</summary>
        /// <param name="client">The prediction client.</param>
        /// <param name="commandLine">The executed command line.</param>
        /// <param name="success">Whether execution succeeded.</param>
        public void OnCommandLineExecuted(PredictionClient client, string commandLine, bool success)
        {
        }

        /// <summary>
        /// Stops the background daemon and releases resources. Called by
        /// <see cref="Init"/> when the module is removed.
        /// </summary>
        public void Dispose()
        {
            if (Interlocked.Exchange(ref _disposed, 1) != 0)
            {
                return;
            }

            try
            {
                _client.Dispose();
            }
            catch
            {
                // Disposal must not throw during module removal.
            }
        }

        /// <summary>
        /// Starts the daemon and sends one warmup request on a worker thread
        /// so the first interactive keystrokes find a hot process.
        /// </summary>
        internal void Prewarm()
        {
            if (Volatile.Read(ref _disposed) != 0)
            {
                return;
            }

            ThreadPool.QueueUserWorkItem(
                static state =>
                {
                    try
                    {
                        ((DaemonClient)state!).Prewarm();
                    }
                    catch
                    {
                        // Warmup is best effort; the next prediction retries.
                    }
                },
                _client);
        }

        /// <summary>
        /// Parses a single command line and accepts it only when the first
        /// token is the spell command word (optionally a path to spell or
        /// spell.exe, optionally quoted) followed by whitespace. Returns the
        /// text after the command word and following whitespace run.
        /// </summary>
        private static bool TryParseSpellLine(string text, out int restStart, out string rest)
        {
            restStart = 0;
            rest = string.Empty;

            int i = 0;
            while (i < text.Length && IsCommandSpace(text[i]))
            {
                i++;
            }

            int commandStart = i;
            while (i < text.Length && !IsCommandSpace(text[i]))
            {
                i++;
            }

            if (i == commandStart || i >= text.Length)
            {
                return false;
            }

            string command = text.Substring(commandStart, i - commandStart).Trim('"', '\'');
            int slash = command.LastIndexOfAny(new[] { '/', '\\' });
            if (slash >= 0)
            {
                command = command.Substring(slash + 1);
            }

            if (!command.Equals("spell", StringComparison.OrdinalIgnoreCase) &&
                !command.Equals("spell.exe", StringComparison.OrdinalIgnoreCase))
            {
                return false;
            }

            while (i < text.Length && IsCommandSpace(text[i]))
            {
                i++;
            }

            restStart = i;
            rest = text.Substring(restStart);
            return true;
        }

        private static bool IsCommandSpace(char c)
        {
            return c == ' ' || c == '\t';
        }

        private static bool HasWhitespaceOrControl(string value)
        {
            for (int i = 0; i < value.Length; i++)
            {
                char c = value[i];
                if (char.IsWhiteSpace(c) || char.IsControl(c))
                {
                    return true;
                }
            }
            return false;
        }
    }

    /// <summary>
    /// One completion suggestion returned by the spell daemon. The JSON field
    /// names match "spell complete --serve".
    /// </summary>
    internal sealed class SuggestionItem
    {
        [JsonPropertyName("text")]
        public string? Text { get; set; }

        [JsonPropertyName("append")]
        public string? Append { get; set; }

        [JsonPropertyName("display")]
        public string? Display { get; set; }

        [JsonPropertyName("description")]
        public string? Description { get; set; }

        [JsonPropertyName("kind")]
        public string? Kind { get; set; }

        [JsonPropertyName("entry_id")]
        public string? EntryId { get; set; }
    }

    /// <summary>One newline-delimited JSON request sent to the daemon.</summary>
    internal sealed class DaemonRequest
    {
        [JsonPropertyName("id")]
        public int Id { get; set; }

        [JsonPropertyName("line")]
        public string Line { get; set; } = string.Empty;

        [JsonPropertyName("cursor")]
        public int Cursor { get; set; }
    }

    /// <summary>One newline-delimited JSON response read from the daemon.</summary>
    internal sealed class DaemonResponse
    {
        [JsonPropertyName("id")]
        public int? Id { get; set; }

        [JsonPropertyName("suggestions")]
        public List<SuggestionItem>? Suggestions { get; set; }

        [JsonPropertyName("error")]
        public string? Error { get; set; }
    }

    /// <summary>
    /// Persistent client for "spell complete --serve". A background thread
    /// reads JSON response lines and completes pending requests by id; warm
    /// predictions spin-wait on the matching request for at most the caller's
    /// deadline (well under PSReadLine's 20 ms timeout). Requests that finish
    /// after the deadline stay pending so the reader still fills the bounded
    /// response cache for the next keystroke. Starting or restarting the
    /// daemon happens on a worker thread and never blocks a prediction.
    /// </summary>
    internal sealed class DaemonClient : IDisposable
    {
        /// <summary>
        /// Time budget in milliseconds from the start of GetSuggestion. Warm
        /// daemon responses take about 0.1 to 6 ms; the remaining margin keeps
        /// total prediction latency comfortably below PSReadLine's 20 ms limit
        /// even with parsing, JIT, and scheduler overhead.
        /// </summary>
        internal const int BudgetMs = 12;

        private const int CacheCapacity = 64;
        private const int MaxPending = 16;
        private const int BackoffMs = 2000;
        private const int PendingAgeLimitMs = 2000;
        private const int GracefulExitMs = 150;
        private const int KillExitMs = 200;

        private static readonly JsonSerializerOptions JsonOptions = new JsonSerializerOptions
        {
            PropertyNameCaseInsensitive = true,
        };

        private readonly object _gate = new object();
        private readonly Dictionary<int, PendingRequest> _pending = new Dictionary<int, PendingRequest>();
        private readonly Dictionary<string, PendingRequest> _pendingByKey = new Dictionary<string, PendingRequest>(StringComparer.Ordinal);
        private readonly Dictionary<string, LinkedListNode<CacheEntry>> _cacheMap = new Dictionary<string, LinkedListNode<CacheEntry>>(StringComparer.Ordinal);
        private readonly LinkedList<CacheEntry> _cacheLru = new LinkedList<CacheEntry>();

        private Process? _process;
        private StreamWriter? _stdin;
        private int _nextId;
        private int _generation;
        private bool _disposed;
        private bool _startInProgress;
        private long _retryAfterTicks;

        private long BackoffTicks => Stopwatch.Frequency * BackoffMs / 1000;
        private long PendingAgeLimitTicks => Stopwatch.Frequency * PendingAgeLimitMs / 1000;

        /// <summary>
        /// Starts the daemon and sends one warmup request. Runs on a
        /// background thread from <see cref="Init.OnImport"/> so the process
        /// is already loading the spellbook before the first keystroke.
        /// </summary>
        internal void Prewarm()
        {
            lock (_gate)
            {
                if (_disposed || _startInProgress || _process != null)
                {
                    return;
                }

                long now = Stopwatch.GetTimestamp();
                if (now < _retryAfterTicks)
                {
                    return;
                }
                _startInProgress = true;
            }

            StartWorker();
        }

        /// <summary>
        /// Looks up completion suggestions for line at cursor (a byte offset
        /// into line). Returns null when no response is available before
        /// deadlineTicks or when the daemon cannot be reached. Never blocks
        /// past the deadline and never starts the daemon synchronously: a cold
        /// or restarted daemon is launched on a worker thread and the current
        /// keystroke returns no suggestions.
        /// </summary>
        internal SuggestionItem[]? TryGetSuggestions(string line, int cursor, long deadlineTicks, CancellationToken cancellationToken)
        {
            PendingRequest pending;
            lock (_gate)
            {
                if (_disposed)
                {
                    return null;
                }

                string key = BuildKey(line, cursor);
                if (TryGetCachedLocked(key, out SuggestionItem[]? cached))
                {
                    return cached;
                }

                if (!_pendingByKey.TryGetValue(key, out PendingRequest? existing))
                {
                    long now = Stopwatch.GetTimestamp();
                    if (!TryGetLiveProcessLocked(now, out Process? process, out StreamWriter? stdin))
                    {
                        ScheduleStartLocked(now);
                        return null;
                    }

                    if (HasExpiredPendingLocked(now))
                    {
                        // The daemon stopped answering; restart after backoff
                        // instead of letting pending requests grow forever.
                        FailProcessLocked(process, stdin, now);
                        return null;
                    }

                    PendingRequest? sent = SendRequestLocked(line, cursor, now, process!, stdin!);
                    if (sent == null)
                    {
                        return null;
                    }
                    existing = sent;
                }

                pending = existing;
            }

            long remainingTicks = deadlineTicks - Stopwatch.GetTimestamp();
            if (remainingTicks <= 0 || cancellationToken.IsCancellationRequested)
            {
                return null;
            }

            Task<SuggestionItem[]?> task = pending.Completion.Task;
            if (pending.IsCompleted || task.IsCompleted)
            {
                return task.Result;
            }

            // Spin until the reader thread completes the response or the
            // caller's deadline passes. OS wait primitives round timeouts up
            // to the system timer granularity (about 15.6 ms on Windows),
            // which would overshoot PSReadLine's 20 ms prediction timeout even
            // with a short timeout value. Thread.Yield periodically gives a
            // single-core machine a chance to run the reader thread.
            int spins = 0;
            while (true)
            {
                if (pending.IsCompleted || task.IsCompleted)
                {
                    return task.Result;
                }
                if (cancellationToken.IsCancellationRequested)
                {
                    return null;
                }
                if (Stopwatch.GetTimestamp() >= deadlineTicks)
                {
                    return null;
                }

                if ((spins & 63) == 0)
                {
                    Thread.Yield();
                }
                else
                {
                    Thread.SpinWait(64);
                }
                spins++;
            }
        }

        /// <summary>
        /// Stops the daemon process. Closing its stdin lets "spell complete
        /// --serve" exit cleanly on EOF; a process that does not exit within a
        /// short grace period is killed.
        /// </summary>
        public void Dispose()
        {
            Process? process;
            StreamWriter? stdin;
            List<PendingRequest> pendingList;
            lock (_gate)
            {
                if (_disposed)
                {
                    return;
                }

                _disposed = true;
                process = _process;
                stdin = _stdin;
                _process = null;
                _stdin = null;
                _generation++;
                _retryAfterTicks = long.MaxValue;
                pendingList = TakePendingLocked();
            }

            CompletePending(pendingList, null);
            if (process == null)
            {
                try
                {
                    stdin?.Dispose();
                }
                catch
                {
                    // Nothing left to clean up.
                }
                return;
            }

            try
            {
                stdin?.Dispose();
            }
            catch
            {
                // The pipe may already be broken.
            }

            try
            {
                process.CancelErrorRead();
            }
            catch
            {
                // Error draining may not have started.
            }

            try
            {
                if (!process.WaitForExit(GracefulExitMs))
                {
                    try
                    {
                        process.Kill(true);
                    }
                    catch
                    {
                        // The process may have exited between the checks.
                    }
                    process.WaitForExit(KillExitMs);
                }
            }
            catch
            {
                // Cleanup must not throw during module removal.
            }

            try
            {
                process.Dispose();
            }
            catch
            {
                // Ignore process disposal errors.
            }
        }

        private static string BuildKey(string line, int cursor)
        {
            return cursor.ToString(CultureInfo.InvariantCulture) + "\n" + line;
        }

        private static void CompletePending(List<PendingRequest> pendingList, SuggestionItem[]? result)
        {
            foreach (PendingRequest request in pendingList)
            {
                request.Complete(result);
            }
        }

        private List<PendingRequest> TakePendingLocked()
        {
            var list = new List<PendingRequest>(_pending.Values);
            _pending.Clear();
            _pendingByKey.Clear();
            return list;
        }

        private bool TryGetCachedLocked(string key, out SuggestionItem[]? items)
        {
            if (_cacheMap.TryGetValue(key, out LinkedListNode<CacheEntry>? node))
            {
                _cacheLru.Remove(node);
                _cacheLru.AddFirst(node);
                items = node.Value.Items;
                return true;
            }
            items = null;
            return false;
        }

        private void PutCachedLocked(string key, SuggestionItem[] items)
        {
            if (_cacheMap.TryGetValue(key, out LinkedListNode<CacheEntry>? existing))
            {
                _cacheLru.Remove(existing);
                _cacheMap.Remove(key);
            }
            else if (_cacheMap.Count >= CacheCapacity && _cacheLru.Last != null)
            {
                LinkedListNode<CacheEntry> last = _cacheLru.Last;
                _cacheLru.RemoveLast();
                _cacheMap.Remove(last.Value.Key);
            }

            var entry = new CacheEntry(key, items);
            LinkedListNode<CacheEntry> node = _cacheLru.AddFirst(entry);
            _cacheMap[key] = node;
        }

        private bool HasExpiredPendingLocked(long now)
        {
            long limit = PendingAgeLimitTicks;
            foreach (PendingRequest request in _pending.Values)
            {
                if (now - request.StartedTicks > limit)
                {
                    return true;
                }
            }
            return false;
        }

        private PendingRequest? SendRequestLocked(string line, int cursor, long now, Process process, StreamWriter stdin)
        {
            string key = BuildKey(line, cursor);
            if (_pendingByKey.TryGetValue(key, out PendingRequest? existing))
            {
                return existing;
            }

            if (_pending.Count >= MaxPending)
            {
                DropOldestPendingLocked();
            }

            int id = _nextId + 1;
            if (id <= 0)
            {
                id = 1;
            }
            _nextId = id;

            var pending = new PendingRequest(id, key, now);
            _pending.Add(id, pending);
            _pendingByKey[key] = pending;

            try
            {
                string payload = JsonSerializer.Serialize(new DaemonRequest { Id = id, Line = line, Cursor = cursor });
                stdin.WriteLine(payload);
                stdin.Flush();
            }
            catch
            {
                if (_pending.TryGetValue(id, out PendingRequest? current) && ReferenceEquals(current, pending))
                {
                    _pending.Remove(id);
                }
                if (_pendingByKey.TryGetValue(key, out PendingRequest? byKey) && ReferenceEquals(byKey, pending))
                {
                    _pendingByKey.Remove(key);
                }
                pending.Complete(null);
                FailProcessLocked(process, stdin, now);
                return null;
            }

            return pending;
        }

        private void DropOldestPendingLocked()
        {
            PendingRequest? oldest = null;
            foreach (PendingRequest request in _pending.Values)
            {
                if (oldest == null || request.StartedTicks < oldest.StartedTicks)
                {
                    oldest = request;
                }
            }
            if (oldest == null)
            {
                return;
            }

            _pending.Remove(oldest.Id);
            if (_pendingByKey.TryGetValue(oldest.Key, out PendingRequest? byKey) && ReferenceEquals(byKey, oldest))
            {
                _pendingByKey.Remove(oldest.Key);
            }
            oldest.Complete(null);
        }

        private bool TryGetLiveProcessLocked(long now, out Process? process, out StreamWriter? stdin)
        {
            process = null;
            stdin = null;
            if (_process == null)
            {
                return false;
            }

            bool exited;
            try
            {
                exited = _process.HasExited;
            }
            catch
            {
                exited = true;
            }

            if (!exited && _stdin != null)
            {
                process = _process;
                stdin = _stdin;
                return true;
            }

            FailProcessLocked(_process, _stdin, now);
            return false;
        }

        /// <summary>
        /// Queues a daemon start on the thread pool when none is running and
        /// the failure backoff has expired. Process.Start is deliberately kept
        /// off the prediction thread because process creation (including
        /// antivirus scanning) can take far longer than the latency budget.
        /// </summary>
        private void ScheduleStartLocked(long now)
        {
            if (_disposed || _startInProgress || _process != null || now < _retryAfterTicks)
            {
                return;
            }

            _startInProgress = true;
            bool queued;
            try
            {
                queued = ThreadPool.QueueUserWorkItem(
                    static state =>
                    {
                        try
                        {
                            ((DaemonClient)state!).StartWorker();
                        }
                        catch
                        {
                            // StartWorker handles its own failures.
                        }
                    },
                    this);
            }
            catch
            {
                queued = false;
            }

            if (!queued)
            {
                _startInProgress = false;
                _retryAfterTicks = now + BackoffTicks;
            }
        }

        /// <summary>
        /// Resolves spell and starts "spell complete --serve" outside the lock,
        /// then publishes the live process and sends one warmup request.
        /// </summary>
        private void StartWorker()
        {
            Process? started = null;
            StreamWriter? writer = null;
            string? executable = SpellLocator.Resolve();
            if (executable != null)
            {
                try
                {
                    ProcessStartInfo startInfo = SpellLocator.BuildStartInfo(executable);
                    started = Process.Start(startInfo);
                    if (started != null)
                    {
                        writer = started.StandardInput;
                        try
                        {
                            started.ErrorDataReceived += static (sender, args) => { };
                            started.BeginErrorReadLine();
                        }
                        catch
                        {
                            // Stderr draining is best effort; a full pipe only
                            // matters if spell writes large diagnostics, which
                            // it does not.
                        }
                    }
                }
                catch
                {
                    started = null;
                    writer = null;
                }
            }

            long now = Stopwatch.GetTimestamp();
            bool adopted = false;
            Process? cleanupProcess = null;
            StreamWriter? cleanupStdin = null;
            lock (_gate)
            {
                _startInProgress = false;
                if (started != null && writer != null && !_disposed)
                {
                    _process = started;
                    _stdin = writer;
                    int generation = ++_generation;
                    try
                    {
                        var reader = new Thread(() => ReaderLoop(started, writer, generation))
                        {
                            IsBackground = true,
                            Name = "SpellPredictor.Reader",
                        };
                        reader.Start();
                        adopted = true;
                    }
                    catch
                    {
                        _process = null;
                        _stdin = null;
                        _generation++;
                        _retryAfterTicks = now + BackoffTicks;
                    }

                    if (adopted)
                    {
                        // The warmup request loads tools in the daemon and is
                        // cached for the empty completion prefix.
                        SendRequestLocked(string.Empty, 0, now, started, writer);
                    }
                }
                else
                {
                    if (!_disposed)
                    {
                        _retryAfterTicks = now + BackoffTicks;
                    }
                }

                if (!adopted)
                {
                    cleanupProcess = started;
                    cleanupStdin = writer;
                }
            }

            if (cleanupProcess != null || cleanupStdin != null)
            {
                CleanupProcess(cleanupProcess, cleanupStdin);
            }
        }

        private void FailProcessLocked(Process? process, StreamWriter? stdin, long now)
        {
            if (process != null && _process != null && !ReferenceEquals(_process, process))
            {
                // A stale process handle: clean it up without touching the
                // current daemon or its pending requests.
                CleanupProcess(process, stdin);
                return;
            }

            _process = null;
            _stdin = null;
            _generation++;
            _retryAfterTicks = now + BackoffTicks;
            List<PendingRequest> pendingList = TakePendingLocked();
            CompletePending(pendingList, null);
            CleanupProcess(process, stdin);
        }

        private static void CleanupProcess(Process? process, StreamWriter? stdin)
        {
            try
            {
                stdin?.Dispose();
            }
            catch
            {
                // The pipe may already be broken.
            }

            if (process != null)
            {
                try
                {
                    process.CancelErrorRead();
                }
                catch
                {
                    // Error draining may not have started.
                }
                try
                {
                    if (!process.HasExited)
                    {
                        process.Kill(true);
                    }
                }
                catch
                {
                    // The process may have exited already.
                }
                try
                {
                    process.Dispose();
                }
                catch
                {
                    // Ignore disposal failures.
                }
            }
        }

        private void ReaderLoop(Process process, StreamWriter stdin, int generation)
        {
            try
            {
                StreamReader output = process.StandardOutput;
                while (true)
                {
                    string? line = output.ReadLine();
                    if (line == null)
                    {
                        break;
                    }
                    HandleResponseLine(line);
                }
            }
            catch
            {
                // A broken pipe or killed process ends the reader loop.
            }

            HandleProcessExit(process, stdin, generation);
        }

        private void HandleResponseLine(string line)
        {
            DaemonResponse? response;
            try
            {
                response = JsonSerializer.Deserialize<DaemonResponse>(line, JsonOptions);
            }
            catch
            {
                return;
            }

            if (response == null || response.Id == null)
            {
                return;
            }

            lock (_gate)
            {
                if (!_pending.TryGetValue(response.Id.Value, out PendingRequest? pending))
                {
                    // Stale response for a request dropped by timeout cleanup.
                    return;
                }

                _pending.Remove(pending.Id);
                if (_pendingByKey.TryGetValue(pending.Key, out PendingRequest? byKey) && ReferenceEquals(byKey, pending))
                {
                    _pendingByKey.Remove(pending.Key);
                }

                if (!string.IsNullOrEmpty(response.Error))
                {
                    pending.Complete(Array.Empty<SuggestionItem>());
                    return;
                }

                SuggestionItem[] items = response.Suggestions == null
                    ? Array.Empty<SuggestionItem>()
                    : response.Suggestions.ToArray();
                PutCachedLocked(pending.Key, items);
                pending.Complete(items);
            }
        }

        private void HandleProcessExit(Process process, StreamWriter stdin, int generation)
        {
            List<PendingRequest> pendingList;
            lock (_gate)
            {
                if (_generation != generation || !ReferenceEquals(_process, process))
                {
                    return;
                }

                _process = null;
                _stdin = null;
                _generation++;
                _retryAfterTicks = Stopwatch.GetTimestamp() + BackoffTicks;
                pendingList = TakePendingLocked();
            }

            CompletePending(pendingList, null);
            try
            {
                stdin.Dispose();
            }
            catch
            {
                // The pipe is already closed.
            }
            try
            {
                process.CancelErrorRead();
            }
            catch
            {
                // Error draining may not have started.
            }
            try
            {
                process.Dispose();
            }
            catch
            {
                // Ignore disposal failures.
            }
        }

        private sealed class PendingRequest
        {
            private int _completed;

            internal PendingRequest(int id, string key, long startedTicks)
            {
                Id = id;
                Key = key;
                StartedTicks = startedTicks;
                Completion = new TaskCompletionSource<SuggestionItem[]?>();
            }

            internal int Id { get; }

            internal string Key { get; }

            internal long StartedTicks { get; }

            internal TaskCompletionSource<SuggestionItem[]?> Completion { get; }

            internal bool IsCompleted => Volatile.Read(ref _completed) != 0;

            internal void Complete(SuggestionItem[]? result)
            {
                Completion.TrySetResult(result);
                Volatile.Write(ref _completed, 1);
            }
        }

        private sealed class CacheEntry
        {
            internal CacheEntry(string key, SuggestionItem[] items)
            {
                Key = key;
                Items = items;
            }

            internal string Key { get; }

            internal SuggestionItem[] Items { get; }
        }
    }

    /// <summary>
    /// Resolves the spell executable and builds the process start information
    /// for the completion daemon. Resolution order: SPELL_BINARY environment
    /// variable, spell.path next to the module assembly, then PATH.
    /// </summary>
    internal static class SpellLocator
    {
        private static readonly string[] WindowsNames = { "spell.exe", "spell.cmd", "spell.bat", "spell" };
        private static readonly string[] UnixNames = { "spell" };

        /// <summary>
        /// Returns the full path of the spell executable, or null when no
        /// candidate exists. Resolution failures never throw.
        /// </summary>
        internal static string? Resolve()
        {
            try
            {
                string? fromEnv = Environment.GetEnvironmentVariable("SPELL_BINARY");
                if (!string.IsNullOrWhiteSpace(fromEnv))
                {
                    string candidate = CleanPath(fromEnv);
                    if (candidate.Length > 0 && File.Exists(candidate))
                    {
                        return SafeFullPath(candidate);
                    }
                }

                string? fromFile = ReadSpellPath();
                if (fromFile != null)
                {
                    return fromFile;
                }

                return SearchPath();
            }
            catch
            {
                return null;
            }
        }

        /// <summary>
        /// Builds ProcessStartInfo that launches "spell complete --serve"
        /// without a console window and with UTF-8 redirected pipes. On
        /// Windows a .cmd or .bat launcher is run through cmd.exe because it
        /// is not a directly executable image.
        /// </summary>
        internal static ProcessStartInfo BuildStartInfo(string executable)
        {
            var startInfo = new ProcessStartInfo
            {
                UseShellExecute = false,
                RedirectStandardInput = true,
                RedirectStandardOutput = true,
                RedirectStandardError = true,
                CreateNoWindow = true,
                StandardInputEncoding = new UTF8Encoding(false),
                StandardOutputEncoding = new UTF8Encoding(false),
                StandardErrorEncoding = new UTF8Encoding(false),
            };

            string extension = Path.GetExtension(executable);
            bool isBatch = OperatingSystem.IsWindows() &&
                (extension.Equals(".cmd", StringComparison.OrdinalIgnoreCase) ||
                 extension.Equals(".bat", StringComparison.OrdinalIgnoreCase));
            if (isBatch)
            {
                string? comspec = Environment.GetEnvironmentVariable("ComSpec");
                startInfo.FileName = string.IsNullOrWhiteSpace(comspec) ? "cmd.exe" : comspec!;
                startInfo.Arguments = "/d /s /c \"\"" + executable + "\" complete --serve\"";
            }
            else
            {
                startInfo.FileName = executable;
                startInfo.ArgumentList.Add("complete");
                startInfo.ArgumentList.Add("--serve");
            }

            return startInfo;
        }

        private static string? ReadSpellPath()
        {
            string? directory;
            try
            {
                directory = Path.GetDirectoryName(typeof(SpellLocator).Assembly.Location);
            }
            catch
            {
                directory = null;
            }

            if (string.IsNullOrEmpty(directory))
            {
                return null;
            }

            string pathFile = Path.Combine(directory!, "spell.path");
            try
            {
                if (!File.Exists(pathFile))
                {
                    return null;
                }

                string content = File.ReadAllText(pathFile);
                foreach (string rawLine in content.Split('\n'))
                {
                    string line = CleanPath(rawLine);
                    if (line.Length == 0)
                    {
                        continue;
                    }
                    return File.Exists(line) ? SafeFullPath(line) : null;
                }
            }
            catch
            {
                return null;
            }

            return null;
        }

        private static string? SearchPath()
        {
            string? path = Environment.GetEnvironmentVariable("PATH");
            if (string.IsNullOrEmpty(path))
            {
                return null;
            }

            string[] names = OperatingSystem.IsWindows() ? WindowsNames : UnixNames;
            foreach (string rawDirectory in path!.Split(Path.PathSeparator))
            {
                string directory = CleanPath(rawDirectory);
                if (directory.Length == 0)
                {
                    continue;
                }

                foreach (string name in names)
                {
                    string candidate;
                    try
                    {
                        candidate = Path.Combine(directory, name);
                    }
                    catch
                    {
                        continue;
                    }

                    if (File.Exists(candidate))
                    {
                        return SafeFullPath(candidate);
                    }
                }
            }

            return null;
        }

        private static string CleanPath(string value)
        {
            string trimmed = value.Trim().Trim('\uFEFF').Trim();
            if (trimmed.Length >= 2 &&
                ((trimmed[0] == '"' && trimmed[trimmed.Length - 1] == '"') ||
                 (trimmed[0] == '\'' && trimmed[trimmed.Length - 1] == '\'')))
            {
                trimmed = trimmed.Substring(1, trimmed.Length - 2).Trim();
            }
            return trimmed;
        }

        private static string SafeFullPath(string path)
        {
            try
            {
                return Path.GetFullPath(path);
            }
            catch
            {
                return path;
            }
        }
    }
}
