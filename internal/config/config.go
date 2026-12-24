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
// The hosted spellweb server owns the default cast provider key; direct mode
// is used when a provider API key is configured or selected explicitly.
const (
	DefaultBaseURL   = "https://tokenharbor.ai/v1"
	DefaultServerURL = "https://spell.nirbhay.me"
	DefaultModel     = "deepseek-v4.1-flash:free"
	DefaultAPIKeyEnv = "TOKENHARBOR_API_KEY"
	DefaultTimeout   = 60 * time.Second
	DefaultMaxTokens = 2000
)

// Cast backend modes. ModeDirect calls the provider directly with the user's
// own API key. ModeServer calls a server-hosted cast proxy that owns the
// provider credentials.
const (
	ModeDirect = "direct"
	ModeServer = "server"
)

// Provider holds settings for cast. In direct mode it describes the
// OpenAI-compatible chat completions endpoint called with the user's API key.
// In server mode it describes the cast server (spellweb) that owns the
// provider key.
//
// Fields:
//   - Mode selects the backend: "direct" or "server". When empty, direct mode
//     is assumed for programmatically constructed Providers; Load defaults to
//     server mode unless a direct API key is configured.
//   - BaseURL, Model, FallbackModel, APIKey, APIKeyEnv, TimeoutSec,
//     MaxTokens, Temperature configure direct mode. FallbackModel is tried
//     once on retryable provider failures when it differs from Model.
//   - ServerURL is the http(s) base URL of the cast server in server mode.
//     Load defaults it to DefaultServerURL.
//   - ServerToken is an optional spellweb bearer token used for per-token
//     quotas in server mode.
type Provider struct {
	Name          string  `json:"name,omitempty"`
	Mode          string  `json:"mode,omitempty"`
	BaseURL       string  `json:"base_url,omitempty"`
	Model         string  `json:"model,omitempty"`
	FallbackModel string  `json:"fallback_model,omitempty"`
	APIKey        string  `json:"api_key,omitempty"`
	APIKeyEnv     string  `json:"api_key_env,omitempty"`
	TimeoutSec    int     `json:"timeout_seconds,omitempty"`
	MaxTokens     int     `json:"max_tokens,omitempty"`
	Temperature   float64 `json:"temperature,omitempty"`
	ServerURL     string  `json:"server_url,omitempty"`
	ServerToken   string  `json:"server_token,omitempty"`
}

// Config is the full user configuration file shape.
type Config struct {
	Provider Provider `json:"provider"`
	// Quiet makes shell integration only show live suggestions for command
	// lines that start with the spell command word.
	Quiet bool `json:"quiet,omitempty"`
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
//	SPELL_LLM_BASE_URL, SPELL_LLM_MODEL, SPELL_LLM_FALLBACK_MODEL,
//	SPELL_LLM_API_KEY, SPELL_LLM_TIMEOUT_SECONDS, SPELL_CAST_MODE,
//	SPELL_CAST_SERVER_URL, SPELL_CAST_TOKEN
//
// When no cast mode is configured explicitly, Load selects direct mode if a
// provider API key is available and server mode otherwise. Server mode
// defaults to DefaultServerURL so a fresh install can use the hosted cast
// server's provider key without local configuration.
func Load() (Provider, string, error) {
	p := Provider{
		Name:       "tokenharbor",
		Mode:       ModeServer,
		BaseURL:    DefaultBaseURL,
		Model:      DefaultModel,
		APIKeyEnv:  DefaultAPIKeyEnv,
		TimeoutSec: int(DefaultTimeout / time.Second),
		MaxTokens:  DefaultMaxTokens,
		ServerURL:  DefaultServerURL,
	}
	modeExplicit := false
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
		if file.Mode != "" {
			p.Mode = file.Mode
			modeExplicit = true
		}
		if file.BaseURL != "" {
			p.BaseURL = file.BaseURL
		}
		if file.Model != "" {
			p.Model = file.Model
		}
		if file.FallbackModel != "" {
			p.FallbackModel = file.FallbackModel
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
		if file.ServerURL != "" {
			p.ServerURL = file.ServerURL
		}
		if file.ServerToken != "" {
			p.ServerToken = file.ServerToken
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return p, path, fmt.Errorf("read config file %s: %w", path, err)
	}
	if v := strings.TrimSpace(os.Getenv("SPELL_LLM_BASE_URL")); v != "" {
		p.BaseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("SPELL_LLM_MODEL")); v != "" {
		p.Model = v
	}
	if v := strings.TrimSpace(os.Getenv("SPELL_LLM_FALLBACK_MODEL")); v != "" {
		p.FallbackModel = v
	}
	if v := strings.TrimSpace(os.Getenv("SPELL_LLM_TIMEOUT_SECONDS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return p, path, fmt.Errorf("SPELL_LLM_TIMEOUT_SECONDS must be a positive integer, got %q", v)
		}
		p.TimeoutSec = n
	}
	if v := strings.TrimSpace(os.Getenv("SPELL_CAST_MODE")); v != "" {
		p.Mode = v
		modeExplicit = true
	}
	if v := strings.TrimSpace(os.Getenv("SPELL_CAST_SERVER_URL")); v != "" {
		p.ServerURL = v
	}
	if v := strings.TrimSpace(os.Getenv("SPELL_CAST_TOKEN")); v != "" {
		p.ServerToken = v
	}
	if p.APIKey == "" {
		p.APIKey = resolveKey(p)
	}
	if !modeExplicit && p.APIKey != "" {
		p.Mode = ModeDirect
	}
	p.Mode = NormalizeMode(p.Mode)
	p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	p.ServerURL = strings.TrimRight(strings.TrimSpace(p.ServerURL), "/")
	p.Model = strings.TrimSpace(p.Model)
	p.FallbackModel = strings.TrimSpace(p.FallbackModel)
	p.ServerToken = strings.TrimSpace(p.ServerToken)
	return p, path, nil
}

// NormalizeMode returns the canonical cast mode for s. An empty value means
// ModeDirect. Unknown values are returned trimmed and lowercased so Validate
// can reject them with a clear message.
func NormalizeMode(s string) string {
	m := strings.ToLower(strings.TrimSpace(s))
	if m == "" {
		return ModeDirect
	}
	return m
}

// ResolvedMode returns the provider's cast mode with an empty value treated as
// ModeDirect. Validation errors are not checked here; call Validate first.
func (p Provider) ResolvedMode() string {
	return NormalizeMode(p.Mode)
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

// Validate checks provider settings before any network call. In direct mode
// it returns a MissingKeyError when no API key is available and checks the
// provider endpoint, model, and timeout. In server mode an API key is not
// required; the server URL must be a valid http(s) URL and the timeout must be
// positive. An unknown mode is a validation error.
func (p Provider) Validate(path string) error {
	switch p.ResolvedMode() {
	case ModeDirect:
		return p.validateDirect(path)
	case ModeServer:
		return p.validateServer()
	default:
		return fmt.Errorf("invalid cast mode %q; expected %q or %q", p.Mode, ModeDirect, ModeServer)
	}
}

func (p Provider) validateDirect(path string) error {
	if p.APIKey == "" {
		names := []string{"SPELL_LLM_API_KEY"}
		if p.APIKeyEnv != "" && p.APIKeyEnv != "SPELL_LLM_API_KEY" {
			names = append(names, p.APIKeyEnv)
		}
		return &MissingKeyError{EnvNames: names, Path: path}
	}
	if !validHTTPURL(p.BaseURL) {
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

func (p Provider) validateServer() error {
	if !validHTTPURL(p.ServerURL) {
		return fmt.Errorf("invalid cast server_url %q; set SPELL_CAST_SERVER_URL or provider.server_url", p.ServerURL)
	}
	if p.TimeoutSec <= 0 {
		return errors.New("provider timeout_seconds must be positive")
	}
	return nil
}

// validHTTPURL reports whether raw is an absolute http or https URL with a
// host component.
func validHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	return true
}

// Timeout returns the provider request timeout.
func (p Provider) Timeout() time.Duration {
	if p.TimeoutSec <= 0 {
		return DefaultTimeout
	}
	return time.Duration(p.TimeoutSec) * time.Second
}
