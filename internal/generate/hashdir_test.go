package generate_test

import (
	"os"
	"path/filepath"
	"testing"

	"spell/internal/generate"
)

func TestHashDirNormalizesLineEndings(t *testing.T) {
	lf := t.TempDir()
	crlf := t.TempDir()
	if err := os.WriteFile(filepath.Join(lf, "help.json"), []byte("line one\nline two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(lf, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lf, "sub", "meta.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(crlf, "help.json"), []byte("line one\r\nline two\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(crlf, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(crlf, "sub", "meta.json"), []byte("{}\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d1, f1, n1, err := generate.HashDir(lf)
	if err != nil {
		t.Fatalf("HashDir lf: %v", err)
	}
	d2, f2, n2, err := generate.HashDir(crlf)
	if err != nil {
		t.Fatalf("HashDir crlf: %v", err)
	}
	if d1 != d2 {
		t.Fatalf("digest differs across line endings: %s vs %s", d1, d2)
	}
	if f1 != 2 || f2 != 2 || n1 != n2 {
		t.Fatalf("counts differ: files %d/%d bytes %d/%d", f1, f2, n1, n2)
	}
}

func TestHashDirChangesWithContent(t *testing.T) {
	a := t.TempDir()
	b := t.TempDir()
	_ = os.WriteFile(filepath.Join(a, "x.txt"), []byte("one"), 0o644)
	_ = os.WriteFile(filepath.Join(b, "x.txt"), []byte("two"), 0o644)
	da, _, _, _ := generate.HashDir(a)
	db, _, _, _ := generate.HashDir(b)
	if da == db {
		t.Fatal("digest should change when content changes")
	}
}

func TestHashDirLeavesBinaryUntouched(t *testing.T) {
	// Binary data containing CRLF byte pairs (like a gzipped fixture) must
	// hash identically to itself and must not be normalized.
	a := t.TempDir()
	b := t.TempDir()
	bin := []byte{0x1f, 0x8b, 0x08, 0x00, '\r', '\n', 0x00, 0x01, '\r', '\n', 0xff}
	if err := os.WriteFile(filepath.Join(a, "models.json.gz"), bin, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b, "models.json.gz"), bin, 0o644); err != nil {
		t.Fatal(err)
	}
	da, _, na, err := generate.HashDir(a)
	if err != nil {
		t.Fatal(err)
	}
	db, _, nb, err := generate.HashDir(b)
	if err != nil {
		t.Fatal(err)
	}
	if da != db || na != nb || na != int64(len(bin)) {
		t.Fatalf("binary hash mismatch: %s/%d vs %s/%d", da, na, db, nb)
	}
}
