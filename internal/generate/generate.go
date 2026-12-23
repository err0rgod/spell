// Package generate builds per-tool spellbook packs, the pack manifest, and
// the embedded bootstrap packs from registered tool adapters.
package generate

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
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"spell/internal/spellbook"
)

// BootstrapTools lists the tools whose packs are embedded in the spell binary.
// They stay small so the binary remains lightweight; every other tool is
// installed on demand with "spell add".
var BootstrapTools = []string{"git", "curl"}

// packInfo is the manifest entry shape written to spellbookdata/packs.json.
// It mirrors spellbook.PackInfo and adds generation provenance.
type packInfo struct {
	Tool      string   `json:"tool"`
	Name      string   `json:"name"`
	Aliases   []string `json:"aliases,omitempty"`
	Version   string   `json:"version"`
	Summary   string   `json:"summary,omitempty"`
	Entries   int      `json:"entries"`
	File      string   `json:"file"`
	Size      int64    `json:"size"`
	SHA256    string   `json:"sha256"`
	Digest    string   `json:"digest"`
	Bootstrap bool     `json:"bootstrap,omitempty"`
}

// manifestFile is the on-disk and embedded packs.json shape.
type manifestFile struct {
	SchemaVersion    int        `json:"schema_version"`
	GeneratorVersion string     `json:"generator_version"`
	Bootstrap        []string   `json:"bootstrap"`
	Packs            []packInfo `json:"packs"`
}

// Options configures a generation or verification run.
type Options struct {
	// Root is the repository root containing indexers/ and spellbookdata/.
	Root string
	// Adapters is the ordered list of adapters to run.
	Adapters []spellbook.Adapter
	// Refresh recaptures fixtures before indexing. Never used at runtime.
	Refresh bool
	// Check verifies the committed packs instead of writing new ones.
	Check bool
	// Only limits generation to the listed tool IDs when non-empty.
	Only []string
	// Skip excludes the listed tool IDs when non-empty.
	Skip []string
	// Bootstrap overrides BootstrapTools when non-empty.
	Bootstrap []string
	// Logf receives progress messages. Nil discards output.
	Logf func(format string, args ...any)
}

// ToolSummary reports what one adapter produced.
type ToolSummary struct {
	Tool         string `json:"tool"`
	Version      string `json:"version"`
	Entries      int    `json:"entries"`
	Flags        int    `json:"flags"`
	Args         int    `json:"args"`
	FixtureFiles int    `json:"fixture_files"`
	FixtureBytes int64  `json:"fixture_bytes"`
	PackBytes    int64  `json:"pack_bytes"`
	Digest       string `json:"digest"`
	Bootstrap    bool   `json:"bootstrap"`
	DurationMS   int64  `json:"duration_ms"`
}

// Result is the outcome of a generation or check run.
type Result struct {
	Manifest   string        `json:"manifest"`
	Tools      []ToolSummary `json:"tools"`
	Total      int           `json:"total_entries"`
	PacksBytes int64         `json:"packs_bytes"`
}

// Run indexes adapters, validates results, and builds or verifies one pack
// per tool plus the manifest and embedded bootstrap packs.
func Run(ctx context.Context, opts Options) (Result, error) {
	var res Result
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	root := opts.Root
	if root == "" {
		var err error
		root, err = os.Getwd()
		if err != nil {
			return res, fmt.Errorf("resolve working directory: %w", err)
		}
	}
	bootstrapList := opts.Bootstrap
	if len(bootstrapList) == 0 {
		bootstrapList = BootstrapTools
	}
	bootstrap := make(map[string]bool, len(bootstrapList))
	for _, t := range bootstrapList {
		bootstrap[strings.TrimSpace(t)] = true
	}
	only := make(map[string]struct{}, len(opts.Only))
	for _, id := range opts.Only {
		if id = strings.TrimSpace(id); id != "" {
			only[id] = struct{}{}
		}
	}
	skip := make(map[string]struct{}, len(opts.Skip))
	for _, id := range opts.Skip {
		if id = strings.TrimSpace(id); id != "" {
			skip[id] = struct{}{}
		}
	}

	outDir := filepath.Join(root, "spellbookdata")
	packsDir := filepath.Join(outDir, "packs")
	bootstrapDir := filepath.Join(outDir, "bootstrap")
	manifestPath := filepath.Join(outDir, "packs.json")

	selected := func(id string) bool {
		if len(only) > 0 {
			if _, ok := only[id]; !ok {
				return false
			}
		}
		if _, ok := skip[id]; ok {
			return false
		}
		return true
	}

	// Existing manifest is preserved when Only or Skip is used so partial
	// rebuilds keep their sibling packs.
	existing := manifestFile{}
	haveExisting := false
	if raw, err := os.ReadFile(manifestPath); err == nil {
		if err := json.Unmarshal(raw, &existing); err == nil && existing.SchemaVersion == spellbook.SchemaVersion {
			haveExisting = true
		}
	}
	byTool := make(map[string]packInfo)
	if haveExisting && (len(only) > 0 || len(skip) > 0) {
		for _, p := range existing.Packs {
			byTool[p.Tool] = p
		}
	}
	partial := len(only) > 0 || len(skip) > 0

	seen := make(map[string]struct{})
	planned := make([]packInfo, 0)
	for _, adapter := range opts.Adapters {
		id := adapter.ID()
		if _, dup := seen[id]; dup {
			return res, fmt.Errorf("duplicate adapter id %q", id)
		}
		seen[id] = struct{}{}
		if !selected(id) {
			if _, ok := skip[id]; ok {
				logf("[%s] skipped", id)
			}
			continue
		}
		fixtureDir := filepath.Join(root, "indexers", id, "fixtures")
		if opts.Refresh {
			refresher, ok := adapter.(spellbook.Refresher)
			if !ok {
				logf("[%s] refresh not supported; using committed fixtures", id)
			} else {
				logf("[%s] refreshing fixtures", id)
				if err := refresher.Refresh(ctx, fixtureDir, logf); err != nil {
					return res, fmt.Errorf("%s: refresh fixtures: %w", id, err)
				}
			}
		}
		start := time.Now()
		tr, err := adapter.Index(ctx, fixtureDir)
		if err != nil {
			return res, fmt.Errorf("%s: index fixtures: %w", id, err)
		}
		if tr.Tool.ID != id {
			return res, fmt.Errorf("%s: adapter returned mismatched tool id %q", id, tr.Tool.ID)
		}
		if tr.Tool.Name == "" {
			tr.Tool.Name = id
		}
		// Every pack holds a single tool, so entry IDs must not reference
		// records that live in another pack.
		for i := range tr.Entries {
			for _, rel := range tr.Entries[i].Related {
				if !strings.HasPrefix(rel, id+":") && rel != id {
					return res, fmt.Errorf("%s: entry %s relates to %s outside its own pack", id, tr.Entries[i].ID, rel)
				}
			}
		}
		hash, files, size, err := HashDir(fixtureDir)
		if err != nil {
			return res, fmt.Errorf("%s: hash fixtures: %w", id, err)
		}
		tr.Tool.FixtureSHA256 = hash
		prepared, err := spellbook.PrepareResults([]spellbook.Result{tr})
		if err != nil {
			return res, err
		}
		digest, err := spellbook.CanonicalDigest(prepared)
		if err != nil {
			return res, err
		}
		flags, args := 0, 0
		for _, e := range prepared[0].Entries {
			flags += len(e.Flags)
			args += len(e.Args)
		}
		res.Total += len(tr.Entries)
		logf("[%s] version=%s entries=%d flags=%d args=%d fixtures=%d files/%d bytes in %dms",
			id, tr.Tool.Version, len(tr.Entries), flags, args, files, size, time.Since(start).Milliseconds())

		if opts.Check {
			info, ok := existingPack(existing, id)
			if !ok {
				return res, fmt.Errorf("[%s] missing from %s; run go run ./tools/spellgen", id, manifestPath)
			}
			if info.Digest != digest {
				return res, fmt.Errorf("[%s] pack is stale: manifest digest %s, fixtures digest %s; run go run ./tools/spellgen", id, info.Digest, digest)
			}
			gzPath := filepath.Join(packsDir, info.File)
			gz, err := readFile(gzPath)
			if err != nil {
				return res, fmt.Errorf("[%s] missing pack file %s: %w", id, gzPath, err)
			}
			if got := sha256Hex(gz); !strings.EqualFold(got, info.SHA256) {
				return res, fmt.Errorf("[%s] pack %s checksum mismatch (manifest %s, file %s)", id, info.File, info.SHA256, got)
			}
			if err := verifyPack(ctx, gz, id, digest); err != nil {
				return res, err
			}
			if bootstrap[id] {
				bootPath := filepath.Join(bootstrapDir, id+".db.gz")
				boot, err := readFile(bootPath)
				if err != nil {
					return res, fmt.Errorf("[%s] bootstrap pack missing: %w", id, err)
				}
				if !bytes.Equal(boot, gz) {
					return res, fmt.Errorf("[%s] bootstrap pack differs from packs/%s; run go run ./tools/spellgen", id, info.File)
				}
			}
			res.Tools = append(res.Tools, ToolSummary{
				Tool: id, Version: tr.Tool.Version, Entries: len(tr.Entries), Flags: flags, Args: args,
				FixtureFiles: files, FixtureBytes: size, PackBytes: info.Size, Digest: digest,
				Bootstrap: bootstrap[id], DurationMS: time.Since(start).Milliseconds(),
			})
			res.PacksBytes += info.Size
			byTool[id] = info
			planned = append(planned, info)
			logf("[check] %s pack matches fixtures: %s", id, digest)
			continue
		}

		if err := os.MkdirAll(packsDir, 0o755); err != nil {
			return res, fmt.Errorf("create packs directory: %w", err)
		}
		tmpDB, err := os.CreateTemp(packsDir, ".pack-*.db")
		if err != nil {
			return res, fmt.Errorf("create temp pack database: %w", err)
		}
		tmpPath := tmpDB.Name()
		tmpDB.Close()
		built, err := spellbook.BuildDB(ctx, tmpPath, prepared)
		if err != nil {
			os.Remove(tmpPath)
			return res, err
		}
		if built != digest {
			os.Remove(tmpPath)
			return res, fmt.Errorf("internal error: build digest %s differs from canonical digest %s", built, digest)
		}
		var gz bytes.Buffer
		if err := gzipInto(&gz, tmpPath); err != nil {
			os.Remove(tmpPath)
			return res, err
		}
		os.Remove(tmpPath)
		fileName := id + ".db.gz"
		gzBytes := gz.Bytes()
		if err := writeFileAtomic(filepath.Join(packsDir, fileName), gzBytes); err != nil {
			return res, fmt.Errorf("[%s] write pack: %w", id, err)
		}
		if bootstrap[id] {
			if err := os.MkdirAll(bootstrapDir, 0o755); err != nil {
				return res, fmt.Errorf("create bootstrap directory: %w", err)
			}
			if err := writeFileAtomic(filepath.Join(bootstrapDir, id+".db.gz"), gzBytes); err != nil {
				return res, fmt.Errorf("[%s] write bootstrap pack: %w", id, err)
			}
		}
		info := packInfo{
			Tool: id, Name: tr.Tool.Name, Aliases: append([]string(nil), tr.Tool.Aliases...), Version: tr.Tool.Version, Summary: tr.Tool.Summary, Entries: len(tr.Entries),
			File: fileName, Size: int64(len(gzBytes)), SHA256: sha256Hex(gzBytes), Digest: digest,
			Bootstrap: bootstrap[id],
		}
		byTool[id] = info
		planned = append(planned, info)
		res.PacksBytes += info.Size
		res.Tools = append(res.Tools, ToolSummary{
			Tool: id, Version: tr.Tool.Version, Entries: len(tr.Entries), Flags: flags, Args: args,
			FixtureFiles: files, FixtureBytes: size, PackBytes: info.Size, Digest: digest,
			Bootstrap: bootstrap[id], DurationMS: time.Since(start).Milliseconds(),
		})
		logf("[build] %s pack: entries=%d gzip=%d bytes digest=%s", id, len(tr.Entries), info.Size, digest)
	}

	if opts.Check {
		if !partial {
			// Every adapter must be present in the manifest and on disk.
			if len(existing.Packs) != len(opts.Adapters) {
				return res, fmt.Errorf("manifest lists %d packs, registry has %d adapters; run go run ./tools/spellgen", len(existing.Packs), len(opts.Adapters))
			}
			for _, adapter := range opts.Adapters {
				if _, ok := existingPack(existing, adapter.ID()); !ok {
					return res, fmt.Errorf("pack %q missing from manifest; run go run ./tools/spellgen", adapter.ID())
				}
			}
			for _, p := range existing.Packs {
				if bootstrap[p.Tool] {
					boot, err := readFile(filepath.Join(bootstrapDir, p.Tool+".db.gz"))
					if err != nil {
						return res, fmt.Errorf("[%s] bootstrap pack missing: %w", p.Tool, err)
					}
					gz, err := readFile(filepath.Join(packsDir, p.File))
					if err != nil {
						return res, err
					}
					if !bytes.Equal(boot, gz) {
						return res, fmt.Errorf("[%s] bootstrap pack differs from packs/%s", p.Tool, p.File)
					}
				}
			}
		}
		res.Manifest = manifestPath
		logf("[check] all packs match fixtures")
		return res, nil
	}

	if len(byTool) == 0 {
		return res, errors.New("no adapters selected")
	}
	// Prune stale pack files and bootstrap copies that are no longer listed.
	wantedFiles := make(map[string]bool)
	for _, p := range byTool {
		wantedFiles[p.File] = true
	}
	if entries, err := os.ReadDir(packsDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if wantedFiles[e.Name()] {
				continue
			}
			os.Remove(filepath.Join(packsDir, e.Name()))
		}
	}
	if entries, err := os.ReadDir(bootstrapDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".db.gz")
			if info, ok := byTool[name]; !ok || !info.Bootstrap {
				os.Remove(filepath.Join(bootstrapDir, e.Name()))
			}
		}
	}

	manifest := manifestFile{
		SchemaVersion:    spellbook.SchemaVersion,
		GeneratorVersion: spellbook.GeneratorVersion,
		Bootstrap:        []string{},
		Packs:            []packInfo{},
	}
	for _, id := range bootstrapList {
		if info, ok := byTool[id]; ok && info.Bootstrap {
			manifest.Bootstrap = append(manifest.Bootstrap, id)
		}
	}
	for _, p := range byTool {
		manifest.Packs = append(manifest.Packs, p)
	}
	sort.SliceStable(manifest.Packs, func(i, j int) bool { return manifest.Packs[i].Tool < manifest.Packs[j].Tool })
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return res, err
	}
	raw = append(raw, '\n')
	if err := writeFileAtomic(manifestPath, raw); err != nil {
		return res, fmt.Errorf("write pack manifest: %w", err)
	}
	res.Manifest = manifestPath
	logf("[build] %d packs, %d entries total, %d bytes gzipped, manifest %s", len(manifest.Packs), res.Total, res.PacksBytes, manifestPath)
	return res, nil
}

func existingPack(m manifestFile, tool string) (packInfo, bool) {
	for _, p := range m.Packs {
		if p.Tool == tool {
			return p, true
		}
	}
	return packInfo{}, false
}

// verifyPack opens gzip-compressed pack bytes and confirms it is a valid
// single-tool spellbook with the expected logical digest.
func verifyPack(ctx context.Context, gz []byte, tool, digest string) error {
	tmpDir, err := os.MkdirTemp("", "spell-check-*")
	if err != nil {
		return fmt.Errorf("create temp directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	dbPath := filepath.Join(tmpDir, tool+".db")
	if err := gunzipBytes(gz, dbPath); err != nil {
		return err
	}
	store, err := spellbook.Open(ctx, dbPath)
	if err != nil {
		return fmt.Errorf("[%s] invalid pack: %w", tool, err)
	}
	defer store.Close()
	tools, err := store.Tools(ctx)
	if err != nil {
		return fmt.Errorf("[%s] read pack tools: %w", tool, err)
	}
	if len(tools) != 1 || tools[0].ID != tool {
		return fmt.Errorf("[%s] pack does not contain exactly the advertised tool", tool)
	}
	existing, err := store.MetaValue(ctx, "logical_digest")
	if err != nil {
		return fmt.Errorf("[%s] read pack digest: %w", tool, err)
	}
	if existing != digest {
		return fmt.Errorf("[%s] pack database digest %s differs from fixtures digest %s; run go run ./tools/spellgen", tool, existing, digest)
	}
	gen, err := store.MetaValue(ctx, "generator_version")
	if err != nil {
		return fmt.Errorf("[%s] read pack generator version: %w", tool, err)
	}
	if gen != spellbook.GeneratorVersion {
		return fmt.Errorf("[%s] pack was built by generator %s, current is %s; regenerate", tool, gen, spellbook.GeneratorVersion)
	}
	return nil
}

func readFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// HashDir returns a deterministic SHA-256 digest of all files under dir,
// along with the file count and total bytes. Paths are sorted and hashed with
// their slash-normalized relative names so the digest is stable across
// operating systems. Text line endings are normalized from CRLF to LF before
// hashing so Windows checkouts with autocrlf produce the same digest as LF
// checkouts on Linux and macOS; binary files are hashed untouched. A missing
// directory hashes as empty.
func HashDir(dir string) (digest string, files int, total int64, err error) {
	if _, statErr := os.Stat(dir); statErr != nil {
		if os.IsNotExist(statErr) {
			sum := sha256.Sum256(nil)
			return hex.EncodeToString(sum[:]), 0, 0, nil
		}
		return "", 0, 0, statErr
	}
	var paths []string
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		paths = append(paths, path)
		return nil
	})
	if err != nil {
		return "", 0, 0, err
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, p := range paths {
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return "", 0, 0, err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return "", 0, 0, err
		}
		normalized := normalizeLineEndings(raw)
		fmt.Fprintf(h, "%s\x00%d\x00", filepath.ToSlash(rel), len(normalized))
		h.Write(normalized)
		h.Write([]byte{0})
		files++
		total += int64(len(normalized))
	}
	return hex.EncodeToString(h.Sum(nil)), files, total, nil
}

// normalizeLineEndings converts CRLF pairs to LF so hashes and generated
// digests do not depend on the platform line-ending convention of a checkout.
// Lone carriage returns are left untouched. Binary files (any data containing
// a NUL byte, such as gzip fixtures) are returned unchanged so their bytes are
// never rewritten.
func normalizeLineEndings(data []byte) []byte {
	if bytes.IndexByte(data, '\r') < 0 || bytes.IndexByte(data, 0) >= 0 {
		return data
	}
	out := make([]byte, 0, len(data))
	for i := 0; i < len(data); i++ {
		if data[i] == '\r' && i+1 < len(data) && data[i+1] == '\n' {
			continue
		}
		out = append(out, data[i])
	}
	return out
}

func gzipInto(dst *bytes.Buffer, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open database for compression: %w", err)
	}
	defer in.Close()
	zw, err := gzip.NewWriterLevel(dst, gzip.BestCompression)
	if err != nil {
		return err
	}
	if _, err := io.Copy(zw, in); err != nil {
		zw.Close()
		return fmt.Errorf("compress database: %w", err)
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("finish compression: %w", err)
	}
	return nil
}

func gunzipBytes(gz []byte, dst string) error {
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return fmt.Errorf("read pack: %w", err)
	}
	defer zr.Close()
	out, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("create extracted pack: %w", err)
	}
	if _, err := io.Copy(out, zr); err != nil {
		out.Close()
		return fmt.Errorf("extract pack: %w", err)
	}
	if err := out.Close(); err != nil {
		return err
	}
	return nil
}

// writeFileAtomic writes data to a temporary file in the same directory and
// renames it into place, replacing any existing file on Windows too.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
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
