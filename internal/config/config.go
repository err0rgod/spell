// Package config resolves Spell's runtime configuration from defaults, an
// optional user config file, and environment variables. Only the cast agent
// uses provider settings; every other command works without them.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Default provider settings. TokenHarbor is an OpenAI-compatible gateway.
const (
	DefaultBaseURL   = "https://tokenharbor.ai/v1"
	DefaultModel     = "deepseek-v4.1-flash-1214"
	DefaultAPIKeyEnv = "TOKENHARBOR_API_KEY"
	DefaultTimeout   = 60 * time.Second
	DefaultMaxTokens = 2000
)

// Provider holds settings for the OpenAI-compatible chat completions endpoint.
type Provider struct {
	Name        string  `json:"name,omitempty"`
	BaseURL     string  `json:"base_url,omitempty"`
	Model       string  `json:"model,omitempty"`
	APIKey      string  `json:"api_key,omitempty"`
	APIKeyEnv   string  `json:"api_key_env,omitempty"`
	TimeoutSec  int     `json:"timeout_seconds,omitempty"`
	MaxTokens   int     `json:"max_tokens,omitempty"`
	Temperature float64 `json:"temperature,omitempty"`
}

// Config is the full user configuration file shape.
type Config struct {
	Provider Provider `json:"provider"`
}

// MissingKeyError reports that cast cannot run because no API key is
// configured. Everything outside cast remains available.
type MissingKeyError struct {
	EnvNames []string
	Path     string
}

// Error implements error.
func (e *MissingKeyError) Error() string {
	names := strings.Join(e.EnvNames, " or ")
	msg := "cast is disabled because no API key is configured; set " + names
	if e.Path != "" {
		msg += " or add provider.api_key to " + e.Path
	}
	return msg
}

// ConfigPath returns the path of the user configuration file. SPELL_CONFIG
// overrides the default location, which is useful for tests.
func ConfigPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv("SPELL_CONFIG")); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config directory: %w", err)
	}
	return filepath.Join(dir, "spell", "config.json"), nil
}

// Load resolves provider settings. Missing config files are fine. Environment
// variables override file values:
//
//	SPELL_LLM_BASE_URL, SPELL_LLM_MODEL, SPELL_LLM_API_KEY, SPELL_LLM_TIMEOUT_SECONDS
func Load() (Provider, string, error) {
	p := Provider{
		Name:       "tokenharbor",
		BaseURL:    DefaultBaseURL,
		Model:      DefaultModel,
		APIKeyEnv:  DefaultAPIKeyEnv,
		TimeoutSec: int(DefaultTimeout / time.Second),
		MaxTokens:  DefaultMaxTokens,
	}
	path, err := ConfigPath()
	if err != nil {
		return p, "", err
	}
	data, err := os.ReadFile(path)
	if err == nil {
		var cfg Config
		if err := json.Unmarshal(data, &cfg); err != nil {
			return p, path, fmt.Errorf("parse config file %s: %w", path, err)
		}
		file := cfg.Provider
		if file.Name != "" {
			p.Name = file.Name
		}
		if file.BaseURL != "" {
			p.BaseURL = file.BaseURL
		}
		if file.Model != "" {
			p.Model = file.Model
		}
		if file.APIKey != "" {
			p.APIKey = file.APIKey
		}
		if file.APIKeyEnv != "" {
			p.APIKeyEnv = file.APIKeyEnv
		}
		if file.TimeoutSec > 0 {
			p.TimeoutSec = file.TimeoutSec
		}
		if file.MaxTokens > 0 {
			p.MaxTokens = file.MaxTokens
		}
		p.Temperature = file.Temperature
	} else if !errors.Is(err, os.ErrNotExist) {
		return p, path, fmt.Errorf("read config file %s: %w", path, err)
	}
	if v := strings.TrimSpace(os.Getenv("SPELL_LLM_BASE_URL")); v != "" {
		p.BaseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("SPELL_LLM_MODEL")); v != "" {
		p.Model = v
	}
	if v := strings.TrimSpace(os.Getenv("SPELL_LLM_TIMEOUT_SECONDS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return p, path, fmt.Errorf("SPELL_LLM_TIMEOUT_SECONDS must be a positive integer, got %q", v)
		}
		p.TimeoutSec = n
	}
	p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	p.Model = strings.TrimSpace(p.Model)
	if p.APIKey == "" {
		p.APIKey = resolveKey(p)
	}
	return p, path, nil
}

// resolveKey reads the API key from the configured environment variable or
// the generic SPELL_LLM_API_KEY override.
func resolveKey(p Provider) string {
	if v := strings.TrimSpace(os.Getenv("SPELL_LLM_API_KEY")); v != "" {
		return v
	}
	if p.APIKeyEnv != "" {
		if v := strings.TrimSpace(os.Getenv(p.APIKeyEnv)); v != "" {
			return v
		}
	}
	if p.APIKeyEnv != DefaultAPIKeyEnv {
		if v := strings.TrimSpace(os.Getenv(DefaultAPIKeyEnv)); v != "" {
			return v
		}
	}
	return ""
}

// Validate checks provider settings before any network call. It returns a
// MissingKeyError when no API key is available.
func (p Provider) Validate(path string) error {
	if p.APIKey == "" {
		names := []string{"SPELL_LLM_API_KEY"}
		if p.APIKeyEnv != "" && p.APIKeyEnv != "SPELL_LLM_API_KEY" {
			names = append(names, p.APIKeyEnv)
		}
		return &MissingKeyError{EnvNames: names, Path: path}
	}
	u, err := url.Parse(p.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid provider base_url %q; set SPELL_LLM_BASE_URL or provider.base_url", p.BaseURL)
	}
	if p.Model == "" {
		return errors.New("provider model is empty; set SPELL_LLM_MODEL or provider.model")
	}
	if p.TimeoutSec <= 0 {
		return errors.New("provider timeout_seconds must be positive")
	}
	return nil
}

// Timeout returns the provider request timeout.
func (p Provider) Timeout() time.Duration {
	if p.TimeoutSec <= 0 {
		return DefaultTimeout
	}
	return time.Duration(p.TimeoutSec) * time.Second
}
