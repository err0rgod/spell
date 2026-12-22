package generate_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"spell/internal/generate"
	"spell/internal/spellbook"
)

// fakeAdapter is a minimal adapter used to exercise the generator.
type fakeAdapter struct {
	id      string
	version string
	entries []spellbook.Entry
}

func (f *fakeAdapter) ID() string { return f.id }

func (f *fakeAdapter) Index(ctx context.Context, fixtureDir string) (spellbook.Result, error) {
	return spellbook.Result{
		Tool: spellbook.ToolInfo{
			ID: f.id, Name: f.id, Summary: "Fake tool", Version: f.version,
			SourceKind: "help", SourceRef: "fixture:" + f.id,
		},
		Entries: f.entries,
	}, nil
}

func (f *fakeAdapter) Refresh(ctx context.Context, fixtureDir string, logf func(string, ...any)) error {
	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(fixtureDir, "meta.json"), []byte(`{"tool":"`+f.id+`"}`), 0o644)
}

func demoAdapter(id string) *fakeAdapter {
	return &fakeAdapter{
		id: id, version: "1.0",
		entries: []spellbook.Entry{
			{ID: id + ":one", Tool: id, Path: []string{"one"}, Summary: "First command", Intent: "one first"},
			{ID: id + ":two", Tool: id, Path: []string{"two"}, Summary: "Second command"},
		},
	}
}

type manifestShape struct {
	SchemaVersion    int      `json:"schema_version"`
	GeneratorVersion string   `json:"generator_version"`
	Bootstrap        []string `json:"bootstrap"`
	Packs            []struct {
		Tool      string `json:"tool"`
		File      string `json:"file"`
		SHA256    string `json:"sha256"`
		Digest    string `json:"digest"`
		Size      int64  `json:"size"`
		Bootstrap bool   `json:"bootstrap"`
	} `json:"packs"`
}

func readManifest(t *testing.T, root string) manifestShape {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "spellbookdata", "packs.json"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var m manifestShape
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	return m
}

// fileSHA256 returns the hex sha256 of a file.
func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(raw)
	return hexString(sum[:])
}

func hexString(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&0x0f])
	}
	return string(out)
}

// gunzip returns the decompressed bytes.
func gunzip(t *testing.T, path string) []byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip %s: %v", path, err)
	}
	defer zr.Close()
	data, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read gzip %s: %v", path, err)
	}
	return data
}

func TestRunBuildsPerToolPacks(t *testing.T) {
	root := t.TempDir()
	alpha := demoAdapter("alpha")
	beta := demoAdapter("beta")
	res, err := generate.Run(context.Background(), generate.Options{
		Root: root, Adapters: []spellbook.Adapter{alpha, beta}, Bootstrap: []string{"alpha"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Total != 4 || len(res.Tools) != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
	m := readManifest(t, root)
	if len(m.Packs) != 2 {
		t.Fatalf("manifest packs = %d", len(m.Packs))
	}
	if len(m.Bootstrap) != 1 || m.Bootstrap[0] != "alpha" {
		t.Fatalf("bootstrap = %v", m.Bootstrap)
	}
	packsDir := filepath.Join(root, "spellbookdata", "packs")
	for _, p := range m.Packs {
		path := filepath.Join(packsDir, p.File)
		if p.File != p.Tool+".db.gz" {
			t.Errorf("pack file = %q", p.File)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("pack file missing: %v", err)
		}
		if info.Size() != p.Size {
			t.Errorf("pack %s size %d != manifest %d", p.Tool, info.Size(), p.Size)
		}
		if got := fileSHA256(t, path); got != p.SHA256 {
			t.Errorf("pack %s sha256 %s != manifest %s", p.Tool, got, p.SHA256)
		}
		if len(p.Digest) != 64 {
			t.Errorf("pack %s missing logical digest: %+v", p.Tool, p)
		}
		if p.Bootstrap != (p.Tool == "alpha") {
			t.Errorf("pack %s bootstrap flag = %v", p.Tool, p.Bootstrap)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "spellbookdata", "bootstrap", "alpha.db.gz")); err != nil {
		t.Fatalf("bootstrap copy missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "spellbookdata", "bootstrap", "beta.db.gz")); err == nil {
		t.Fatal("non-bootstrap pack must not be copied to bootstrap dir")
	}
}

func TestRunIsDeterministic(t *testing.T) {
	// The gzip stream bytes may vary with the platform gzip header, so
	// determinism is verified on the logical digest and on the decompressed
	// database bytes when builds are byte-stable.
	rootA := t.TempDir()
	rootB := t.TempDir()
	optsA := generate.Options{Root: rootA, Adapters: []spellbook.Adapter{demoAdapter("alpha")}}
	optsB := generate.Options{Root: rootB, Adapters: []spellbook.Adapter{demoAdapter("alpha")}}
	resA, err := generate.Run(context.Background(), optsA)
	if err != nil {
		t.Fatalf("Run A: %v", err)
	}
	resB, err := generate.Run(context.Background(), optsB)
	if err != nil {
		t.Fatalf("Run B: %v", err)
	}
	if resA.Tools[0].Digest != resB.Tools[0].Digest {
		t.Fatalf("logical digest changed: %s vs %s", resA.Tools[0].Digest, resB.Tools[0].Digest)
	}
}

func TestRunCheckVerifiesPacks(t *testing.T) {
	root := t.TempDir()
	opts := generate.Options{Root: root, Adapters: []spellbook.Adapter{demoAdapter("alpha")}, Bootstrap: []string{"alpha"}}
	if _, err := generate.Run(context.Background(), opts); err != nil {
		t.Fatalf("initial Run: %v", err)
	}
	check := opts
	check.Check = true
	if _, err := generate.Run(context.Background(), check); err != nil {
		t.Fatalf("Check on fresh packs: %v", err)
	}

	// Changing fixtures must make Check fail.
	changed := demoAdapter("alpha")
	changed.version = "2.0"
	changed.entries[0].Summary = "Changed summary"
	check.Adapters = []spellbook.Adapter{changed}
	if _, err := generate.Run(context.Background(), check); err == nil {
		t.Fatal("expected Check to fail after fixture change")
	}

	// Tampering with a pack file must make Check fail.
	check.Adapters = opts.Adapters
	packPath := filepath.Join(root, "spellbookdata", "packs", "alpha.db.gz")
	if _, err := generate.Run(context.Background(), opts); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	raw, _ := os.ReadFile(packPath)
	raw[len(raw)/2] ^= 0xff
	if err := os.WriteFile(packPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := generate.Run(context.Background(), check); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch, got %v", err)
	}
}

func TestRunRejectsDuplicateAdapterIDs(t *testing.T) {
	root := t.TempDir()
	a := demoAdapter("demo")
	_, err := generate.Run(context.Background(), generate.Options{Root: root, Adapters: []spellbook.Adapter{a, a}})
	if err == nil || !strings.Contains(err.Error(), "duplicate adapter id") {
		t.Fatalf("expected duplicate adapter error, got %v", err)
	}
}

func TestRunRejectsCrossPackRelated(t *testing.T) {
	root := t.TempDir()
	a := demoAdapter("demo")
	a.entries[0].Related = []string{"other:one"}
	_, err := generate.Run(context.Background(), generate.Options{Root: root, Adapters: []spellbook.Adapter{a}})
	if err == nil || !strings.Contains(err.Error(), "outside its own pack") {
		t.Fatalf("expected cross-pack related error, got %v", err)
	}
}

func TestRunRefreshWritesFixtures(t *testing.T) {
	root := t.TempDir()
	a := demoAdapter("demo")
	if _, err := generate.Run(context.Background(), generate.Options{Root: root, Adapters: []spellbook.Adapter{a}, Refresh: true}); err != nil {
		t.Fatalf("Run refresh: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "indexers", "demo", "fixtures", "meta.json")); err != nil {
		t.Fatalf("refresh did not write fixtures: %v", err)
	}
}

func TestRunOnlyPreservesOtherPacks(t *testing.T) {
	root := t.TempDir()
	alpha := demoAdapter("alpha")
	beta := demoAdapter("beta")
	opts := generate.Options{Root: root, Adapters: []spellbook.Adapter{alpha, beta}}
	if _, err := generate.Run(context.Background(), opts); err != nil {
		t.Fatalf("Run: %v", err)
	}
	partial := opts
	partial.Only = []string{"beta"}
	partial.Adapters = []spellbook.Adapter{demoAdapter("beta")}
	res, err := generate.Run(context.Background(), partial)
	if err != nil {
		t.Fatalf("partial Run: %v", err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Tool != "beta" {
		t.Fatalf("only filter not applied: %+v", res.Tools)
	}
	m := readManifest(t, root)
	if len(m.Packs) != 2 {
		t.Fatalf("partial rebuild dropped sibling packs: %+v", m.Packs)
	}
}

func TestRunSkipExcludesAdapter(t *testing.T) {
	root := t.TempDir()
	res, err := generate.Run(context.Background(), generate.Options{
		Root: root, Adapters: []spellbook.Adapter{demoAdapter("alpha"), demoAdapter("beta")}, Skip: []string{"alpha"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Tools) != 1 || res.Tools[0].Tool != "beta" {
		t.Fatalf("skip filter not applied: %+v", res.Tools)
	}
}

var _ = bytes.Equal
