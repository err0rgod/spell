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
	"sort"
	"strings"
	"time"

	"spell/spellbookdata"
)

// DefaultPacksURL is the base URL for release-published tool packs and the
// pack manifest. It can be overridden with SPELL_PACKS_URL or the --source
// flag on "spell add".
const DefaultPacksURL = "https://github.com/err0rgod/spell/releases/latest/download"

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
	Entries int      `json:"entries"`
	File    string   `json:"file"`
	Size    int64    `json:"size"`
	SHA256  string   `json:"sha256"`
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

// PacksDir returns the directory holding installed per-tool packs.
// SPELL_PACKS_DIR overrides the default under the user config directory.
func PacksDir() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("SPELL_PACKS_DIR")); custom != "" {
		return custom, nil
	}
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "spell", "packs"), nil
}

// BootstrapDir returns the cache directory where embedded bootstrap packs are
// extracted.
func BootstrapDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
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

// extractGzip writes gzip data to a file under dir and returns the file path.
// The file name includes a content hash so upgrades never reuse stale data.
func extractGzip(dir, kind string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("%s pack data is empty", kind)
	}
	sum := sha256.Sum256(data)
	name := kind + "-" + hex.EncodeToString(sum[:8]) + ".db"
	target := filepath.Join(dir, name)
	if info, err := os.Stat(target); err == nil && info.Size() > 0 {
		return target, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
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
	if _, err := io.Copy(tmp, zr); err != nil {
		tmp.Close()
		return "", fmt.Errorf("extract %s pack: %w", kind, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close pack file: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		if info, statErr := os.Stat(target); statErr == nil && info.Size() > 0 {
			return target, nil
		}
		return "", fmt.Errorf("install pack cache file: %w", err)
	}
	cleanup = false
	return target, nil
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
		data, ok := spellbookdata.Bootstrap[tool]
		if !ok || len(data) == 0 {
			return nil, fmt.Errorf("embedded bootstrap pack %q is missing", tool)
		}
		path, err := extractGzip(dir, "bootstrap-"+tool, data)
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// InstalledPacks lists installed packs in the packs directory ordered by tool
// ID. A missing directory is not an error.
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
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("read pack metadata %s: %w", e.Name(), err)
		}
		var p InstalledPack
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("parse pack metadata %s: %w", e.Name(), err)
		}
		if p.Tool == "" || p.FileName == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, p.FileName)); err != nil {
			return nil, fmt.Errorf("installed pack %s is missing its database file %s: %w", p.Tool, p.FileName, err)
		}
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
		for _, s := range stores {
			s.Close()
		}
		return nil, err
	}
	for _, p := range bootstrapPaths {
		if err := add(p); err != nil {
			for _, s := range stores {
				s.Close()
			}
			return nil, err
		}
	}
	installedPaths, err := InstalledPaths()
	if err != nil {
		for _, s := range stores {
			s.Close()
		}
		return nil, err
	}
	for _, p := range installedPaths {
		if err := add(p); err != nil {
			for _, s := range stores {
				s.Close()
			}
			return nil, err
		}
	}
	return NewLibrary(stores...), nil
}

// FetchManifest downloads and decodes the pack manifest from a source base URL
// using the given HTTP client (nil uses a default client with a 30s timeout).
func FetchManifest(ctx context.Context, baseURL string, hc *http.Client) (PackManifest, error) {
	var m PackManifest
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return m, errors.New("packs source URL is empty")
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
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
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return m, fmt.Errorf("read pack manifest: %w", err)
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("parse pack manifest: %w", err)
	}
	if m.SchemaVersion != SchemaVersion {
		return m, fmt.Errorf("pack manifest schema version %d is not supported (expected %d)", m.SchemaVersion, SchemaVersion)
	}
	return m, nil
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
		fetch := func(file string) ([]byte, error) {
			if file == "" || strings.ContainsAny(file, `/\`) || file == "." || file == ".." {
				return nil, fmt.Errorf("invalid pack file name %q in manifest", file)
			}
			reqCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			u := base + "/" + url.PathEscape(file)
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Accept", "application/octet-stream")
			req.Header.Set("User-Agent", "spell-packs/1")
			if hc == nil {
				hc = &http.Client{}
			}
			resp, err := hc.Do(req)
			if err != nil {
				return nil, fmt.Errorf("fetch pack %s: %w", file, err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return nil, fmt.Errorf("fetch pack %s: HTTP %d", file, resp.StatusCode)
			}
			data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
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
	raw, err := os.ReadFile(filepath.Join(source, "packs.json"))
	if err != nil {
		return PackManifest{}, nil, fmt.Errorf("read packs source manifest: %w", err)
	}
	var m PackManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return PackManifest{}, nil, fmt.Errorf("parse packs source manifest: %w", err)
	}
	if m.SchemaVersion != SchemaVersion {
		return PackManifest{}, nil, fmt.Errorf("pack manifest schema version %d is not supported (expected %d)", m.SchemaVersion, SchemaVersion)
	}
	dir := source
	fetch := func(file string) ([]byte, error) {
		if file == "" || strings.ContainsAny(file, `/\`) || file == "." || file == ".." {
			return nil, fmt.Errorf("invalid pack file name %q in manifest", file)
		}
		return os.ReadFile(filepath.Join(dir, file))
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
// database, checks that it opens with the current schema version and contains
// only the advertised tool, then writes the metadata atomically.
func InstallPack(ctx context.Context, p PackInfo, data []byte) error {
	if p.Tool == "" || p.File == "" {
		return errors.New("pack manifest entry is incomplete")
	}
	if p.SHA256 == "" {
		return fmt.Errorf("pack %s has no sha256 in the manifest", p.Tool)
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
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create packs directory: %w", err)
	}
	tmpDir, err := os.MkdirTemp(dir, ".install-*")
	if err != nil {
		return fmt.Errorf("create pack staging directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	dbPath, err := extractGzip(tmpDir, p.Tool, data)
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
	meta := InstalledPack{
		PackInfo:        p,
		FileName:        p.Tool + ".db",
		InstalledSHA256: hex.EncodeToString(installedSum[:]),
	}
	if err := writeFileAtomic(filepath.Join(dir, meta.FileName), rawDB); err != nil {
		return fmt.Errorf("install pack %s: %w", p.Tool, err)
	}
	metaRaw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	metaRaw = append(metaRaw, '\n')
	if err := writeFileAtomic(filepath.Join(dir, p.Tool+".json"), metaRaw); err != nil {
		return fmt.Errorf("write pack metadata %s: %w", p.Tool, err)
	}
	return nil
}

// RemovePack deletes an installed pack and its metadata. Bootstrap packs
// cannot be removed.
func RemovePack(toolID string) (bool, error) {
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
	if err := json.Unmarshal(raw, &meta); err != nil {
		return false, fmt.Errorf("parse pack metadata: %w", err)
	}
	removed := false
	if meta.FileName != "" && filepath.Base(meta.FileName) == meta.FileName {
		if err := os.Remove(filepath.Join(dir, meta.FileName)); err == nil {
			removed = true
		} else if !os.IsNotExist(err) {
			return false, fmt.Errorf("remove pack %s: %w", toolID, err)
		}
	}
	if err := os.Remove(metaPath); err != nil && !os.IsNotExist(err) {
		return false, fmt.Errorf("remove pack metadata %s: %w", toolID, err)
	}
	return removed, nil
}

// writeFileAtomic writes data to a temporary file in the same directory and
// renames it into place, replacing any existing file on Windows too.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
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
	if err := os.Rename(tmpPath, path); err != nil {
		if removeErr := os.Remove(path); removeErr == nil || errors.Is(removeErr, os.ErrNotExist) {
			if renameErr := os.Rename(tmpPath, path); renameErr == nil {
				return nil
			}
		}
		os.Remove(tmpPath)
		return err
	}
	return nil
}
