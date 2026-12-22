package spellbook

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
	"strings"

	"spell/spellbookdata"
)

// OpenEmbedded opens the spellbook bundled in the binary. If SPELL_SPELLBOOK
// points at a database file, that file is opened instead, which is useful for
// development and testing. The embedded snapshot is extracted once to the user
// cache directory and reused afterwards.
func OpenEmbedded(ctx context.Context) (*Store, error) {
	if override := strings.TrimSpace(os.Getenv("SPELL_SPELLBOOK")); override != "" {
		return Open(ctx, override)
	}
	path, err := ExtractEmbedded()
	if err != nil {
		return nil, err
	}
	return Open(ctx, path)
}

// ExtractEmbedded writes the embedded snapshot to the user cache directory if
// it is not already present and returns the database path. The cache file name
// includes a content hash so upgrading the binary never reuses stale data.
func ExtractEmbedded() (string, error) {
	data := spellbookdata.DBGz
	if len(data) == 0 {
		return "", errors.New("embedded spellbook is empty; run go run ./tools/spellgen to generate it")
	}
	sum := sha256.Sum256(data)
	name := "spellbook-" + hex.EncodeToString(sum[:8]) + ".db"
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "spell")
	target := filepath.Join(dir, name)
	if info, err := os.Stat(target); err == nil && info.Size() > 0 {
		return target, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create spellbook cache directory: %w", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("read embedded spellbook: %w", err)
	}
	defer zr.Close()
	tmp, err := os.CreateTemp(dir, ".spellbook-*.db")
	if err != nil {
		return "", fmt.Errorf("create spellbook cache file: %w", err)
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
		return "", fmt.Errorf("extract spellbook: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close spellbook cache file: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		// Another process may have installed the same snapshot concurrently.
		if info, statErr := os.Stat(target); statErr == nil && info.Size() > 0 {
			return target, nil
		}
		return "", fmt.Errorf("install spellbook cache: %w", err)
	}
	cleanup = false
	return target, nil
}
