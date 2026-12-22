// Package generate builds the spellbook database and embedded snapshot from
// registered tool adapters.
package generate

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// Options configures a generation or verification run.
type Options struct {
	// Root is the repository root containing indexers/ and spellbookdata/.
	Root string
	// Adapters is the ordered list of adapters to run.
	Adapters []spellbook.Adapter
	// Refresh recaptures fixtures before indexing. Never used at runtime.
	Refresh bool
	// Check verifies the committed snapshot instead of writing a new one.
	Check bool
	// Only limits generation to the listed tool IDs when non-empty.
	Only []string
	// Skip excludes the listed tool IDs when non-empty.
	Skip []string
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
	DurationMS   int64  `json:"duration_ms"`
}

// Result is the outcome of a generation or check run.
type Result struct {
	Digest     string        `json:"digest"`
	Tools      []ToolSummary `json:"tools"`
	Total      int           `json:"total_entries"`
	DBBytes    int64         `json:"db_bytes"`
	GzipBytes  int64         `json:"gzip_bytes"`
	OutputPath string        `json:"output_path,omitempty"`
}

// Run indexes adapters, validates results, and either writes the snapshot or
// verifies that the existing snapshot matches the fixtures.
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

	var results []spellbook.Result
	seen := make(map[string]struct{})
	for _, adapter := range opts.Adapters {
		id := adapter.ID()
		if _, dup := seen[id]; dup {
			return res, fmt.Errorf("duplicate adapter id %q", id)
		}
		seen[id] = struct{}{}
		if len(only) > 0 {
			if _, ok := only[id]; !ok {
				continue
			}
		}
		if _, ok := skip[id]; ok {
			logf("[%s] skipped", id)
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
		hash, files, size, err := HashDir(fixtureDir)
		if err != nil {
			return res, fmt.Errorf("%s: hash fixtures: %w", id, err)
		}
		tr.Tool.FixtureSHA256 = hash
		flags, args := 0, 0
		for _, e := range tr.Entries {
			flags += len(e.Flags)
			args += len(e.Args)
		}
		results = append(results, tr)
		res.Tools = append(res.Tools, ToolSummary{
			Tool: id, Version: tr.Tool.Version, Entries: len(tr.Entries), Flags: flags, Args: args,
			FixtureFiles: files, FixtureBytes: size, DurationMS: time.Since(start).Milliseconds(),
		})
		res.Total += len(tr.Entries)
		logf("[%s] version=%s entries=%d flags=%d args=%d fixtures=%d files/%d bytes in %dms",
			id, tr.Tool.Version, len(tr.Entries), flags, args, files, size, time.Since(start).Milliseconds())
	}
	if len(results) == 0 && len(opts.Adapters) > 0 {
		return res, errors.New("no adapters selected")
	}

	prepared, err := spellbook.PrepareResults(results)
	if err != nil {
		return res, err
	}
	digest, err := spellbook.CanonicalDigest(prepared)
	if err != nil {
		return res, err
	}
	res.Digest = digest

	outDir := filepath.Join(root, "spellbookdata")
	dbPath := filepath.Join(outDir, "spellbook.db")
	gzPath := filepath.Join(outDir, "spellbook.db.gz")

	if opts.Check {
		if err := verifyExisting(ctx, root, digest); err != nil {
			return res, err
		}
		logf("[check] snapshot matches fixtures: %s", digest)
		return res, nil
	}

	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return res, fmt.Errorf("create spellbookdata directory: %w", err)
	}
	built, err := spellbook.BuildDB(ctx, dbPath, prepared)
	if err != nil {
		return res, err
	}
	if built != digest {
		return res, fmt.Errorf("internal error: build digest %s differs from canonical digest %s", built, digest)
	}
	dbInfo, err := os.Stat(dbPath)
	if err != nil {
		return res, err
	}
	res.DBBytes = dbInfo.Size()
	gzInfo, err := gzipFile(dbPath, gzPath)
	if err != nil {
		return res, err
	}
	res.GzipBytes = gzInfo
	res.OutputPath = gzPath
	logf("[build] %d entries across %d tools, db=%d bytes, gzip=%d bytes, digest=%s", res.Total, len(prepared), res.DBBytes, res.GzipBytes, digest)
	return res, nil
}

// verifyExisting checks that the committed embedded snapshot matches the
// digest computed from fixtures.
func verifyExisting(ctx context.Context, root, digest string) error {
	outDir := filepath.Join(root, "spellbookdata")
	gzPath := filepath.Join(outDir, "spellbook.db.gz")
	dbPath := filepath.Join(outDir, "spellbook.db")
	if _, err := os.Stat(gzPath); err != nil {
		return fmt.Errorf("embedded snapshot %s is missing: %w", gzPath, err)
	}
	tmpDir, err := os.MkdirTemp("", "spell-check-*")
	if err != nil {
		return fmt.Errorf("create temp directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	checkPath := dbPath
	if _, err := os.Stat(checkPath); err != nil {
		// Prefer the committed gzip snapshot over a possibly stale local db.
		extracted := filepath.Join(tmpDir, "spellbook.db")
		if err := gunzipFile(gzPath, extracted); err != nil {
			return err
		}
		checkPath = extracted
	} else {
		extracted := filepath.Join(tmpDir, "spellbook.db")
		if err := gunzipFile(gzPath, extracted); err != nil {
			return err
		}
		checkPath = extracted
	}
	store, err := spellbook.Open(ctx, checkPath)
	if err != nil {
		return err
	}
	defer store.Close()
	existing, err := store.MetaValue(ctx, "logical_digest")
	if err != nil {
		return err
	}
	if existing != digest {
		return fmt.Errorf("spellbook snapshot is stale: embedded digest %s, fixtures digest %s; run go run ./tools/spellgen", existing, digest)
	}
	gen, err := store.MetaValue(ctx, "generator_version")
	if err != nil {
		return err
	}
	if gen != spellbook.GeneratorVersion {
		return fmt.Errorf("spellbook snapshot was built by generator %s, current is %s; regenerate", gen, spellbook.GeneratorVersion)
	}
	return nil
}

// HashDir returns a deterministic SHA-256 digest of all files under dir,
// along with the file count and total bytes. Paths are sorted and hashed with
// their slash-normalized relative names so the digest is stable across
// operating systems. A missing directory hashes as empty.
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
		info, err := os.Stat(p)
		if err != nil {
			return "", 0, 0, err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", filepath.ToSlash(rel), info.Size())
		f, err := os.Open(p)
		if err != nil {
			return "", 0, 0, err
		}
		if _, err := io.Copy(h, f); err != nil {
			f.Close()
			return "", 0, 0, err
		}
		f.Close()
		h.Write([]byte{0})
		files++
		total += info.Size()
	}
	return hex.EncodeToString(h.Sum(nil)), files, total, nil
}

func gzipFile(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, fmt.Errorf("open database for compression: %w", err)
	}
	defer in.Close()
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return 0, err
	}
	if _, err := io.Copy(zw, in); err != nil {
		zw.Close()
		return 0, fmt.Errorf("compress database: %w", err)
	}
	if err := zw.Close(); err != nil {
		return 0, fmt.Errorf("finish compression: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".spellbook-*.gz")
	if err != nil {
		return 0, fmt.Errorf("create temp snapshot: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return 0, fmt.Errorf("write temp snapshot: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return 0, err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		if removeErr := os.Remove(dst); removeErr == nil || errors.Is(removeErr, os.ErrNotExist) {
			if renameErr := os.Rename(tmpPath, dst); renameErr == nil {
				return int64(buf.Len()), nil
			}
		}
		os.Remove(tmpPath)
		return 0, fmt.Errorf("install snapshot: %w", err)
	}
	return int64(buf.Len()), nil
}

func gunzipFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open snapshot: %w", err)
	}
	defer in.Close()
	zr, err := gzip.NewReader(in)
	if err != nil {
		return fmt.Errorf("read snapshot: %w", err)
	}
	defer zr.Close()
	out, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("create extracted snapshot: %w", err)
	}
	if _, err := io.Copy(out, zr); err != nil {
		out.Close()
		return fmt.Errorf("extract snapshot: %w", err)
	}
	if err := out.Close(); err != nil {
		return err
	}
	return nil
}
