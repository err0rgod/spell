package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func tarGzArchive(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipArchive(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.8.2", "v1.8.1", 1},
		{"v1.8.1", "v1.8.2", -1},
		{"v1.8.10", "v1.8.2", 1},
		{"1.8.2", "v1.8.2", 0},
		{"v1.8.2-rc.1", "v1.8.2", -1},
		{"v1.8.2", "v1.8.1-beta", 1},
		{"v2.0.0", "v1.9.9", 1},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestNormalizeTag(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"v1", "v1"},
		{"1", "v1"},
		{"v1.8", "v1.8"},
		{"1.8", "v1.8"},
		{"v1.8.2", "v1.8.2"},
		{"1.8.2", "v1.8.2"},
		{" V1.8.2 ", "v1.8.2"},
		{"v1.8.2-rc.1", "v1.8.2-rc.1"},
		{"1.8.2-rc.1", "v1.8.2-rc.1"},
		{"v1.8.2+build.5", "v1.8.2+build.5"},
		{"v1.8.2-rc.1+build_5-x", "v1.8.2-rc.1+build_5-x"},
	} {
		got, err := NormalizeTag(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("NormalizeTag(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{
		"", "latest", "vlatest", "version", "v...", "v-", "v1..2",
		"v1.8.2 beta", "v1.8.2-", "v1.8.2+", "v1.8.2-a+b+c",
		"v1.8.2-rc/1", "bad/tag", "vv1.8.2", "v1.8.x", "v.1",
	} {
		if got, err := NormalizeTag(bad); err == nil {
			t.Errorf("NormalizeTag(%q) = %q, want error", bad, got)
		}
	}
}

func TestReleaseBaseForTag(t *testing.T) {
	cases := []struct{ source, tag, want string }{
		{
			"https://example.test/releases/latest/download",
			"v1.2.3",
			"https://example.test/releases/download/v1.2.3",
		},
		{
			"https://example.test/releases/download/v1.0.0",
			"v1.2.3",
			"https://example.test/releases/download/v1.2.3",
		},
		{
			"https://example.test/releases/download/v1.0.0/subdir/",
			"v1.2.3",
			"https://example.test/releases/download/v1.2.3/subdir",
		},
		{
			"https://example.test/spell/releases/latest/download/",
			"v1.2.3",
			"https://example.test/spell/releases/download/v1.2.3",
		},
		{
			"https://mirror.example.test/custom/base",
			"v1.2.3",
			"https://mirror.example.test/custom/base",
		},
		{
			"https://example.test/latest/download",
			"v1.2.3",
			"https://example.test/download/v1.2.3",
		},
	}
	for _, tc := range cases {
		if got := releaseBaseForTag(tc.source, tc.tag); got != tc.want {
			t.Errorf("releaseBaseForTag(%q, %q) = %q, want %q", tc.source, tc.tag, got, tc.want)
		}
	}
}

func TestParseSums(t *testing.T) {
	sumA := strings.Repeat("a", 64)
	sumB := strings.Repeat("b", 64)
	entries, err := parseSums([]byte(
		strings.ToUpper(sumA) + "  *spell_v1.0.0_linux_amd64.tar.gz\n" +
			sumA + "  spell_v1.0.0_linux_amd64.tar.gz\n" +
			sumB + "  spell_v1.0.0_windows_amd64.zip\n"))
	if err != nil {
		t.Fatalf("parseSums valid: %v", err)
	}
	if len(entries) != 2 ||
		entries["spell_v1.0.0_linux_amd64.tar.gz"] != sumA ||
		entries["spell_v1.0.0_windows_amd64.zip"] != sumB {
		t.Fatalf("parseSums entries = %+v", entries)
	}

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"too few fields", sumA + "\n", "malformed SHA256SUMS.txt line"},
		{"short digest", "abcd  spell_v1.0.0_linux_amd64.tar.gz\n", "malformed SHA-256 digest"},
		{"non-hex digest", strings.Repeat("z", 64) + "  spell_v1.0.0_linux_amd64.tar.gz\n", "malformed SHA-256 digest"},
		{"unsafe slash", sumA + "  ../evil.tar.gz\n", "invalid asset name"},
		{"unsafe backslash", sumA + `  dir\evil.tar.gz` + "\n", "invalid asset name"},
		{"unsafe empty", sumA + "  *\n", "invalid asset name"},
		{
			"conflicting checksums",
			sumA + "  spell_v1.0.0_linux_amd64.tar.gz\n" + sumB + "  spell_v1.0.0_linux_amd64.tar.gz\n",
			"conflicting checksums",
		},
		{"no assets", "\n\n", "lists no assets"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseSums([]byte(tc.raw)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("parseSums(%q) error = %v, want containing %q", tc.raw, err, tc.want)
			}
		})
	}
}

func TestFetchSumsRejectsOversized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("a"), maxSumsBytes+1))
	}))
	defer srv.Close()
	_, err := fetchSums(context.Background(), srv.URL, srv.Client())
	if err == nil || !strings.Contains(err.Error(), "exceed") {
		t.Fatalf("fetchSums oversized error = %v, want exceed", err)
	}
}

func TestResolveLatestAndExplicitTag(t *testing.T) {
	linuxBytes := []byte("linux binary")
	windowsBytes := []byte("windows binary")
	linuxAsset := "spell_v1.8.3_linux_amd64.tar.gz"
	windowsAsset := "spell_v1.8.3_windows_amd64.zip"
	sums := func() string {
		return sha256Hex(linuxBytes) + "  " + linuxAsset + "\n" +
			sha256Hex(windowsBytes) + "  " + windowsAsset + "\n"
	}()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest/download/SHA256SUMS.txt", "/releases/download/v1.8.3/SHA256SUMS.txt":
			_, _ = io.WriteString(w, sums)
		case "/releases/latest/download/" + linuxAsset, "/releases/download/v1.8.3/" + linuxAsset:
			_, _ = w.Write(linuxBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	latestSource := srv.URL + "/releases/latest/download"
	plan, err := Resolve(context.Background(), latestSource, "", "linux", "amd64", srv.Client())
	if err != nil {
		t.Fatalf("Resolve latest: %v", err)
	}
	if plan.Target != "v1.8.3" || plan.AssetName != linuxAsset || plan.Checksum != sha256Hex(linuxBytes) {
		t.Fatalf("latest plan = %+v", plan)
	}
	if plan.AssetURL != latestSource+"/"+linuxAsset {
		t.Fatalf("latest asset URL = %q", plan.AssetURL)
	}

	explicit, err := Resolve(context.Background(), latestSource, "1.8.3", "linux", "amd64", srv.Client())
	if err != nil {
		t.Fatalf("Resolve explicit: %v", err)
	}
	if explicit.Target != "v1.8.3" || explicit.AssetURL != srv.URL+"/releases/download/v1.8.3/"+linuxAsset {
		t.Fatalf("explicit plan = %+v", explicit)
	}

	winPlan, err := Resolve(context.Background(), latestSource, "v1.8.3", "windows", "amd64", srv.Client())
	if err != nil {
		t.Fatalf("Resolve windows: %v", err)
	}
	if winPlan.AssetName != windowsAsset || winPlan.Checksum != sha256Hex(windowsBytes) {
		t.Fatalf("windows plan = %+v", winPlan)
	}
}

func TestResolveErrors(t *testing.T) {
	if _, err := Resolve(context.Background(), `C:\local\packs`, "", "linux", "amd64", nil); !errors.Is(err, ErrLocalSource) {
		t.Fatalf("local source error = %v, want ErrLocalSource", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	if _, err := Resolve(context.Background(), srv.URL+"/releases/latest/download", "", "linux", "amd64", srv.Client()); err == nil {
		t.Fatal("expected HTTP error for missing SHA256SUMS.txt")
	}
	// A checksum line missing the requested platform archive must fail.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "SHA256SUMS.txt") {
			_, _ = io.WriteString(w, strings.Repeat("0", 64)+"  spell_v1.8.3_linux_arm64.tar.gz\n")
			return
		}
		http.NotFound(w, r)
	}))
	defer srv2.Close()
	if _, err := Resolve(context.Background(), srv2.URL+"/releases/latest/download", "", "linux", "amd64", srv2.Client()); err == nil {
		t.Fatal("expected error for missing linux/amd64 asset")
	}
}

func TestDownloadVerifyAndExtract(t *testing.T) {
	binary := []byte("new spell executable")
	archive := tarGzArchive(t, "spell", binary)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "SHA256SUMS.txt") {
			_, _ = io.WriteString(w, sha256Hex(archive)+"  spell_v1.8.3_linux_amd64.tar.gz\n")
			return
		}
		_, _ = w.Write(archive)
	}))
	defer srv.Close()
	plan, err := Resolve(context.Background(), srv.URL+"/releases/download/v1.8.3", "v1.8.3", "linux", "amd64", srv.Client())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	gotArchive, err := Download(context.Background(), plan, srv.Client())
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	gotBinary, err := Extract(gotArchive, "linux")
	if err != nil || !bytes.Equal(gotBinary, binary) {
		t.Fatalf("Extract = %q, %v; want %q", gotBinary, err, binary)
	}

	// Checksum mismatch must reject the archive.
	badPlan := plan
	badPlan.Checksum = strings.Repeat("0", 64)
	if _, err := Download(context.Background(), badPlan, srv.Client()); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("mismatched checksum error = %v", err)
	}

	zipData := zipArchive(t, "spell.exe", []byte("windows exe"))
	winBinary, err := Extract(zipData, "windows")
	if err != nil || string(winBinary) != "windows exe" {
		t.Fatalf("Extract zip = %q, %v", winBinary, err)
	}
	if _, err := Extract(tarGzArchive(t, "other", []byte("x")), "linux"); err == nil {
		t.Fatal("expected missing spell binary error")
	}
	if _, err := Extract(tarGzArchive(t, "spell", nil), "linux"); err == nil {
		t.Fatal("expected empty spell binary error")
	}
}

type archiveEntry struct {
	name string
	data []byte
}

func tarGzEntries(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, entry := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: entry.name, Mode: 0o755, Size: int64(len(entry.data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipEntries(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		w, err := zw.Create(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractArchiveErrors(t *testing.T) {
	tarCases := []struct {
		name    string
		entries []archiveEntry
		want    string
	}{
		{"missing", []archiveEntry{{"bin/other", []byte("x")}}, "does not contain spell"},
		{"multiple", []archiveEntry{{"spell", []byte("a")}, {"bin/spell", []byte("b")}}, "multiple spell"},
		{"empty", []archiveEntry{{"spell", nil}}, "is empty"},
	}
	for _, tc := range tarCases {
		t.Run("tar "+tc.name, func(t *testing.T) {
			if _, err := Extract(tarGzEntries(t, tc.entries), "linux"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Extract tar %s error = %v, want containing %q", tc.name, err, tc.want)
			}
		})
	}

	zipCases := []struct {
		name    string
		entries []archiveEntry
		want    string
	}{
		{"missing", []archiveEntry{{"spell", []byte("x")}}, "does not contain spell.exe"},
		{"multiple", []archiveEntry{{"spell.exe", []byte("a")}, {"bin/spell.exe", []byte("b")}}, "multiple spell.exe"},
		{"empty", []archiveEntry{{"spell.exe", nil}}, "is empty"},
	}
	for _, tc := range zipCases {
		t.Run("zip "+tc.name, func(t *testing.T) {
			if _, err := Extract(zipEntries(t, tc.entries), "windows"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Extract zip %s error = %v, want containing %q", tc.name, err, tc.want)
			}
		})
	}
}

func TestReplaceExecutable(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "spell")
	if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Replace(target, []byte("new binary"), runtime.GOOS); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new binary" {
		t.Fatalf("replaced contents = %q", got)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o111 == 0 {
			t.Fatalf("replaced file lost execute permission: %v", info.Mode())
		}
	}
}

func TestReplaceValidation(t *testing.T) {
	dir := t.TempDir()
	if err := Replace("", []byte("new"), runtime.GOOS); err == nil {
		t.Fatal("expected empty executable path error")
	}
	if err := Replace(filepath.Join(dir, "spell"), nil, runtime.GOOS); err == nil {
		t.Fatal("expected empty binary error")
	}
	if err := Replace(filepath.Join(dir, "missing"), []byte("new"), runtime.GOOS); err == nil {
		t.Fatal("expected missing executable error")
	}
}

func TestReplaceWindows(t *testing.T) {
	t.Run("replaces and removes stale backups", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "spell.exe")
		if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		for _, stale := range []string{target + ".old", target + ".old.123"} {
			if err := os.WriteFile(stale, []byte("stale backup"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := Replace(target, []byte("new binary"), "windows"); err != nil {
			t.Fatalf("Replace windows: %v", err)
		}
		got, err := os.ReadFile(target)
		if err != nil || string(got) != "new binary" {
			t.Fatalf("replaced contents = %q, %v; want new binary", got, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "spell.exe" {
			names := make([]string, 0, len(entries))
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			t.Fatalf("directory entries after replace = %v, want only spell.exe", names)
		}
	})

	t.Run("falls back when old backup cannot be removed", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "spell.exe")
		if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		// A non-empty directory at the primary backup path cannot be removed
		// or overwritten, simulating a backup still locked by another process.
		lockedBackup := target + ".old"
		if err := os.Mkdir(lockedBackup, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lockedBackup, "lock"), []byte("locked"), 0o644); err != nil {
			t.Fatal(err)
		}
		stalePIDBackup := target + ".old.456"
		if err := os.WriteFile(stalePIDBackup, []byte("stale backup"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Replace(target, []byte("new binary"), "windows"); err != nil {
			t.Fatalf("Replace windows fallback: %v", err)
		}
		got, err := os.ReadFile(target)
		if err != nil || string(got) != "new binary" {
			t.Fatalf("replaced contents = %q, %v; want new binary", got, err)
		}
		if _, err := os.Stat(stalePIDBackup); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale pid backup still present: %v", err)
		}
		processBackup := fmt.Sprintf("%s.old.%d", target, os.Getpid())
		if _, err := os.Stat(processBackup); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("process backup still present: %v", err)
		}
		info, err := os.Stat(lockedBackup)
		if err != nil || !info.IsDir() {
			t.Fatalf("locked backup directory was not tolerated: %v, %v", info, err)
		}
	})
}

func TestReplaceWindowsErrors(t *testing.T) {
	t.Run("rolls back when replacement install fails", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "spell.exe")
		if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		missingTmp := filepath.Join(dir, "missing.tmp")
		err := replaceWindows(target, missingTmp)
		if err == nil || !strings.Contains(err.Error(), "install replacement executable") {
			t.Fatalf("replaceWindows error = %v, want install error", err)
		}
		got, readErr := os.ReadFile(target)
		if readErr != nil || string(got) != "old binary" {
			t.Fatalf("target after rollback = %q, %v; want old binary", got, readErr)
		}
		if _, statErr := os.Stat(target + ".old"); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("backup remained after rollback: %v", statErr)
		}
	})

	t.Run("reports both rename failures", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "spell.exe")
		tmp := filepath.Join(dir, "replacement.tmp")
		if err := os.WriteFile(tmp, []byte("new binary"), 0o644); err != nil {
			t.Fatal(err)
		}
		err := replaceWindows(target, tmp)
		if err == nil {
			t.Fatal("replaceWindows succeeded with missing target")
		}
		primaryBackup := target + ".old"
		fallbackBackup := fmt.Sprintf("%s.old.%d", target, os.Getpid())
		msg := err.Error()
		if !strings.Contains(msg, primaryBackup) || !strings.Contains(msg, fallbackBackup) {
			t.Fatalf("error %q does not include both backup paths %q and %q", msg, primaryBackup, fallbackBackup)
		}
	})
}
