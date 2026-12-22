package gcloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// jsonMarshalIndent encodes v as indented JSON terminated by a newline.
func jsonMarshalIndent(v any) ([]byte, error) {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// jsonMarshal encodes a single JSON value.
func jsonMarshal(v any) ([]byte, error) {
	return json.Marshal(v)
}

// docsBaseURL is the pinned reference source.
const docsBaseURL = "https://cloud.google.com/sdk/gcloud/reference/"

// fetchTimeout bounds a single reference page download.
const fetchTimeout = 20 * time.Second

// fetchWorkers is the number of concurrent page downloads.
const fetchWorkers = 6

// fetchRetryAttempts is the number of attempts per page.
const fetchRetryAttempts = 2

// maxPages caps the total number of captured pages. The plan (root page,
// discovered top-level command tree, pinned deep pages) stays below this
// bound; exceeding it fails loudly so the page list must be trimmed
// deliberately.
const maxPages = 520

// docsCacheEnv overrides the HTML cache directory.
const docsCacheEnv = "SPELL_GCLOUD_DOCS_CACHE"

// fetchUserAgent is required by cloud.google.com to serve pages reliably.
const fetchUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36"

// refreshSummary is the tool summary written to fixtures/meta.json. It
// mirrors the root reference page NAME section.
const refreshSummary = "Google Cloud SDK command-line tool for managing Google Cloud resources and developer workflow."

// Refresh recaptures the gcloud reference fixtures from the pinned
// cloud.google.com pages:
//
//  1. The root reference page is fetched; its GROUPS and COMMANDS sections
//     discover the top-level command tree.
//  2. The root page, the major top-level groups in majorGroups, and the
//     pinned deep pages in pages.go are downloaded with bounded concurrency.
//     HTML pages are cached in a temporary directory outside the repository
//     so repeated refreshes are fast.
//  3. Each page is reduced to cleaned plain text and written atomically as
//     fixtures/help.json and fixtures/meta.json.
//
// Pages that 404 or fail extraction are logged and skipped; the page list
// itself is pinned. This is a docs-snapshot adapter: the captured text
// documents the reference site, not a locally installed binary.
func (a *Adapter) Refresh(ctx context.Context, fixtureDir string, logf func(format string, args ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}

	rootHTML, err := fetchPage(ctx, pageURL(""))
	if err != nil {
		return fmt.Errorf("gcloud: fetch root reference page: %w", err)
	}
	rootText, err := extractPage(rootHTML)
	if err != nil {
		return fmt.Errorf("gcloud: extract root reference page: %w", err)
	}
	rootDoc := parseDocsText(rootText)

	// The capture is bounded and prioritized: the root page, the major
	// top-level groups and the pinned deep pages that fall under them.
	// Other top-level groups listed on the root page are not fetched; they
	// surface as summary-only entries from the root GROUPS section.
	plan := []string{""}
	plan = append(plan, majorGroups...)
	plan = append(plan, deepPaths...)
	plan = dedupeSorted(plan)
	if len(plan) > maxPages {
		return fmt.Errorf("gcloud: capture plan needs %d pages, exceeds cap %d; trim pages.go", len(plan), maxPages)
	}
	logf("gcloud: capturing %d pages (%d major groups, %d pinned deep pages); %d top-level groups listed on root",
		len(plan), len(majorGroups), len(deepPaths), len(rootDoc.Children))

	pages := map[string]string{"": rootText}
	failures := 0
	var mu sync.Mutex
	paths := make(chan string)
	var wg sync.WaitGroup
	for i := 0; i < fetchWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range paths {
				text, err := capturePage(ctx, p)
				mu.Lock()
				if err != nil {
					failures++
					logf("gcloud: failed %s: %v", p, err)
				} else {
					pages[p] = text
				}
				mu.Unlock()
			}
		}()
	}
	for _, p := range plan[1:] {
		select {
		case paths <- p:
		case <-ctx.Done():
			close(paths)
			return fmt.Errorf("gcloud: refresh canceled: %w", ctx.Err())
		}
	}
	close(paths)
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("gcloud: refresh canceled: %w", err)
	}
	if failures > 0 {
		logf("gcloud: %d pages failed and are skipped", failures)
	}

	snapshotDate := time.Now().UTC().Format("2006-01-02")
	if err := writeFixtures(fixtureDir, pages, snapshotDate); err != nil {
		return err
	}
	logf("gcloud: wrote %d pages to %s (snapshot %s)", len(pages), fixtureDir, snapshotDate)
	return nil
}

// capturePage fetches and extracts one reference page.
func capturePage(ctx context.Context, path string) (string, error) {
	htmlText, err := fetchPage(ctx, pageURL(path))
	if err != nil {
		return "", err
	}
	text, err := extractPage(htmlText)
	if err != nil {
		return "", err
	}
	return text, nil
}

// cacheDir returns the HTML cache directory outside the repository.
func cacheDir() string {
	if custom := strings.TrimSpace(os.Getenv(docsCacheEnv)); custom != "" {
		return custom
	}
	return filepath.Join(os.TempDir(), "spell-gcloud-docs-cache")
}

// fetchPage downloads one reference page, consulting the local HTML cache
// first so repeated refreshes do not re-download unchanged pages.
func fetchPage(ctx context.Context, url string) (string, error) {
	cachePath := filepath.Join(cacheDir(), cacheKey(url)+".html")
	if data, err := os.ReadFile(cachePath); err == nil && len(data) > 0 {
		return string(data), nil
	}
	var lastErr error
	for attempt := 0; attempt < fetchRetryAttempts; attempt++ {
		data, err := httpGet(ctx, url)
		if err == nil {
			if err := os.MkdirAll(cacheDir(), 0o755); err == nil {
				// Best effort cache write; a cache miss is not fatal.
				_ = os.WriteFile(cachePath, data, 0o644)
			}
			return string(data), nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		select {
		case <-time.After(500 * time.Millisecond):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return "", lastErr
}

// httpGet performs one HTTP GET with the pinned browser user agent and a
// 20 second timeout.
func httpGet(ctx context.Context, url string) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", fetchUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("page not found (404)")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return data, nil
}

// cacheKey derives a stable cache file name from a URL.
func cacheKey(url string) string {
	sum := sha256.Sum256([]byte(url))
	return hex.EncodeToString(sum[:])[:24]
}

// dedupeSorted removes duplicates from the page plan and sorts it.
func dedupeSorted(paths []string) []string {
	seen := make(map[string]bool, len(paths))
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// writeFixtures atomically writes help.json and meta.json. Files are only
// rewritten when their content changes so repeated refreshes against
// unchanged pages stay byte-identical.
func writeFixtures(fixtureDir string, pages map[string]string, snapshotDate string) error {
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		return fmt.Errorf("gcloud: create fixture dir: %w", err)
	}
	if err := writeIfChanged(filepath.Join(fixtureDir, helpFile), []byte(marshalJSON(pages))); err != nil {
		return err
	}
	meta := fixtureMeta{
		ID:             toolID,
		Name:           toolID,
		Summary:        refreshSummary,
		Version:        "docs-" + snapshotDate,
		SourceKind:     "docs",
		SourceRef:      docsBaseURL,
		SnapshotDate:   snapshotDate,
		AdapterVersion: "1",
		Notes: fmt.Sprintf("Docs-snapshot adapter: the gcloud binary was not available, so fixtures capture the "+
			"official command reference pages on cloud.google.com pinned by pages.go. Coverage: the root "+
			"page, %d major top-level groups, and %d pinned deep pages (roughly 200 reference pages); the "+
			"remaining top-level groups listed on the root page and uncaptured subcommands surface as "+
			"summary-only entries from captured GROUPS and COMMANDS listings. Snapshot date %s.",
			len(majorGroups), len(deepPaths), snapshotDate),
	}
	raw, err := jsonMarshalIndent(meta)
	if err != nil {
		return fmt.Errorf("gcloud: encode %s: %w", metaFile, err)
	}
	return writeIfChanged(filepath.Join(fixtureDir, metaFile), raw)
}

// marshalJSON renders the help pages as deterministic indented JSON with
// sorted keys and no timestamps.
func marshalJSON(pages map[string]string) string {
	var b strings.Builder
	b.WriteString("{\n")
	keys := make([]string, 0, len(pages))
	for k := range pages {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		key, _ := jsonMarshal(k)
		value, _ := jsonMarshal(pages[k])
		b.WriteString("  ")
		b.Write(key)
		b.WriteString(": ")
		b.Write(value)
		if i < len(keys)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// writeIfChanged writes data atomically only when the file content differs.
func writeIfChanged(path string, data []byte) error {
	if existing, err := os.ReadFile(path); err == nil && string(existing) == string(data) {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("gcloud: write %s: %w", filepath.Base(tmp), err)
	}
	// os.Rename does not replace existing files on Windows.
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("gcloud: replace %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("gcloud: finalize %s: %w", filepath.Base(path), err)
	}
	return nil
}
