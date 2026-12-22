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
	t.Setenv("SPELL_LLM_BASE_URL", "")
	t.Setenv("SPELL_LLM_MODEL", "")
	t.Setenv("SPELL_LLM_API_KEY", "")
	t.Setenv("TOKENHARBOR_API_KEY", "")
	os.Unsetenv("SPELL_LLM_BASE_URL")
	os.Unsetenv("SPELL_LLM_MODEL")
	os.Unsetenv("SPELL_LLM_API_KEY")
	os.Unsetenv("TOKENHARBOR_API_KEY")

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
	if p.APIKey != "" {
		t.Fatalf("expected empty API key without env")
	}
	if err := p.Validate(path); err == nil {
		t.Fatal("expected missing key error")
	}
	var missing *MissingKeyError
	if !errors.As(p.Validate(path), &missing) {
		t.Fatalf("expected MissingKeyError, got %T", p.Validate(path))
	}
	if !strings.Contains(missing.Error(), "TOKENHARBOR_API_KEY") {
		t.Fatalf("missing key error should mention env name: %v", missing)
	}
}

func TestLoadFromEnvOverrides(t *testing.T) {
	t.Setenv("SPELL_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("SPELL_LLM_BASE_URL", "https://example.test/v1/")
	t.Setenv("SPELL_LLM_MODEL", "test-model")
	t.Setenv("SPELL_LLM_API_KEY", "sk-test")
	t.Setenv("SPELL_LLM_TIMEOUT_SECONDS", "5")

	p, _, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if p.BaseURL != "https://example.test/v1" {
		t.Fatalf("base url not normalized: %q", p.BaseURL)
	}
	if p.Model != "test-model" || p.APIKey != "sk-test" || p.TimeoutSec != 5 {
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
