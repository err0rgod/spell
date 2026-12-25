package spellbook

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"spell/spellbookdata"
)

// DefaultPacksURL is the base URL for release-published tool packs and the
// pack manifest. It can be overridden with SPELL_PACKS_URL or the --source
// flag on "spell add".
const DefaultPacksURL = "https://github.com/spell-cli/spell/releases/latest/download"

// Size limits for untrusted pack input. Compressed packs are capped before
// allocation and decompressed databases are capped while streaming, so a
// hostile manifest cannot exhaust memory or disk.
const (
	maxManifestBytes       = 4 << 20
	maxPackDownloadBytes   = 256 << 20
	maxPackDecompressed    = 512 << 20
	maxLocalManifestBytes  = 4 << 20
	packDownloadTimeout    = 2 * time.Minute
	manifestFetchTimeout   = 30 * time.Second
	defaultPackFilePattern = `^[A-Za-z0-9][A-Za-z0-9._-]*$`
)

// toolIDPattern restricts tool identifiers to lowercase identifiers that are
// safe as file names and as entry ID prefixes. It rejects path separators,
// dots, colons, and whitespace.
var toolIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// packFileNamePattern restricts manifest pack file names to a single safe
// base name with no path separators, colons, or leading dot.
var packFileNamePattern = regexp.MustCompile(defaultPackFilePattern)

// PackManifest lists the tool packs available at a source.
type PackManifest struct {
	SchemaVersion    int        `json:"schema_version"`
	GeneratorVersion string     `json:"generator_version"`
	Bootstrap        []string   `json:"bootstrap,omitempty"`
	Packs            []PackInfo `json:"packs"`
}

// PackInfo describes one tool pack file.
type PackInfo struct {
	Tool    string   `json:"tool"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
	Version string   `json:"version"`
	// Summary is the one-line description of the tool shown in listings.
	Summary string `json:"summary,omitempty"`
	Entries int    `json:"entries"`
	File    string `json:"file"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	// Digest is the logical spellbook digest used by spellgen -check. It is
	// optional at install time; installed pack metadata does not need it.
	Digest string `json:"digest,omitempty"`
	// Bootstrap marks packs embedded in the spell binary.
	Bootstrap bool `json:"bootstrap,omitempty"`
}

// InstalledPack is the on-disk metadata for one installed pack.
type InstalledPack struct {
	PackInfo
	// FileName is the extracted database file name inside the packs dir.
	FileName string `json:"file_name"`
	// InstalledSHA256 is the digest of the extracted database file.
	InstalledSHA256 string `json:"installed_sha256"`
}

// ValidToolID reports whether id is a safe lowercase tool identifier.
func ValidToolID(id string) bool {
	return toolIDPattern.MatchString(id)
}

// validPackFileName reports whether name is a safe single path segment for a
// pack file listed in a manifest.
func validPackFileName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, `/\:`) {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return packFileNamePattern.MatchString(name)
}

// validateManifest checks every pack entry before any file is fetched or
// installed. It rejects unsafe tool IDs and file names, missing hashes, and
// duplicate tool IDs.
func validateManifest(m PackManifest) error {
	if m.SchemaVersion != SchemaVersion {
		return fmt.Errorf("pack manifest schema version %d is not supported (expected %d)", m.SchemaVersion, SchemaVersion)
	}
	seen := make(map[string]bool, len(m.Packs))
	for _, p := range m.Packs {
		if !ValidToolID(p.Tool) {
			return fmt.Errorf("pack manifest contains invalid tool id %q", p.Tool)
		}
		if seen[p.Tool] {
			return fmt.Errorf("pack manifest lists tool %q more than once", p.Tool)
		}
		seen[p.Tool] = true
		if !validPackFileName(p.File) {
			return fmt.Errorf("pack %s has invalid file name %q in manifest", p.Tool, p.File)
		}
		if p.SHA256 == "" {
			return fmt.Errorf("pack %s has no sha256 in the manifest", p.Tool)
		}
		if p.Size < 0 {
			return fmt.Errorf("pack %s has a negative size in the manifest", p.Tool)
		}
	}
	for _, id := range m.Bootstrap {
		if !ValidToolID(id) {
			return fmt.Errorf("pack manifest contains invalid bootstrap tool id %q", id)
		}
	}
	return nil
}

// PacksDir returns the directory holding installed per-tool packs.
// SPELL_PACKS_DIR overrides the default under the user config directory.
func PacksDir() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("SPELL_PACKS_DIR")); custom != "" {
		return filepath.Abs(custom)
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return "", fmt.Errorf("resolve user config directory: %w", err)
	}
	return filepath.Join(base, "spell", "packs"), nil
}

// BootstrapDir returns the cache directory where embedded bootstrap packs are
// extracted.
func BootstrapDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return "", fmt.Errorf("resolve user cache directory: %w", err)
	}
	return filepath.Join(base, "spell", "bootstrap"), nil
}

// EmbeddedManifest decodes the manifest of bootstrap packs embedded in the
// binary.
func EmbeddedManifest() (PackManifest, error) {
	var m PackManifest
	if len(spellbookdata.Manifest) == 0 {
		return m, errors.New("no embedded pack manifest; run go run ./tools/spellgen")
	}
	if err := json.Unmarshal(spellbookdata.Manifest, &m); err != nil {
		return m, fmt.Errorf("parse embedded pack manifest: %w", err)
	}
	return m, nil
}

// extractGzipLimited decompresses gzip data into dir with a decompressed size
// cap, returning the extracted file path. The file name includes a content
// hash so upgrades never reuse stale data. Existing files with the right
// content hash are reused after a size check.
func extractGzipLimited(dir, kind string, data []byte, maxBytes int64) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("%s pack data is empty", kind)
	}
	sum := sha256.Sum256(data)
	name := kind + "-" + hex.EncodeToString(sum[:8]) + ".db"
	target := filepath.Join(dir, name)
	if info, err := os.Stat(target); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		return target, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create pack directory: %w", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("read %s pack: %w", kind, err)
	}
	defer zr.Close()
	tmp, err := os.CreateTemp(dir, ".pack-*.db")
	if err != nil {
		return "", fmt.Errorf("create pack cache file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmpPath)
		}
	}()
	limited := io.LimitReader(zr, maxBytes+1)
	n, err := io.Copy(tmp, limited)
	if err != nil {
		tmp.Close()
		return "", fmt.Errorf("extract %s pack: %w", kind, err)
	}
	if n > maxBytes {
		tmp.Close()
		return "", fmt.Errorf("extract %s pack: decompressed size exceeds the %d byte limit", kind, maxBytes)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close pack file: %w", err)
	}
	if err := replaceFile(tmpPath, target); err != nil {
		return "", fmt.Errorf("install pack cache file: %w", err)
	}
	cleanup = false
	return target, nil
}

// replaceFile renames src over dst. On Windows a rename over an existing file
// can fail transiently; it retries briefly before falling back to removing
// the destination and renaming again.
func replaceFile(src, dst string) error {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		if err := os.Rename(src, dst); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if _, statErr := os.Stat(dst); statErr != nil {
			// The destination does not exist; retrying will not help.
			break
		}
		time.Sleep(time.Duration(attempt+1) * 25 * time.Millisecond)
	}
	if removeErr := os.Remove(dst); removeErr != nil && !os.IsNotExist(removeErr) {
		return lastErr
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	return nil
}

// ExtractBootstrap extracts the embedded bootstrap packs and returns their
// database paths in manifest order.
func ExtractBootstrap() ([]string, error) {
	manifest, err := EmbeddedManifest()
	if err != nil {
		return nil, err
	}
	dir, err := BootstrapDir()
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, tool := range manifest.Bootstrap {
		if !ValidToolID(tool) {
			return nil, fmt.Errorf("embedded bootstrap tool id %q is invalid", tool)
		}
		data, ok := spellbookdata.Bootstrap[tool]
		if !ok || len(data) == 0 {
			return nil, fmt.Errorf("embedded bootstrap pack %q is missing", tool)
		}
		path, err := extractGzipLimited(dir, "bootstrap-"+tool, data, maxPackDecompressed)
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// InstalledPacks lists installed packs in the packs directory ordered by tool
// ID. A missing directory is not an error. Entries with unreadable metadata,
// missing database files, or a database that fails its recorded checksum are
// reported on stderr and skipped so one damaged pack cannot disable every
// command; RemovePack can still clean them up.
func InstalledPacks() ([]InstalledPack, error) {
	dir, err := PacksDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list installed packs: %w", err)
	}
	var packs []InstalledPack
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		metaPath := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(metaPath)
		if err != nil {
			warnf("spellbook: skipping pack metadata %s: %v", e.Name(), err)
			continue
		}
		var p InstalledPack
		if err := json.Unmarshal(raw, &p); err != nil {
			warnf("spellbook: skipping corrupt pack metadata %s: %v (remove it with spell remove %s)", e.Name(), err, strings.TrimSuffix(e.Name(), ".json"))
			continue
		}
		if !ValidToolID(p.Tool) || p.FileName == "" || filepath.Base(p.FileName) != p.FileName || strings.ContainsAny(p.FileName, `:/\`) {
			warnf("spellbook: skipping pack metadata %s with unsafe names", e.Name())
			continue
		}
		dbPath := filepath.Join(dir, p.FileName)
		info, err := os.Stat(dbPath)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			warnf("spellbook: skipping pack %s: database file %s is missing or empty (run spell remove %s, then spell add %s)", p.Tool, p.FileName, p.Tool, p.Tool)
			continue
		}
		if p.InstalledSHA256 != "" {
			if got, err := fileSHA256(dbPath); err != nil || !strings.EqualFold(got, p.InstalledSHA256) {
				warnf("spellbook: skipping pack %s: database file %s failed its checksum (run spell remove %s, then spell add %s)", p.Tool, p.FileName, p.Tool, p.Tool)
				continue
			}
		}
		p.FileName = filepath.Base(p.FileName)
		packs = append(packs, p)
	}
	sort.SliceStable(packs, func(i, j int) bool { return packs[i].Tool < packs[j].Tool })
	return packs, nil
}

// InstalledPaths returns the database paths of installed packs ordered by
// tool ID.
func InstalledPaths() ([]string, error) {
	packs, err := InstalledPacks()
	if err != nil {
		return nil, err
	}
	dir, err := PacksDir()
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(packs))
	for _, p := range packs {
		paths = append(paths, filepath.Join(dir, p.FileName))
	}
	return paths, nil
}

// OpenDefault opens every installed pack plus the embedded bootstrap packs.
// Installed packs override bootstrap packs for the same tool ID. If
// SPELL_SPELLBOOK points at a database file, that single database is opened
// instead, which is useful for development and tests.
func OpenDefault(ctx context.Context) (*Library, error) {
	if override := strings.TrimSpace(os.Getenv("SPELL_SPELLBOOK")); override != "" {
		s, err := Open(ctx, override)
		if err != nil {
			return nil, err
		}
		return NewLibrary(s), nil
	}
	var stores []*Store
	seen := make(map[string]bool)
	closeAll := func() {
		for _, s := range stores {
			s.Close()
		}
	}
	add := func(path string) error {
		abs, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		if seen[abs] {
			return nil
		}
		seen[abs] = true
		s, err := Open(ctx, abs)
		if err != nil {
			return err
		}
		stores = append(stores, s)
		return nil
	}
	bootstrapPaths, err := ExtractBootstrap()
	if err != nil {
		closeAll()
		return nil, err
	}
	for _, p := range bootstrapPaths {
		if err := add(p); err != nil {
			closeAll()
			return nil, err
		}
	}
	installedPaths, err := InstalledPaths()
	if err != nil {
		closeAll()
		return nil, err
	}
	for _, p := range installedPaths {
		if err := add(p); err != nil {
			closeAll()
			return nil, err
		}
	}
	return newDedupedLibrary(ctx, stores)
}

// newDedupedLibrary builds a Library from stores, dropping earlier stores
// whose tool IDs are also provided by a later store. Installed packs are
// added after bootstrap packs, so a later duplicate wins and its earlier
// store is closed. Every store is expected to hold one tool pack.
func newDedupedLibrary(ctx context.Context, stores []*Store) (*Library, error) {
	closeAll := func() {
		for _, s := range stores {
			if s != nil {
				s.Close()
			}
		}
	}
	owner := make(map[string]int)
	for i, s := range stores {
		tools, err := s.Tools(ctx)
		if err != nil {
			closeAll()
			return nil, err
		}
		for _, t := range tools {
			owner[t.ID] = i
		}
	}
	kept := make([]*Store, len(stores))
	for _, idx := range owner {
		kept[idx] = stores[idx]
	}
	final := make([]*Store, 0, len(stores))
	for i, s := range stores {
		if kept[i] == s {
			final = append(final, s)
			continue
		}
		// Replaced by a later pack for every tool it provided.
		s.Close()
	}
	return NewLibrary(final...), nil
}

// FetchManifest downloads and decodes the pack manifest from a source base URL
// using the given HTTP client (nil uses a default client with a 30s timeout).
// When a pack public key is configured (SPELL_PACK_PUBLIC_KEY or the embedded
// key), the detached packs.json.sig is fetched and verified against the raw
// manifest bytes before parsing; a missing or invalid signature fails. With no
// configured key the signature, if any, is ignored.
func FetchManifest(ctx context.Context, baseURL string, hc *http.Client) (PackManifest, error) {
	var m PackManifest
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return m, errors.New("packs source URL is empty")
	}
	if hc == nil {
		hc = &http.Client{Timeout: manifestFetchTimeout}
	}
	pub, err := ConfiguredPackPublicKey()
	if err != nil {
		return m, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, manifestFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, baseURL+"/packs.json", nil)
	if err != nil {
		return m, fmt.Errorf("build manifest request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "spell-packs/1")
	resp, err := hc.Do(req)
	if err != nil {
		return m, fmt.Errorf("fetch pack manifest: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return m, fmt.Errorf("fetch pack manifest: HTTP %d from %s/packs.json", resp.StatusCode, baseURL)
	}
	raw, err := readLimited(resp.Body, maxManifestBytes)
	if err != nil {
		return m, fmt.Errorf("read pack manifest: %w", err)
	}
	var sigB64 string
	var sigPresent bool
	if pub != nil {
		sigB64, sigPresent, err = fetchPackSignatureHTTP(reqCtx, hc, baseURL)
		if err != nil {
			return m, fmt.Errorf("fetch pack manifest signature: %w", err)
		}
	}
	if err := verifyManifestSignature(pub, raw, sigB64, sigPresent, baseURL); err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("parse pack manifest: %w", err)
	}
	if err := validateManifest(m); err != nil {
		return m, err
	}
	return m, nil
}

// readLimited reads at most max bytes and reports an error when the input is
// larger instead of silently truncating it.
func readLimited(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("input exceeds the %d byte limit", max)
	}
	return data, nil
}

// OpenSource loads a manifest from a local directory or an http(s) URL.
func OpenSource(ctx context.Context, source string, hc *http.Client) (PackManifest, func(file string) ([]byte, error), error) {
	source = strings.TrimSpace(source)
	if source == "" {
		source = strings.TrimSpace(os.Getenv("SPELL_PACKS_URL"))
	}
	if source == "" {
		source = DefaultPacksURL
	}
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		m, err := FetchManifest(ctx, source, hc)
		if err != nil {
			return PackManifest{}, nil, err
		}
		base := strings.TrimRight(source, "/")
		client := hc
		if client == nil {
			client = &http.Client{}
		}
		fetch := func(file string) ([]byte, error) {
			if !validPackFileName(file) {
				return nil, fmt.Errorf("invalid pack file name %q in manifest", file)
			}
			reqCtx, cancel := context.WithTimeout(ctx, packDownloadTimeout)
			defer cancel()
			u := base + "/" + url.PathEscape(file)
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Accept", "application/octet-stream")
			req.Header.Set("User-Agent", "spell-packs/1")
			resp, err := client.Do(req)
			if err != nil {
				return nil, fmt.Errorf("fetch pack %s: %w", file, err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return nil, fmt.Errorf("fetch pack %s: HTTP %d", file, resp.StatusCode)
			}
			data, err := readLimited(resp.Body, maxPackDownloadBytes)
			if err != nil {
				return nil, fmt.Errorf("read pack %s: %w", file, err)
			}
			return data, nil
		}
		return m, fetch, nil
	}
	// Local directory containing packs.json and pack files.
	info, err := os.Stat(source)
	if err != nil {
		return PackManifest{}, nil, fmt.Errorf("open packs source %s: %w", source, err)
	}
	if !info.IsDir() {
		return PackManifest{}, nil, fmt.Errorf("packs source %s must be a directory or an http(s) URL", source)
	}
	manifestPath := filepath.Join(source, "packs.json")
	mf, err := os.Open(manifestPath)
	if err != nil {
		return PackManifest{}, nil, fmt.Errorf("read packs source manifest: %w", err)
	}
	defer mf.Close()
	raw, err := readLimited(mf, maxLocalManifestBytes)
	if err != nil {
		return PackManifest{}, nil, fmt.Errorf("read packs source manifest: %w", err)
	}
	pub, err := ConfiguredPackPublicKey()
	if err != nil {
		return PackManifest{}, nil, err
	}
	var sigB64 string
	var sigPresent bool
	if pub != nil {
		sigB64, sigPresent, err = readLocalPackSignature(source)
		if err != nil {
			return PackManifest{}, nil, err
		}
	}
	if err := verifyManifestSignature(pub, raw, sigB64, sigPresent, source); err != nil {
		return PackManifest{}, nil, err
	}
	var m PackManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return PackManifest{}, nil, fmt.Errorf("parse packs source manifest: %w", err)
	}
	if err := validateManifest(m); err != nil {
		return PackManifest{}, nil, err
	}
	dir := source
	fetch := func(file string) ([]byte, error) {
		if !validPackFileName(file) {
			return nil, fmt.Errorf("invalid pack file name %q in manifest", file)
		}
		f, err := os.Open(filepath.Join(dir, file))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		return readLimited(f, maxPackDownloadBytes)
	}
	return m, fetch, nil
}

// FindPack returns the manifest entry for a tool id, name, or alias.
func (m PackManifest) FindPack(query string) (PackInfo, bool) {
	key := strings.ToLower(strings.TrimSpace(query))
	if key == "" {
		return PackInfo{}, false
	}
	for _, p := range m.Packs {
		if strings.ToLower(p.Tool) == key || strings.ToLower(p.Name) == key {
			return p, true
		}
	}
	for _, p := range m.Packs {
		for _, a := range p.Aliases {
			if strings.ToLower(a) == key {
				return p, true
			}
		}
	}
	return PackInfo{}, false
}

// InstallPack verifies and installs one pack into the packs directory. It
// verifies the compressed bytes against the manifest sha256, extracts the
// database with a size cap, checks that it opens with the current schema
// version and contains only the advertised tool, then installs the database
// under a content-addressed name and writes metadata last. If metadata
// writing fails the new database file is removed, leaving any previous
// install intact.
func InstallPack(ctx context.Context, p PackInfo, data []byte) error {
	if p.Tool == "" || p.File == "" {
		return errors.New("pack manifest entry is incomplete")
	}
	if !ValidToolID(p.Tool) {
		return fmt.Errorf("invalid tool id %q in pack manifest", p.Tool)
	}
	if !validPackFileName(p.File) {
		return fmt.Errorf("invalid file name %q for pack %s", p.File, p.Tool)
	}
	if p.SHA256 == "" {
		return fmt.Errorf("pack %s has no sha256 in the manifest", p.Tool)
	}
	if int64(len(data)) > maxPackDownloadBytes {
		return fmt.Errorf("pack %s exceeds the %d byte download limit", p.Tool, maxPackDownloadBytes)
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if !strings.EqualFold(got, p.SHA256) {
		return fmt.Errorf("pack %s failed checksum verification (expected %s, got %s)", p.Tool, p.SHA256, got)
	}
	if p.Size > 0 && int64(len(data)) != p.Size {
		return fmt.Errorf("pack %s size mismatch (manifest %d bytes, got %d)", p.Tool, p.Size, len(data))
	}
	dir, err := PacksDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create packs directory: %w", err)
	}
	tmpDir, err := os.MkdirTemp(dir, ".install-*")
	if err != nil {
		return fmt.Errorf("create pack staging directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	dbPath, err := extractGzipLimited(tmpDir, p.Tool, data, maxPackDecompressed)
	if err != nil {
		return fmt.Errorf("extract pack %s: %w", p.Tool, err)
	}
	store, err := Open(ctx, dbPath)
	if err != nil {
		return fmt.Errorf("pack %s is not a valid spellbook: %w", p.Tool, err)
	}
	tools, err := store.Tools(ctx)
	if err != nil {
		store.Close()
		return fmt.Errorf("pack %s: read tools: %w", p.Tool, err)
	}
	store.Close()
	if len(tools) != 1 || tools[0].ID != p.Tool {
		return fmt.Errorf("pack %s does not contain exactly the advertised tool", p.Tool)
	}
	rawDB, err := os.ReadFile(dbPath)
	if err != nil {
		return fmt.Errorf("read extracted pack %s: %w", p.Tool, err)
	}
	installedSum := sha256.Sum256(rawDB)
	dbSHA := hex.EncodeToString(installedSum[:])
	// Content-addressed database name: a new install never overwrites the
	// database referenced by the existing metadata, so an interrupted install
	// cannot corrupt the previous one.
	fileName := p.Tool + "-" + dbSHA[:12] + ".db"
	metaPath := filepath.Join(dir, p.Tool+".json")
	oldFileName := ""
	if oldRaw, err := os.ReadFile(metaPath); err == nil {
		var old InstalledPack
		if json.Unmarshal(oldRaw, &old) == nil && old.FileName != "" && filepath.Base(old.FileName) == old.FileName {
			oldFileName = old.FileName
		}
	}
	if err := writeFileAtomic(filepath.Join(dir, fileName), rawDB); err != nil {
		return fmt.Errorf("install pack %s: %w", p.Tool, err)
	}
	meta := InstalledPack{
		PackInfo:        p,
		FileName:        fileName,
		InstalledSHA256: dbSHA,
	}
	metaRaw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		os.Remove(filepath.Join(dir, fileName))
		return err
	}
	metaRaw = append(metaRaw, '\n')
	if err := writeFileAtomic(metaPath, metaRaw); err != nil {
		if fileName != oldFileName {
			os.Remove(filepath.Join(dir, fileName))
		}
		return fmt.Errorf("write pack metadata %s: %w", p.Tool, err)
	}
	if oldFileName != "" && oldFileName != fileName {
		os.Remove(filepath.Join(dir, oldFileName))
	}
	return nil
}

// RemovePack deletes an installed pack and its metadata. It tolerates
// corrupt metadata so a damaged pack can always be cleaned up: with
// unreadable metadata it removes the metadata file and the conventional
// <tool>.db file. A missing pack returns false and no error.
func RemovePack(toolID string) (bool, error) {
	if !ValidToolID(toolID) {
		return false, fmt.Errorf("invalid tool id %q", toolID)
	}
	dir, err := PacksDir()
	if err != nil {
		return false, err
	}
	metaPath := filepath.Join(dir, toolID+".json")
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("read pack metadata: %w", err)
	}
	var meta InstalledPack
	corrupt := json.Unmarshal(raw, &meta) != nil
	removed := false
	removeDB := func(name string) error {
		if name == "" || filepath.Base(name) != name || strings.ContainsAny(name, `:/\`) {
			return nil
		}
		if err := os.Remove(filepath.Join(dir, name)); err == nil {
			removed = true
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("remove pack %s: %w", toolID, err)
		}
		return nil
	}
	if corrupt {
		if err := removeDB(toolID + ".db"); err != nil {
			return false, err
		}
		// Remove content-addressed database files belonging to this tool.
		if entries, readErr := os.ReadDir(dir); readErr == nil {
			prefix := toolID + "-"
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".db") || !strings.HasPrefix(e.Name(), prefix) {
					continue
				}
				if err := removeDB(e.Name()); err != nil {
					return false, err
				}
			}
		}
	} else {
		if err := removeDB(meta.FileName); err != nil {
			return false, err
		}
	}
	if err := os.Remove(metaPath); err != nil && !os.IsNotExist(err) {
		return false, fmt.Errorf("remove pack metadata %s: %w", toolID, err)
	}
	return removed, nil
}

// fileSHA256 returns the hex sha256 of a file.
func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// writeFileAtomic writes data to a temporary file in the same directory and
// renames it into place, replacing any existing file on Windows too.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	if err := replaceFile(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return nil
}

// warnf writes a non-fatal diagnostic to stderr. It is used for damaged pack
// metadata so one bad file never disables every command.
func warnf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
}
