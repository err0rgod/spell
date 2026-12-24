package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setEnv(t *testing.T, key, value string) {
	t.Helper()
	if value == "" {
		t.Setenv(key, "")
		os.Unsetenv(key)
		return
	}
	t.Setenv(key, value)
}

func TestLoadDefaults(t *testing.T) {
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	clearCastEnv(t)

	p, path, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !strings.HasSuffix(path, "missing.json") {
		t.Fatalf("unexpected config path %q", path)
	}
	if p.BaseURL != DefaultBaseURL || p.Model != DefaultModel {
		t.Fatalf("unexpected defaults: %+v", p)
	}
	if p.Mode != ModeServer || p.ResolvedMode() != ModeServer {
		t.Fatalf("expected default mode %q, got %q", ModeServer, p.Mode)
	}
	if p.ServerURL != DefaultServerURL {
		t.Fatalf("expected default server URL %q, got %q", DefaultServerURL, p.ServerURL)
	}
	if p.APIKey != "" || p.ServerToken != "" {
		t.Fatalf("expected empty credentials without env")
	}
	if err := p.Validate(path); err != nil {
		t.Fatalf("default server mode should validate without a key: %v", err)
	}
}

func TestLoadAutoSelectsDirectWithAPIKey(t *testing.T) {
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	clearCastEnv(t)
	t.Setenv("SPELL_LLM_API_KEY", "sk-test")

	p, _, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if p.Mode != ModeDirect || p.ResolvedMode() != ModeDirect {
		t.Fatalf("expected direct mode with API key, got %q", p.Mode)
	}
	if err := p.Validate("x"); err != nil {
		t.Fatalf("validate: %v", err)
	}

	// An explicit server mode wins even when a direct key is present.
	t.Setenv("SPELL_CAST_MODE", "server")
	p, _, err = Load()
	if err != nil {
		t.Fatalf("Load with explicit server mode: %v", err)
	}
	if p.Mode != ModeServer {
		t.Fatalf("explicit server mode not respected: %q", p.Mode)
	}
}

func TestLoadFromEnvOverrides(t *testing.T) {
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("SPELL_LLM_BASE_URL", "https://example.test/v1/")
	t.Setenv("SPELL_LLM_MODEL", "test-model")
	t.Setenv("SPELL_LLM_FALLBACK_MODEL", " fallback-model ")
	t.Setenv("SPELL_LLM_API_KEY", "sk-test")
	t.Setenv("SPELL_LLM_TIMEOUT_SECONDS", "5")

	p, _, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if p.BaseURL != "https://example.test/v1" {
		t.Fatalf("base url not normalized: %q", p.BaseURL)
	}
	if p.Model != "test-model" || p.FallbackModel != "fallback-model" || p.APIKey != "sk-test" || p.TimeoutSec != 5 {
		t.Fatalf("unexpected provider: %+v", p)
	}
	if err := p.Validate("x"); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if p.Timeout() == DefaultTimeout {
		t.Fatal("timeout override not applied")
	}
}

func TestLoadFromFile(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	content := `{
	  "provider": {
	    "name": "custom",
	    "base_url": "https://relay.test/v1",
	    "model": "custom-model",
	    "fallback_model": "fallback-model",
	    "api_key_env": "MY_KEY",
	    "timeout_seconds": 12,
	    "max_tokens": 100
	  }
	}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPELL_CONFIG", cfgPath)
	t.Setenv("SPELL_LLM_BASE_URL", "")
	t.Setenv("SPELL_LLM_MODEL", "")
	t.Setenv("SPELL_LLM_API_KEY", "")
	t.Setenv("MY_KEY", "env-key")
	t.Setenv("TOKENHARBOR_API_KEY", "")
	os.Unsetenv("SPELL_LLM_BASE_URL")
	os.Unsetenv("SPELL_LLM_MODEL")
	os.Unsetenv("SPELL_LLM_API_KEY")
	os.Unsetenv("TOKENHARBOR_API_KEY")

	p, _, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if p.Name != "custom" || p.BaseURL != "https://relay.test/v1" || p.Model != "custom-model" {
		t.Fatalf("file values not applied: %+v", p)
	}
	if p.FallbackModel != "fallback-model" {
		t.Fatalf("fallback model not loaded: %+v", p)
	}
	if p.APIKey != "env-key" || p.TimeoutSec != 12 || p.MaxTokens != 100 {
		t.Fatalf("unexpected provider: %+v", p)
	}
}

func TestValidateRejectsBadURL(t *testing.T) {
	p := Provider{APIKey: "k", BaseURL: "not a url", Model: "m", TimeoutSec: 10}
	if err := p.Validate(""); err == nil {
		t.Fatal("expected invalid url error")
	}
	p.BaseURL = "https://ok.test"
	if err := p.Validate(""); err != nil {
		t.Fatalf("validate: %v", err)
	}
}

func TestInvalidTimeoutEnv(t *testing.T) {
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("SPELL_LLM_TIMEOUT_SECONDS", "zero")
	if _, _, err := Load(); err == nil {
		t.Fatal("expected timeout parse error")
	}
}

func clearCastEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"SPELL_CAST_MODE", "SPELL_CAST_SERVER_URL", "SPELL_CAST_TOKEN", "SPELL_LLM_API_KEY", "SPELL_LLM_BASE_URL", "SPELL_LLM_MODEL", "SPELL_LLM_FALLBACK_MODEL", "SPELL_LLM_TIMEOUT_SECONDS", "TOKENHARBOR_API_KEY"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
}

func TestLoadModeDefaultAndLegacyProvider(t *testing.T) {
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	clearCastEnv(t)

	// A Provider struct literal without Mode keeps direct behavior so
	// programmatic callers that only set an API key are not surprised.
	legacy := Provider{APIKey: "k", BaseURL: "https://ok.test", Model: "m", TimeoutSec: 10}
	if legacy.ResolvedMode() != ModeDirect {
		t.Fatalf("empty mode should resolve to direct")
	}
	if err := legacy.Validate(""); err != nil {
		t.Fatalf("legacy direct provider should validate: %v", err)
	}

	// Explicit server mode from the environment uses the hosted default URL
	// when SPELL_CAST_SERVER_URL is not set.
	t.Setenv("SPELL_CAST_MODE", "server")
	p, _, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if p.Mode != ModeServer || p.ServerURL != DefaultServerURL || p.ServerToken != "" {
		t.Fatalf("unexpected server defaults: %+v", p)
	}
	if err := p.Validate("x"); err != nil {
		t.Fatalf("server mode should validate without a key: %v", err)
	}
}

func TestLoadModeFromFileAndEnvOverride(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	content := `{
	  "provider": {
	    "mode": "server",
	    "server_url": "https://cast.example.test/",
	    "server_token": "file-token"
	  }
	}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPELL_CONFIG", cfgPath)
	clearCastEnv(t)

	p, _, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if p.Mode != ModeServer {
		t.Fatalf("expected server mode, got %q", p.Mode)
	}
	if p.ServerURL != "https://cast.example.test" {
		t.Fatalf("server url not normalized: %q", p.ServerURL)
	}
	if p.ServerToken != "file-token" {
		t.Fatalf("server token not loaded: %q", p.ServerToken)
	}
	if err := p.Validate("x"); err != nil {
		t.Fatalf("server mode should validate without an API key: %v", err)
	}

	// Environment overrides file values.
	t.Setenv("SPELL_CAST_MODE", "direct")
	t.Setenv("SPELL_CAST_SERVER_URL", "http://localhost:8080/")
	t.Setenv("SPELL_CAST_TOKEN", "env-token")
	t.Setenv("SPELL_LLM_API_KEY", "sk-env")
	p, _, err = Load()
	if err != nil {
		t.Fatalf("Load with env overrides: %v", err)
	}
	if p.Mode != ModeDirect || p.APIKey != "sk-env" {
		t.Fatalf("env mode override not applied: %+v", p)
	}
	if p.ServerURL != "http://localhost:8080" || p.ServerToken != "env-token" {
		t.Fatalf("env server settings not applied: %+v", p)
	}
	if err := p.Validate("x"); err != nil {
		t.Fatalf("direct mode with env key should validate: %v", err)
	}

	// Mode can be selected purely from the environment.
	clearCastEnv(t)
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("SPELL_CAST_MODE", "server")
	t.Setenv("SPELL_CAST_SERVER_URL", "https://cast.example.test")
	p, _, err = Load()
	if err != nil {
		t.Fatalf("Load server mode from env: %v", err)
	}
	if p.Mode != ModeServer || p.APIKey != "" {
		t.Fatalf("unexpected env server provider: %+v", p)
	}
	if err := p.Validate("x"); err != nil {
		t.Fatalf("server mode from env should validate without a key: %v", err)
	}
}

func TestValidateModes(t *testing.T) {
	t.Run("direct missing key", func(t *testing.T) {
		p := Provider{Mode: ModeDirect, BaseURL: "https://ok.test", Model: "m", TimeoutSec: 10}
		err := p.Validate("cfg.json")
		var missing *MissingKeyError
		if !errors.As(err, &missing) {
			t.Fatalf("expected MissingKeyError, got %v", err)
		}
	})
	t.Run("direct empty mode behaves as direct", func(t *testing.T) {
		p := Provider{BaseURL: "https://ok.test", Model: "m", TimeoutSec: 10}
		var missing *MissingKeyError
		if !errors.As(p.Validate(""), &missing) {
			t.Fatalf("expected MissingKeyError, got %v", p.Validate(""))
		}
	})
	t.Run("server missing URL", func(t *testing.T) {
		p := Provider{Mode: ModeServer, TimeoutSec: 10}
		if err := p.Validate(""); err == nil || !strings.Contains(err.Error(), "server_url") {
			t.Fatalf("expected server_url error, got %v", err)
		}
	})
	t.Run("server invalid URL", func(t *testing.T) {
		for _, raw := range []string{"not a url", "ftp://cast.test", "https://", "/relative"} {
			p := Provider{Mode: ModeServer, ServerURL: raw, TimeoutSec: 10}
			if err := p.Validate(""); err == nil {
				t.Fatalf("expected invalid server_url error for %q", raw)
			}
		}
	})
	t.Run("server valid without key", func(t *testing.T) {
		p := Provider{Mode: ModeServer, ServerURL: "https://cast.example.test", TimeoutSec: 10}
		if err := p.Validate(""); err != nil {
			t.Fatalf("server mode should not require an API key: %v", err)
		}
	})
	t.Run("server valid with http and token", func(t *testing.T) {
		p := Provider{Mode: ModeServer, ServerURL: "http://127.0.0.1:9000", ServerToken: "tok", TimeoutSec: 10}
		if err := p.Validate(""); err != nil {
			t.Fatalf("server mode with local http url should validate: %v", err)
		}
	})
	t.Run("unknown mode", func(t *testing.T) {
		p := Provider{Mode: "proxy", APIKey: "k", BaseURL: "https://ok.test", Model: "m", TimeoutSec: 10}
		if err := p.Validate(""); err == nil || !strings.Contains(err.Error(), "invalid cast mode") {
			t.Fatalf("expected unknown mode error, got %v", err)
		}
	})
	t.Run("mode is case insensitive", func(t *testing.T) {
		p := Provider{Mode: " SERVER ", ServerURL: "https://cast.example.test", TimeoutSec: 10}
		if err := p.Validate(""); err != nil {
			t.Fatalf("mixed case server mode should validate: %v", err)
		}
	})
}
