package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"spell/internal/selfupdate"
	"spell/internal/spellbook"
)

func TestUpdateFlagsAndPackSubcommand(t *testing.T) {
	cfg, err := parseArgsStage([]string{"update", "--upgrade", "--to", "1.9.0"}, nil, true)
	if err != nil {
		t.Fatalf("parseArgsStage: %v", err)
	}
	if !cfg.upgrade || cfg.downgrade || cfg.toVersion != "1.9.0" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if got := packSubcommand([]string{"update", "--upgrade", "--to", "1.9.0"}); got != "update" {
		t.Fatalf("packSubcommand = %q, want update", got)
	}
	if got := packSubcommand([]string{"--to", "v1.9.0", "update"}); got != "update" {
		t.Fatalf("packSubcommand with --to before update = %q", got)
	}
}

func TestUpdateModeForConfig(t *testing.T) {
	cases := []struct {
		name       string
		cfg        cliConfig
		wantMode   updateMode
		wantTarget string
		wantErr    bool
	}{
		{"default", cliConfig{}, updateAutomatic, "", false},
		{"upgrade", cliConfig{upgrade: true}, updateUpgrade, "", false},
		{"upgrade target", cliConfig{upgrade: true, toVersion: "1.9.0"}, updateUpgrade, "v1.9.0", false},
		{"downgrade", cliConfig{downgrade: true, toVersion: "v1.8.0"}, updateDowngrade, "v1.8.0", false},
		{"downgrade missing target", cliConfig{downgrade: true}, updateAutomatic, "", true},
		{"both", cliConfig{upgrade: true, downgrade: true, toVersion: "v1.8.0"}, updateAutomatic, "", true},
		{"target only", cliConfig{toVersion: "v1.8.0"}, updateAutomatic, "", true},
		{"invalid target", cliConfig{downgrade: true, toVersion: "latest"}, updateAutomatic, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode, target, err := updateModeForConfig(&tc.cfg)
			if (err != nil) != tc.wantErr {
				t.Fatalf("updateModeForConfig error = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil && (mode != tc.wantMode || target != tc.wantTarget) {
				t.Fatalf("updateModeForConfig = (%v, %q), want (%v, %q)", mode, target, tc.wantMode, tc.wantTarget)
			}
		})
	}
}

func TestSelfUpdateDecision(t *testing.T) {
	cases := []struct {
		name      string
		mode      updateMode
		target    string
		current   string
		want      string
		wantError string
	}{
		{"auto newer", updateAutomatic, "v1.8.2", "v1.8.1", selfUpdateUpdated, ""},
		{"auto equal", updateAutomatic, "v1.8.2", "v1.8.2", selfUpdateCurrent, ""},
		{"auto local newer", updateAutomatic, "v1.8.2", "v1.9.0", selfUpdateCurrent, ""},
		{"upgrade newer", updateUpgrade, "v1.8.2", "v1.8.1", selfUpdateUpdated, ""},
		{"upgrade equal", updateUpgrade, "v1.8.2", "v1.8.2", selfUpdateCurrent, ""},
		{"upgrade older", updateUpgrade, "v1.8.0", "v1.8.2", "", "--downgrade"},
		{"downgrade older", updateDowngrade, "v1.8.0", "v1.8.2", selfUpdateUpdated, ""},
		{"downgrade equal", updateDowngrade, "v1.8.2", "v1.8.2", selfUpdateCurrent, ""},
		{"downgrade newer", updateDowngrade, "v1.8.2", "v1.8.1", "", "--upgrade"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selfUpdateDecision(tc.mode, tc.target, tc.current)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("error = %v, want containing %q", err, tc.wantError)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("decision = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestRunUpdateCommandSkipsSelfUpdateForLocalSource(t *testing.T) {
	packsDir := filepath.Join(t.TempDir(), "packs")
	t.Setenv("SPELL_PACKS_DIR", packsDir)
	src := writeTestPackSource(t, "gh")
	if err := runPacks(context.Background(), "add", []string{"gh"}, src, false); err != nil {
		t.Fatalf("add: %v", err)
	}
	calls := 0
	fake := func(context.Context, selfUpdateRequest) (selfUpdateResult, error) {
		calls++
		return selfUpdateResult{Action: selfUpdateCurrent}, nil
	}
	if err := runUpdateCommandWith(context.Background(), nil, &cliConfig{}, src, fake); err != nil {
		t.Fatalf("runUpdateCommandWith local: %v", err)
	}
	if calls != 0 {
		t.Fatalf("self-update called %d times for local source, want 0", calls)
	}
	if err := runUpdateCommandWith(context.Background(), nil, &cliConfig{upgrade: true}, src, fake); err == nil {
		t.Fatal("expected local source explicit upgrade to fail")
	}
	if calls != 0 {
		t.Fatalf("self-update called %d times after local explicit upgrade, want 0", calls)
	}
}

func TestRunUpdateCommandCallsSelfUpdateForHTTP(t *testing.T) {
	t.Setenv("SPELL_PACKS_DIR", filepath.Join(t.TempDir(), "packs"))
	src := "https://example.test/releases/latest/download"
	var got selfUpdateRequest
	calls := 0
	fake := func(_ context.Context, req selfUpdateRequest) (selfUpdateResult, error) {
		calls++
		got = req
		return selfUpdateResult{Action: selfUpdateCurrent, Current: "v1.8.2", Target: "v1.8.2", ReleaseBase: req.Source}, nil
	}
	if err := runUpdateCommandWith(context.Background(), nil, &cliConfig{}, src, fake); err != nil {
		t.Fatalf("runUpdateCommandWith default: %v", err)
	}
	if calls != 1 || got.Mode != updateAutomatic || got.Target != "" || got.Source != src {
		t.Fatalf("request = %+v (calls=%d)", got, calls)
	}
	if err := runUpdateCommandWith(context.Background(), []string{"gh"}, &cliConfig{upgrade: true, toVersion: "v1.9.0"}, src, fake); err != nil {
		t.Fatalf("runUpdateCommandWith upgrade: %v", err)
	}
	if calls != 2 || got.Mode != updateUpgrade || got.Target != "v1.9.0" {
		t.Fatalf("upgrade request = %+v (calls=%d)", got, calls)
	}
	if err := runUpdateCommandWith(context.Background(), nil, &cliConfig{downgrade: true, toVersion: "v1.8.0"}, src, fake); err != nil {
		t.Fatalf("runUpdateCommandWith downgrade: %v", err)
	}
	if calls != 3 || got.Mode != updateDowngrade || got.Target != "v1.8.0" {
		t.Fatalf("downgrade request = %+v (calls=%d)", got, calls)
	}
}

func TestRunUpdateCommandPropagatesSelfUpdateError(t *testing.T) {
	t.Setenv("SPELL_PACKS_DIR", filepath.Join(t.TempDir(), "packs"))
	src := "https://example.test/releases/latest/download"
	wantErr := errors.New("boom")
	fake := func(context.Context, selfUpdateRequest) (selfUpdateResult, error) {
		return selfUpdateResult{}, wantErr
	}
	if err := runUpdateCommandWith(context.Background(), nil, &cliConfig{}, src, fake); !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want %v", err, wantErr)
	}
}

func TestRunUpdateCommandUsesResolvedReleaseBaseForPacks(t *testing.T) {
	packsDir := filepath.Join(t.TempDir(), "packs")
	t.Setenv("SPELL_PACKS_DIR", packsDir)
	packSrc := writeTestPackSource(t, "gh")
	if err := runPacks(context.Background(), "add", []string{"gh"}, packSrc, false); err != nil {
		t.Fatalf("add: %v", err)
	}
	calls := 0
	fake := func(_ context.Context, req selfUpdateRequest) (selfUpdateResult, error) {
		calls++
		return selfUpdateResult{
			Action:      selfUpdateUpdated,
			Current:     "v1.8.1",
			Target:      "v1.8.2",
			ReleaseBase: packSrc,
		}, nil
	}
	if err := runUpdateCommandWith(context.Background(), nil, &cliConfig{}, "https://example.test/releases/latest/download", fake); err != nil {
		t.Fatalf("runUpdateCommandWith: %v", err)
	}
	if calls != 1 {
		t.Fatalf("self-update calls = %d, want 1", calls)
	}
	if _, err := os.Stat(filepath.Join(packsDir, "gh.json")); err != nil {
		t.Fatalf("installed pack metadata missing after update: %v", err)
	}
	packs, err := spellbook.InstalledPacks()
	if err != nil || len(packs) != 1 || packs[0].Tool != "gh" {
		t.Fatalf("installed packs = %+v, %v", packs, err)
	}
}

func buildSelfUpdateArchive(t *testing.T, binary []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if runtime.GOOS == "windows" {
		zw := zip.NewWriter(&buf)
		w, err := zw.Create("spell.exe")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(binary); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: "spell", Mode: 0o755, Size: int64(len(binary))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(binary); err != nil {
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

type fakeSelfUpdateServer struct {
	archive       []byte
	archiveSum    string
	latestTag     string
	wrongChecksum bool

	mu           sync.Mutex
	sumsCount    int
	archivePaths []string
}

func newFakeSelfUpdateServer(t *testing.T, latestTag string, binary []byte, wrongChecksum bool) (*fakeSelfUpdateServer, *httptest.Server) {
	t.Helper()
	archive := buildSelfUpdateArchive(t, binary)
	sum := sha256.Sum256(archive)
	fake := &fakeSelfUpdateServer{
		archive:       archive,
		archiveSum:    hex.EncodeToString(sum[:]),
		latestTag:     latestTag,
		wrongChecksum: wrongChecksum,
	}
	srv := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(srv.Close)
	return fake, srv
}

func (s *fakeSelfUpdateServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/SHA256SUMS.txt") {
		s.mu.Lock()
		s.sumsCount++
		s.mu.Unlock()
		tag := s.latestTag
		if i := strings.Index(r.URL.Path, "/releases/download/"); i >= 0 {
			rest := r.URL.Path[i+len("/releases/download/"):]
			slash := strings.IndexByte(rest, '/')
			if slash <= 0 {
				http.NotFound(w, r)
				return
			}
			tag = rest[:slash]
		}
		asset, err := selfupdate.AssetName(tag, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		sum := s.archiveSum
		if s.wrongChecksum {
			sum = strings.Repeat("0", 64)
		}
		_, _ = io.WriteString(w, sum+"  "+asset+"\n")
		return
	}
	s.mu.Lock()
	s.archivePaths = append(s.archivePaths, r.URL.Path)
	s.mu.Unlock()
	_, _ = w.Write(s.archive)
}

func (s *fakeSelfUpdateServer) archiveRequests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.archivePaths...)
}

func TestPerformSelfUpdateWithFakeRelease(t *testing.T) {
	binary := []byte("fresh spell executable")
	latestSource := func(srv *httptest.Server) string {
		return srv.URL + "/releases/latest/download"
	}
	assetPath := func(t *testing.T, tag string) string {
		t.Helper()
		asset, err := selfupdate.AssetName(tag, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			t.Fatal(err)
		}
		return asset
	}

	t.Run("latest automatic update", func(t *testing.T) {
		fake, srv := newFakeSelfUpdateServer(t, "v1.8.3", binary, false)
		var gotPath, gotGOOS string
		var gotBinary []byte
		replaceCalls := 0
		progressCalls := 0
		execPath := filepath.Join(t.TempDir(), "spell")
		res, err := performSelfUpdateWith(context.Background(), selfUpdateRequest{
			Source:         latestSource(srv),
			Mode:           updateAutomatic,
			CurrentVersion: "v1.8.2",
			Progress: func(string, ...any) {
				progressCalls++
			},
		}, execPath, func(path string, data []byte, goos string) error {
			replaceCalls++
			gotPath = path
			gotBinary = append([]byte(nil), data...)
			gotGOOS = goos
			return nil
		})
		if err != nil {
			t.Fatalf("performSelfUpdateWith: %v", err)
		}
		if res.Action != selfUpdateUpdated || res.Current != "v1.8.2" || res.Target != "v1.8.3" || res.ReleaseBase != latestSource(srv) {
			t.Fatalf("result = %+v", res)
		}
		if replaceCalls != 1 || progressCalls != 1 {
			t.Fatalf("replaceCalls = %d, progressCalls = %d; want 1 and 1", replaceCalls, progressCalls)
		}
		if gotPath != execPath || gotGOOS != runtime.GOOS || !bytes.Equal(gotBinary, binary) {
			t.Fatalf("replace args = path %q, goos %q, binary %q", gotPath, gotGOOS, gotBinary)
		}
		wantPath := "/releases/latest/download/" + assetPath(t, "v1.8.3")
		if got := fake.archiveRequests(); len(got) != 1 || got[0] != wantPath {
			t.Fatalf("archive requests = %v, want [%s]", got, wantPath)
		}
	})

	t.Run("explicit upgrade rewrites release base", func(t *testing.T) {
		fake, srv := newFakeSelfUpdateServer(t, "v1.8.3", binary, false)
		var gotBinary []byte
		res, err := performSelfUpdateWith(context.Background(), selfUpdateRequest{
			Source:         latestSource(srv),
			Target:         "1.8.4",
			Mode:           updateUpgrade,
			CurrentVersion: "v1.8.3",
		}, filepath.Join(t.TempDir(), "spell"), func(_ string, data []byte, _ string) error {
			gotBinary = append([]byte(nil), data...)
			return nil
		})
		if err != nil {
			t.Fatalf("performSelfUpdateWith: %v", err)
		}
		wantBase := srv.URL + "/releases/download/v1.8.4"
		if res.Action != selfUpdateUpdated || res.Current != "v1.8.3" || res.Target != "v1.8.4" || res.ReleaseBase != wantBase {
			t.Fatalf("result = %+v", res)
		}
		if !bytes.Equal(gotBinary, binary) {
			t.Fatalf("replaced binary = %q, want %q", gotBinary, binary)
		}
		wantPath := "/releases/download/v1.8.4/" + assetPath(t, "v1.8.4")
		if got := fake.archiveRequests(); len(got) != 1 || got[0] != wantPath {
			t.Fatalf("archive requests = %v, want [%s]", got, wantPath)
		}
	})

	t.Run("downgrade replaces when target is older", func(t *testing.T) {
		fake, srv := newFakeSelfUpdateServer(t, "v1.8.3", binary, false)
		replaceCalls := 0
		res, err := performSelfUpdateWith(context.Background(), selfUpdateRequest{
			Source:         latestSource(srv),
			Target:         "v1.8.2",
			Mode:           updateDowngrade,
			CurrentVersion: "v1.8.3",
		}, filepath.Join(t.TempDir(), "spell"), func(_ string, data []byte, _ string) error {
			replaceCalls++
			if !bytes.Equal(data, binary) {
				t.Fatalf("replaced binary = %q, want %q", data, binary)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("performSelfUpdateWith: %v", err)
		}
		wantBase := srv.URL + "/releases/download/v1.8.2"
		if res.Action != selfUpdateUpdated || res.Current != "v1.8.3" || res.Target != "v1.8.2" || res.ReleaseBase != wantBase {
			t.Fatalf("result = %+v", res)
		}
		if replaceCalls != 1 {
			t.Fatalf("replaceCalls = %d, want 1", replaceCalls)
		}
		if got := fake.archiveRequests(); len(got) != 1 {
			t.Fatalf("archive requests = %v, want one", got)
		}
	})

	t.Run("up to date skips download and replace", func(t *testing.T) {
		fake, srv := newFakeSelfUpdateServer(t, "v1.8.3", binary, false)
		replaceCalls := 0
		progressCalls := 0
		res, err := performSelfUpdateWith(context.Background(), selfUpdateRequest{
			Source:         latestSource(srv),
			Target:         "v1.8.3",
			Mode:           updateUpgrade,
			CurrentVersion: "v1.8.3",
			Progress: func(string, ...any) {
				progressCalls++
			},
		}, filepath.Join(t.TempDir(), "spell"), func(string, []byte, string) error {
			replaceCalls++
			return nil
		})
		if err != nil {
			t.Fatalf("performSelfUpdateWith: %v", err)
		}
		if res.Action != selfUpdateCurrent || res.Current != "v1.8.3" || res.Target != "v1.8.3" || res.ReleaseBase != srv.URL+"/releases/download/v1.8.3" {
			t.Fatalf("result = %+v", res)
		}
		if replaceCalls != 0 || progressCalls != 0 {
			t.Fatalf("replaceCalls = %d, progressCalls = %d; want 0 and 0", replaceCalls, progressCalls)
		}
		if got := fake.archiveRequests(); len(got) != 0 {
			t.Fatalf("archive requests = %v, want none", got)
		}
	})

	t.Run("automatic already newer is current", func(t *testing.T) {
		fake, srv := newFakeSelfUpdateServer(t, "v1.8.2", binary, false)
		replaceCalls := 0
		res, err := performSelfUpdateWith(context.Background(), selfUpdateRequest{
			Source:         latestSource(srv),
			Mode:           updateAutomatic,
			CurrentVersion: "v1.8.3",
		}, filepath.Join(t.TempDir(), "spell"), func(string, []byte, string) error {
			replaceCalls++
			return nil
		})
		if err != nil {
			t.Fatalf("performSelfUpdateWith: %v", err)
		}
		if res.Action != selfUpdateCurrent || res.Current != "v1.8.3" || res.Target != "v1.8.2" {
			t.Fatalf("result = %+v", res)
		}
		if replaceCalls != 0 {
			t.Fatalf("replaceCalls = %d, want 0", replaceCalls)
		}
		if got := fake.archiveRequests(); len(got) != 0 {
			t.Fatalf("archive requests = %v, want none", got)
		}
	})

	t.Run("wrong direction rejected before download", func(t *testing.T) {
		cases := []struct {
			name    string
			mode    updateMode
			target  string
			current string
			wantErr string
		}{
			{"downgrade to newer", updateDowngrade, "v1.8.4", "v1.8.3", "newer"},
			{"upgrade to older", updateUpgrade, "v1.8.2", "v1.8.3", "older"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake, srv := newFakeSelfUpdateServer(t, "v1.8.3", binary, false)
				replaceCalls := 0
				res, err := performSelfUpdateWith(context.Background(), selfUpdateRequest{
					Source:         latestSource(srv),
					Target:         tc.target,
					Mode:           tc.mode,
					CurrentVersion: tc.current,
				}, filepath.Join(t.TempDir(), "spell"), func(string, []byte, string) error {
					replaceCalls++
					return nil
				})
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
				}
				if res.Action != "" || res.Current != tc.current || res.Target != tc.target {
					t.Fatalf("result = %+v", res)
				}
				if replaceCalls != 0 {
					t.Fatalf("replaceCalls = %d, want 0", replaceCalls)
				}
				if got := fake.archiveRequests(); len(got) != 0 {
					t.Fatalf("archive requests = %v, want none", got)
				}
			})
		}
	})

	t.Run("checksum mismatch does not replace", func(t *testing.T) {
		fake, srv := newFakeSelfUpdateServer(t, "v1.8.3", binary, true)
		replaceCalls := 0
		res, err := performSelfUpdateWith(context.Background(), selfUpdateRequest{
			Source:         latestSource(srv),
			Mode:           updateAutomatic,
			CurrentVersion: "v1.8.2",
		}, filepath.Join(t.TempDir(), "spell"), func(string, []byte, string) error {
			replaceCalls++
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
			t.Fatalf("error = %v, want checksum mismatch", err)
		}
		if res.Action != "" || res.Target != "v1.8.3" {
			t.Fatalf("result = %+v", res)
		}
		if replaceCalls != 0 {
			t.Fatalf("replaceCalls = %d, want 0", replaceCalls)
		}
		if got := fake.archiveRequests(); len(got) != 1 {
			t.Fatalf("archive requests = %v, want one", got)
		}
	})

	t.Run("replace error is propagated", func(t *testing.T) {
		_, srv := newFakeSelfUpdateServer(t, "v1.8.3", binary, false)
		wantErr := errors.New("replacement failed")
		res, err := performSelfUpdateWith(context.Background(), selfUpdateRequest{
			Source:         latestSource(srv),
			Mode:           updateAutomatic,
			CurrentVersion: "v1.8.2",
		}, filepath.Join(t.TempDir(), "spell"), func(string, []byte, string) error {
			return wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("error = %v, want %v", err, wantErr)
		}
		if res.Action != "" || res.Current != "v1.8.2" || res.Target != "v1.8.3" {
			t.Fatalf("result = %+v", res)
		}
	})
}
