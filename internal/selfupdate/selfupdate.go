// Package selfupdate downloads, verifies, extracts, and replaces the Spell
// executable from a GitHub-style release asset source.
package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// maxSumsBytes bounds the SHA256SUMS.txt download.
	maxSumsBytes = 1 << 20
	// maxArchiveBytes bounds a release archive download.
	maxArchiveBytes = 64 << 20
	// maxBinaryBytes bounds the decompressed Spell executable.
	maxBinaryBytes = 128 << 20

	sumsTimeout     = 30 * time.Second
	downloadTimeout = 5 * time.Minute
)

// ErrLocalSource reports that a local pack source cannot provide the binary
// release assets needed for a self-update.
var ErrLocalSource = errors.New("self-update requires an HTTP release source, not a local directory")

// Plan describes one verified release asset to download.
type Plan struct {
	// Target is the normalized release tag, for example v1.8.2.
	Target string
	// ReleaseBase is the base URL for this release's assets.
	ReleaseBase string
	// AssetName is the archive file name for the current platform.
	AssetName string
	// AssetURL is the full download URL for AssetName.
	AssetURL string
	// Checksum is the lowercase hex SHA-256 from SHA256SUMS.txt.
	Checksum string
}

// IsHTTP reports whether source is an HTTP or HTTPS URL.
func IsHTTP(source string) bool {
	source = strings.ToLower(strings.TrimSpace(source))
	return strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://")
}

// NormalizeTag trims a release tag and returns its canonical v-prefixed form.
// Numeric tags such as 1.8.2 gain the v prefix. The version core must be
// dot-separated numeric components with at least a major component, optionally
// followed by a -prerelease and/or +build suffix of ASCII letters, digits,
// dots, hyphens, and underscores. latest is rejected because a concrete
// version is needed for comparisons and asset names.
func NormalizeTag(tag string) (string, error) {
	t := strings.TrimSpace(tag)
	if t == "" {
		return "", errors.New("release tag is empty")
	}
	if len(t) > 128 {
		return "", fmt.Errorf("release tag %q is too long", tag)
	}
	if t[0] == 'V' {
		t = "v" + t[1:]
	} else if t[0] >= '0' && t[0] <= '9' {
		t = "v" + t
	}
	if t == "latest" || t == "vlatest" {
		return "", errors.New("release tag must be an explicit version, for example v1.8.0")
	}
	if len(t) < 2 || t[0] != 'v' {
		return "", fmt.Errorf("invalid release tag %q", tag)
	}
	body := t[1:]
	if strings.Count(body, "+") > 1 {
		return "", fmt.Errorf("invalid release tag %q", tag)
	}
	coreAndPre := body
	if i := strings.IndexByte(coreAndPre, '+'); i >= 0 {
		build := coreAndPre[i+1:]
		if !validTagSuffix(build) {
			return "", fmt.Errorf("invalid release tag %q", tag)
		}
		coreAndPre = coreAndPre[:i]
	}
	if i := strings.IndexByte(coreAndPre, '-'); i >= 0 {
		pre := coreAndPre[i+1:]
		if !validTagSuffix(pre) {
			return "", fmt.Errorf("invalid release tag %q", tag)
		}
		coreAndPre = coreAndPre[:i]
	}
	if coreAndPre == "" {
		return "", fmt.Errorf("invalid release tag %q", tag)
	}
	for _, part := range strings.Split(coreAndPre, ".") {
		if part == "" {
			return "", fmt.Errorf("invalid release tag %q", tag)
		}
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				return "", fmt.Errorf("invalid release tag %q", tag)
			}
		}
	}
	return t, nil
}

func validTagSuffix(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r == '.', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// CompareVersions compares two release tags or versions and returns -1, 0,
// or 1 when a is older than, equal to, or newer than b. Numeric major,
// minor, and patch components compare in order; a prerelease suffix sorts
// before the corresponding final release.
func CompareVersions(a, b string) int {
	av := parseVersion(a)
	bv := parseVersion(b)
	n := len(av.nums)
	if len(bv.nums) > n {
		n = len(bv.nums)
	}
	for i := 0; i < n; i++ {
		x, y := 0, 0
		if i < len(av.nums) {
			x = av.nums[i]
		}
		if i < len(bv.nums) {
			y = bv.nums[i]
		}
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
	}
	if av.pre == bv.pre {
		return 0
	}
	if av.pre == "" {
		return 1
	}
	if bv.pre == "" {
		return -1
	}
	if av.pre < bv.pre {
		return -1
	}
	return 1
}

type parsedVersion struct {
	nums []int
	pre  string
}

func parseVersion(v string) parsedVersion {
	t := strings.TrimSpace(v)
	if strings.HasPrefix(t, "v") || strings.HasPrefix(t, "V") {
		t = t[1:]
	}
	if i := strings.IndexByte(t, '+'); i >= 0 {
		t = t[:i]
	}
	var pre string
	if i := strings.IndexByte(t, '-'); i >= 0 {
		pre = t[i+1:]
		t = t[:i]
	}
	var nums []int
	for _, part := range strings.Split(t, ".") {
		n, _ := strconv.Atoi(part)
		nums = append(nums, n)
	}
	return parsedVersion{nums: nums, pre: pre}
}

// AssetName returns the release archive name for tag on goos/goarch.
func AssetName(tag, goos, goarch string) (string, error) {
	normalized, err := NormalizeTag(tag)
	if err != nil {
		return "", err
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if goos == "windows" {
		return fmt.Sprintf("spell_%s_windows_%s.zip", normalized, goarch), nil
	}
	return fmt.Sprintf("spell_%s_%s_%s.tar.gz", normalized, goos, goarch), nil
}

// Resolve finds the release archive and checksum for goos/goarch. When target
// is empty, it reads SHA256SUMS.txt at source and resolves the version from
// the matching archive name. An explicit target rewrites GitHub-style latest
// or tagged release URLs to that tag and verifies the archive is listed.
func Resolve(ctx context.Context, source, target, goos, goarch string, hc *http.Client) (Plan, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return Plan{}, errors.New("release source is empty")
	}
	if !IsHTTP(source) {
		return Plan{}, ErrLocalSource
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if hc == nil {
		hc = &http.Client{}
	}
	if strings.TrimSpace(target) != "" {
		tag, err := NormalizeTag(target)
		if err != nil {
			return Plan{}, err
		}
		base := releaseBaseForTag(source, tag)
		entries, err := fetchSums(ctx, base, hc)
		if err != nil {
			return Plan{}, err
		}
		asset, err := AssetName(tag, goos, goarch)
		if err != nil {
			return Plan{}, err
		}
		checksum, ok := entries[asset]
		if !ok {
			return Plan{}, fmt.Errorf("release %s does not list %s in SHA256SUMS.txt", base, asset)
		}
		return Plan{
			Target:      tag,
			ReleaseBase: base,
			AssetName:   asset,
			AssetURL:    strings.TrimRight(base, "/") + "/" + asset,
			Checksum:    checksum,
		}, nil
	}
	base := strings.TrimRight(source, "/")
	entries, err := fetchSums(ctx, base, hc)
	if err != nil {
		return Plan{}, err
	}
	asset, tag, err := findPlatformAsset(entries, goos, goarch)
	if err != nil {
		return Plan{}, err
	}
	return Plan{
		Target:      tag,
		ReleaseBase: base,
		AssetName:   asset,
		AssetURL:    base + "/" + asset,
		Checksum:    entries[asset],
	}, nil
}

// releaseBaseForTag rewrites common release source URLs to the directory for
// tag. A source that does not contain a GitHub-style latest or tagged release
// path is returned unchanged so custom mirrors can serve the requested asset
// directly under their base URL.
func releaseBaseForTag(source, tag string) string {
	base := strings.TrimRight(strings.TrimSpace(source), "/")
	if strings.HasSuffix(base, "/releases/latest/download") {
		return strings.TrimSuffix(base, "/releases/latest/download") + "/releases/download/" + url.PathEscape(tag)
	}
	if i := strings.Index(base, "/releases/download/"); i >= 0 {
		prefix := base[:i] + "/releases/download/"
		rest := base[i+len("/releases/download/"):]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			return prefix + url.PathEscape(tag) + rest[slash:]
		}
		return prefix + url.PathEscape(tag)
	}
	if strings.HasSuffix(base, "/latest/download") {
		return strings.TrimSuffix(base, "/latest/download") + "/download/" + url.PathEscape(tag)
	}
	return base
}

func fetchSums(ctx context.Context, base string, hc *http.Client) (map[string]string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, sumsTimeout)
	defer cancel()
	u := strings.TrimRight(base, "/") + "/SHA256SUMS.txt"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("build checksum URL %q: %w", u, err)
	}
	req.Header.Set("Accept", "text/plain")
	req.Header.Set("User-Agent", "spell-update/1")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch checksums: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch checksums: HTTP %d from %s", resp.StatusCode, u)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSumsBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read checksums: %w", err)
	}
	if len(raw) > maxSumsBytes {
		return nil, fmt.Errorf("checksums exceed %d bytes", maxSumsBytes)
	}
	return parseSums(raw)
}

func parseSums(raw []byte) (map[string]string, error) {
	entries := make(map[string]string)
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return nil, fmt.Errorf("malformed SHA256SUMS.txt line %q", line)
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 {
			return nil, fmt.Errorf("malformed SHA-256 digest %q", fields[0])
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return nil, fmt.Errorf("malformed SHA-256 digest %q", fields[0])
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == "" || strings.ContainsAny(name, `/\`) {
			return nil, fmt.Errorf("invalid asset name %q in SHA256SUMS.txt", fields[1])
		}
		if old, dup := entries[name]; dup && old != sum {
			return nil, fmt.Errorf("conflicting checksums for %s", name)
		}
		entries[name] = sum
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read SHA256SUMS.txt: %w", err)
	}
	if len(entries) == 0 {
		return nil, errors.New("SHA256SUMS.txt lists no assets")
	}
	return entries, nil
}

func findPlatformAsset(entries map[string]string, goos, goarch string) (string, string, error) {
	suffix := "_" + goos + "_" + goarch + ".tar.gz"
	if goos == "windows" {
		suffix = "_" + goos + "_" + goarch + ".zip"
	}
	var asset, tag string
	for name := range entries {
		if !strings.HasPrefix(name, "spell_") || !strings.HasSuffix(name, suffix) {
			continue
		}
		candidateTag := strings.TrimSuffix(strings.TrimPrefix(name, "spell_"), suffix)
		if _, err := NormalizeTag(candidateTag); err != nil {
			continue
		}
		if asset != "" {
			return "", "", fmt.Errorf("SHA256SUMS.txt lists multiple %s/%s archives", goos, goarch)
		}
		asset = name
		tag = candidateTag
	}
	if asset == "" {
		return "", "", fmt.Errorf("SHA256SUMS.txt has no %s/%s release archive", goos, goarch)
	}
	return asset, tag, nil
}

// Download fetches the planned archive, enforces the size limit, and verifies
// its SHA-256 checksum before returning the compressed bytes.
func Download(ctx context.Context, plan Plan, hc *http.Client) ([]byte, error) {
	if strings.TrimSpace(plan.AssetURL) == "" {
		return nil, errors.New("release asset URL is empty")
	}
	if len(plan.Checksum) != 64 {
		return nil, errors.New("release checksum is invalid")
	}
	if hc == nil {
		hc = &http.Client{}
	}
	reqCtx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, plan.AssetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build download URL %q: %w", plan.AssetURL, err)
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("User-Agent", "spell-update/1")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download release asset: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download release asset: HTTP %d from %s", resp.StatusCode, plan.AssetURL)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxArchiveBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read release asset: %w", err)
	}
	if len(data) > maxArchiveBytes {
		return nil, fmt.Errorf("release archive exceeds %d bytes", maxArchiveBytes)
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if !strings.EqualFold(got, plan.Checksum) {
		return nil, fmt.Errorf("checksum mismatch for %s (expected %s, got %s)", plan.AssetName, plan.Checksum, got)
	}
	return data, nil
}

// Extract returns the spell executable bytes from a tar.gz (Unix) or zip
// (Windows) release archive.
func Extract(archive []byte, goos string) ([]byte, error) {
	if len(archive) == 0 {
		return nil, errors.New("release archive is empty")
	}
	if goos == "windows" {
		return extractZip(archive, "spell.exe")
	}
	return extractTarGz(archive, "spell")
}

func extractZip(archive []byte, want string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("open zip archive: %w", err)
	}
	var out []byte
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := strings.ReplaceAll(f.Name, `\`, "/")
		if path.Base(name) != want {
			continue
		}
		if out != nil {
			return nil, fmt.Errorf("release archive contains multiple %s files", want)
		}
		if f.UncompressedSize64 > maxBinaryBytes {
			return nil, fmt.Errorf("%s exceeds %d bytes", want, maxBinaryBytes)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("open %s in archive: %w", want, err)
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxBinaryBytes+1))
		_ = rc.Close()
		if err != nil {
			return nil, fmt.Errorf("read %s from archive: %w", want, err)
		}
		if len(data) > maxBinaryBytes {
			return nil, fmt.Errorf("%s exceeds %d bytes", want, maxBinaryBytes)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("%s in archive is empty", want)
		}
		out = data
	}
	if out == nil {
		return nil, fmt.Errorf("release archive does not contain %s", want)
	}
	return out, nil
}

func extractTarGz(archive []byte, want string) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("open gzip archive: %w", err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	var out []byte
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		if path.Base(hdr.Name) != want {
			continue
		}
		if out != nil {
			return nil, fmt.Errorf("release archive contains multiple %s files", want)
		}
		if hdr.Size < 0 || hdr.Size > maxBinaryBytes {
			return nil, fmt.Errorf("%s exceeds %d bytes", want, maxBinaryBytes)
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxBinaryBytes+1))
		if err != nil {
			return nil, fmt.Errorf("read %s from archive: %w", want, err)
		}
		if len(data) > maxBinaryBytes {
			return nil, fmt.Errorf("%s exceeds %d bytes", want, maxBinaryBytes)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("%s in archive is empty", want)
		}
		out = data
	}
	if out == nil {
		return nil, fmt.Errorf("release archive does not contain %s", want)
	}
	return out, nil
}

// Replace atomically replaces executablePath with binary. On Unix the new
// file is renamed over the old one. On Windows the running executable is
// renamed to a .old backup first; that backup is removed on the next update
// after the old process exits.
func Replace(executablePath string, binary []byte, goos string) error {
	if len(binary) == 0 {
		return errors.New("replacement executable is empty")
	}
	executablePath = strings.TrimSpace(executablePath)
	if executablePath == "" {
		return errors.New("executable path is empty")
	}
	if resolved, err := filepath.EvalSymlinks(executablePath); err == nil {
		executablePath = resolved
	}
	info, err := os.Stat(executablePath)
	if err != nil {
		return fmt.Errorf("stat executable %s: %w", executablePath, err)
	}
	dir := filepath.Dir(executablePath)
	tmp, err := os.CreateTemp(dir, ".spell-update-*")
	if err != nil {
		return fmt.Errorf("create replacement in %s (permission denied? rerun the installer with appropriate privileges): %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if goos != "windows" {
		mode := info.Mode().Perm()
		if mode == 0 {
			mode = 0o755
		}
		if err := tmp.Chmod(mode); err != nil {
			_ = tmp.Close()
			return fmt.Errorf("chmod replacement: %w", err)
		}
	}
	if _, err := tmp.Write(binary); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write replacement: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync replacement: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close replacement: %w", err)
	}
	if goos == "windows" {
		if err := replaceWindows(executablePath, tmpPath); err != nil {
			return err
		}
		cleanup = false
		return nil
	}
	if err := os.Rename(tmpPath, executablePath); err != nil {
		return fmt.Errorf("replace %s: %w", executablePath, err)
	}
	cleanup = false
	return nil
}

// cleanWindowsBackups best-effort removes stale backups left by Windows
// replacements whose old process had not exited yet. Removal failures are
// ignored because a still-running process may hold the file open.
func cleanWindowsBackups(target string) {
	_ = os.Remove(target + ".old")
	dir := filepath.Dir(target)
	prefix := filepath.Base(target) + ".old."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

func replaceWindows(target, tmpPath string) error {
	cleanWindowsBackups(target)
	backup := target + ".old"
	if err := os.Rename(target, backup); err != nil {
		// A previous old backup may still be locked by another process.
		backup = fmt.Sprintf("%s.old.%d", target, os.Getpid())
		_ = os.Remove(backup)
		if err2 := os.Rename(target, backup); err2 != nil {
			return fmt.Errorf("move current executable aside: %w (fallback rename to %s: %v)", err, backup, err2)
		}
	}
	if err := os.Rename(tmpPath, target); err != nil {
		if rollbackErr := os.Rename(backup, target); rollbackErr != nil {
			return fmt.Errorf("install replacement executable: %w (restore %s: %v)", err, backup, rollbackErr)
		}
		return fmt.Errorf("install replacement executable: %w", err)
	}
	// Cleanup may fail while the old process is still running; the next
	// update removes stale backups before replacing the executable again.
	cleanWindowsBackups(target)
	return nil
}
