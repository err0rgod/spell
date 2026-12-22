package spellbook_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"spell/internal/spellbook"
	"spell/internal/testbook"
)

// packFixture is one built pack as served by a local manifest.
type packFixture struct {
	Info spellbook.PackInfo
	Data []byte
}

// writePackSource writes a local manifest directory containing one pack per
// requested tool and returns the directory path.
func writePackSource(t *testing.T, tools ...string) string {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	var manifest spellbook.PackManifest
	manifest.SchemaVersion = spellbook.SchemaVersion
	all := testbook.Results()
	for _, id := range tools {
		var picked []spellbook.Result
		for _, r := range all {
			if r.Tool.ID == id {
				picked = append(picked, r)
			}
		}
		prepared, err := spellbook.PrepareResults(picked)
		if err != nil {
			t.Fatalf("PrepareResults(%s): %v", id, err)
		}
		dbPath := filepath.Join(t.TempDir(), id+".db")
		if _, err := spellbook.BuildDB(ctx, dbPath, prepared); err != nil {
			t.Fatalf("BuildDB(%s): %v", id, err)
		}
		raw, err := os.ReadFile(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		var gz bytes.Buffer
		zw := gzip.NewWriter(&gz)
		if _, err := zw.Write(raw); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(gz.Bytes())
		info := spellbook.PackInfo{
			Tool: id, Name: picked[0].Tool.Name, Version: picked[0].Tool.Version,
			Entries: len(prepared[0].Entries), File: id + ".db.gz",
			Size: int64(gz.Len()), SHA256: hex.EncodeToString(sum[:]),
		}
		manifest.Packs = append(manifest.Packs, info)
		if err := os.WriteFile(filepath.Join(dir, info.File), gz.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "packs.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestInstallOpenAndRemovePack(t *testing.T) {
	ctx := context.Background()
	packsDir := filepath.Join(t.TempDir(), "packs")
	t.Setenv("SPELL_PACKS_DIR", packsDir)

	src := writePackSource(t, "git", "awscli")
	manifest, fetch, err := spellbook.OpenSource(ctx, src, nil)
	if err != nil {
		t.Fatalf("OpenSource: %v", err)
	}
	if len(manifest.Packs) != 2 {
		t.Fatalf("manifest packs = %d", len(manifest.Packs))
	}
	gitInfo, ok := manifest.FindPack("git")
	if !ok {
		t.Fatal("git pack missing from manifest")
	}
	data, err := fetch(gitInfo.File)
	if err != nil {
		t.Fatalf("fetch git pack: %v", err)
	}
	if err := spellbook.InstallPack(ctx, gitInfo, data); err != nil {
		t.Fatalf("InstallPack: %v", err)
	}

	installed, err := spellbook.InstalledPacks()
	if err != nil || len(installed) != 1 || installed[0].Tool != "git" {
		t.Fatalf("InstalledPacks: %+v %v", installed, err)
	}
	paths, err := spellbook.InstalledPaths()
	if err != nil || len(paths) != 1 {
		t.Fatalf("InstalledPaths: %v %v", paths, err)
	}
	lib, err := spellbook.OpenLibrary(ctx, paths...)
	if err != nil {
		t.Fatalf("OpenLibrary: %v", err)
	}
	if _, err := lib.Entry(ctx, "git:commit"); err != nil {
		t.Fatalf("installed pack entry lookup: %v", err)
	}
	lib.Close()

	// Reinstalling the same pack is idempotent.
	if err := spellbook.InstallPack(ctx, gitInfo, data); err != nil {
		t.Fatalf("reinstall: %v", err)
	}

	removed, err := spellbook.RemovePack("git")
	if err != nil || !removed {
		t.Fatalf("RemovePack: %v %v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(packsDir, "git.db")); err == nil {
		t.Fatal("pack database should be removed")
	}
	removed, err = spellbook.RemovePack("git")
	if err != nil || removed {
		t.Fatalf("second RemovePack: %v %v", removed, err)
	}
}

func TestInstallPackVerifiesChecksumAndTool(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SPELL_PACKS_DIR", filepath.Join(t.TempDir(), "packs"))
	src := writePackSource(t, "git")
	manifest, fetch, err := spellbook.OpenSource(ctx, src, nil)
	if err != nil {
		t.Fatalf("OpenSource: %v", err)
	}
	gitInfo, _ := manifest.FindPack("git")
	data, err := fetch(gitInfo.File)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("checksum mismatch", func(t *testing.T) {
		tampered := append([]byte(nil), data...)
		tampered[len(tampered)/2] ^= 0xff
		if err := spellbook.InstallPack(ctx, gitInfo, tampered); err == nil {
			t.Fatal("expected checksum verification error")
		}
	})
	t.Run("size mismatch", func(t *testing.T) {
		bad := gitInfo
		bad.Size = gitInfo.Size + 10
		if err := spellbook.InstallPack(ctx, bad, data); err == nil {
			t.Fatal("expected size mismatch error")
		}
	})
	t.Run("advertised tool mismatch", func(t *testing.T) {
		bad := gitInfo
		bad.Tool = "awscli"
		if err := spellbook.InstallPack(ctx, bad, data); err == nil {
			t.Fatal("expected tool mismatch error")
		}
	})
	t.Run("invalid gzip", func(t *testing.T) {
		garbage := []byte("not a gzip stream")
		sum := sha256.Sum256(garbage)
		bad := gitInfo
		bad.Size = int64(len(garbage))
		bad.SHA256 = hex.EncodeToString(sum[:])
		if err := spellbook.InstallPack(ctx, bad, garbage); err == nil {
			t.Fatal("expected extract error for invalid gzip")
		}
	})
}

func TestOpenSourceRejectsUnsafeFileNames(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	manifest := `{"schema_version":1,"generator_version":"1","packs":[{"tool":"git","file":"../escape.db.gz","sha256":"x","size":1}]}`
	if err := os.WriteFile(filepath.Join(dir, "packs.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	m, fetch, err := spellbook.OpenSource(ctx, dir, nil)
	if err != nil {
		t.Fatalf("OpenSource: %v", err)
	}
	if len(m.Packs) != 1 {
		t.Fatalf("packs = %d", len(m.Packs))
	}
	if _, err := fetch(m.Packs[0].File); err == nil {
		t.Fatal("expected unsafe file name rejection")
	}
}

func TestOpenSourceRejectsSchemaMismatch(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "packs.json"), []byte(`{"schema_version":99,"packs":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := spellbook.OpenSource(context.Background(), dir, nil); err == nil {
		t.Fatal("expected schema mismatch error")
	}
}
