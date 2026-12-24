package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQuietDisabledByDefault(t *testing.T) {
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("SPELL_QUIET", "")
	os.Unsetenv("SPELL_QUIET")

	enabled, err := QuietEnabled()
	if err != nil {
		t.Fatalf("QuietEnabled: %v", err)
	}
	if enabled {
		t.Fatal("quiet mode should default to off")
	}
}

func TestSetQuietPreservesProviderAndRoundTrips(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	original := `{"provider":{"mode":"direct","base_url":"https://example.test/v1","model":"m","api_key":"secret"},"other":true}`
	if err := os.WriteFile(cfgPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPELL_CONFIG", cfgPath)
	t.Setenv("SPELL_QUIET", "")
	os.Unsetenv("SPELL_QUIET")

	if err := SetQuiet(true); err != nil {
		t.Fatalf("SetQuiet(true): %v", err)
	}
	enabled, err := QuietEnabled()
	if err != nil || !enabled {
		t.Fatalf("QuietEnabled after on = %v, %v", enabled, err)
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{`"quiet": true`, `"api_key": "secret"`, `"mode": "direct"`, `"other": true`} {
		if !strings.Contains(text, want) {
			t.Fatalf("saved config missing %s:\n%s", want, text)
		}
	}

	if err := SetQuiet(false); err != nil {
		t.Fatalf("SetQuiet(false): %v", err)
	}
	enabled, err = QuietEnabled()
	if err != nil || enabled {
		t.Fatalf("QuietEnabled after off = %v, %v", enabled, err)
	}
}

func TestQuietEnvOverridesFile(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	t.Setenv("SPELL_CONFIG", cfgPath)
	if err := SetQuiet(true); err != nil {
		t.Fatalf("SetQuiet: %v", err)
	}
	t.Setenv("SPELL_QUIET", "off")
	enabled, err := QuietEnabled()
	if err != nil || enabled {
		t.Fatalf("SPELL_QUIET=off should disable quiet: %v, %v", enabled, err)
	}
	t.Setenv("SPELL_QUIET", "yes")
	enabled, err = QuietEnabled()
	if err != nil || !enabled {
		t.Fatalf("SPELL_QUIET=yes should enable quiet: %v, %v", enabled, err)
	}
	t.Setenv("SPELL_QUIET", "maybe")
	if _, err := QuietEnabled(); err == nil || !strings.Contains(err.Error(), "SPELL_QUIET") {
		t.Fatalf("invalid SPELL_QUIET should error, got %v", err)
	}
}

func TestSetQuietRejectsMalformedConfig(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfgPath, []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPELL_CONFIG", cfgPath)
	t.Setenv("SPELL_QUIET", "")
	os.Unsetenv("SPELL_QUIET")
	if err := SetQuiet(true); err == nil {
		t.Fatal("expected malformed config error")
	}
	if _, err := QuietEnabled(); err == nil {
		t.Fatal("expected QuietEnabled malformed config error")
	}
}
