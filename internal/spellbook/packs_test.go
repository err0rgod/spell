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
	if _, _, err := spellbook.OpenSource(ctx, dir, nil); err == nil {
		t.Fatal("expected unsafe file name rejection while parsing the manifest")
	}

	// A colon, a leading dot, and a backslash are rejected too.
	for _, bad := range []string{"a:b.db.gz", ".hidden.db.gz", `sub\\file.db.gz`, "a b.db.gz", ""} {
		manifest := `{"schema_version":1,"generator_version":"1","packs":[{"tool":"git","file":"` + bad + `","sha256":"x","size":1}]}`
		if err := os.WriteFile(filepath.Join(dir, "packs.json"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := spellbook.OpenSource(ctx, dir, nil); err == nil {
			t.Errorf("manifest file name %q should be rejected", bad)
		}
	}
}

func TestValidateRejectsUnsafeToolIDsAndDuplicates(t *testing.T) {
	dir := t.TempDir()
	cases := []string{
		`{"schema_version":1,"packs":[{"tool":"../evil","file":"a.db.gz","sha256":"x"}]}`,
		`{"schema_version":1,"packs":[{"tool":"a/b","file":"a.db.gz","sha256":"x"}]}`,
		`{"schema_version":1,"packs":[{"tool":"UP","file":"a.db.gz","sha256":"x"}]}`,
		`{"schema_version":1,"packs":[{"tool":"git","file":"a.db.gz","sha256":""}]}`,
		`{"schema_version":1,"packs":[{"tool":"git","file":"a.db.gz","sha256":"x"},{"tool":"git","file":"b.db.gz","sha256":"y"}]}`,
		`{"schema_version":1,"bootstrap":["../bad"],"packs":[]}`,
		`{"schema_version":99,"packs":[]}`,
	}
	for i, raw := range cases {
		if err := os.WriteFile(filepath.Join(dir, "packs.json"), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := spellbook.OpenSource(context.Background(), dir, nil); err == nil {
			t.Errorf("case %d: expected manifest validation error for %s", i, raw)
		}
	}
}

func TestInstallPackRejectsUnsafeToolID(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SPELL_PACKS_DIR", filepath.Join(t.TempDir(), "packs"))
	for _, id := range []string{"../evil", "a/b", "a:b", "..", "UP", ""} {
		err := spellbook.InstallPack(ctx, spellbook.PackInfo{Tool: id, File: "x.db.gz", SHA256: "abc"}, []byte("data"))
		if err == nil {
			t.Errorf("InstallPack accepted unsafe tool id %q", id)
		}
	}
	for _, id := range []string{"../evil", "a/b", "a:b", "..", "UP", ""} {
		if _, err := spellbook.RemovePack(id); err == nil {
			t.Errorf("RemovePack accepted unsafe tool id %q", id)
		}
	}
}

func TestRemovePackToleratesCorruptMetadata(t *testing.T) {
	ctx := context.Background()
	packsDir := filepath.Join(t.TempDir(), "packs")
	t.Setenv("SPELL_PACKS_DIR", packsDir)
	// Install a valid pack first, then corrupt its metadata.
	src := writePackSource(t, "git")
	manifest, fetch, err := spellbook.OpenSource(ctx, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := manifest.FindPack("git")
	data, _ := fetch(info.File)
	if err := spellbook.InstallPack(ctx, info, data); err != nil {
		t.Fatal(err)
	}
	installed, err := spellbook.InstalledPacks()
	if err != nil || len(installed) != 1 {
		t.Fatalf("installed: %+v %v", installed, err)
	}
	dbFile := installed[0].FileName
	if err := os.WriteFile(filepath.Join(packsDir, "git.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A corrupt metadata file must not break listing (it is skipped).
	installed, err = spellbook.InstalledPacks()
	if err != nil || len(installed) != 0 {
		t.Fatalf("corrupt metadata should be skipped, got %+v %v", installed, err)
	}
	// RemovePack still cleans up metadata and the content-addressed database.
	removed, err := spellbook.RemovePack("git")
	if err != nil {
		t.Fatalf("RemovePack with corrupt metadata: %v", err)
	}
	if !removed {
		t.Log("removed=false (no files matched), checking cleanup anyway")
	}
	if _, err := os.Stat(filepath.Join(packsDir, "git.json")); err == nil {
		t.Fatal("corrupt metadata should be removed")
	}
	if _, err := os.Stat(filepath.Join(packsDir, dbFile)); err == nil {
		t.Fatal("database file should be removed with corrupt metadata")
	}
}

func TestInstalledPacksSkipsTamperedDatabase(t *testing.T) {
	ctx := context.Background()
	packsDir := filepath.Join(t.TempDir(), "packs")
	t.Setenv("SPELL_PACKS_DIR", packsDir)
	src := writePackSource(t, "git")
	manifest, fetch, err := spellbook.OpenSource(ctx, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := manifest.FindPack("git")
	data, _ := fetch(info.File)
	if err := spellbook.InstallPack(ctx, info, data); err != nil {
		t.Fatal(err)
	}
	installed, _ := spellbook.InstalledPacks()
	if len(installed) != 1 {
		t.Fatalf("installed: %+v", installed)
	}
	// Tamper with the installed database file.
	dbPath := filepath.Join(packsDir, installed[0].FileName)
	raw, _ := os.ReadFile(dbPath)
	raw[len(raw)/2] ^= 0xff
	if err := os.WriteFile(dbPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	packs, err := spellbook.InstalledPacks()
	if err != nil {
		t.Fatalf("InstalledPacks with tampered db: %v", err)
	}
	if len(packs) != 0 {
		t.Fatalf("tampered pack should be skipped, got %+v", packs)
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
