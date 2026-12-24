package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// QuietEnabled reports whether quiet mode is enabled. The SPELL_QUIET
// environment variable overrides the config file: 1, true, yes, or on enables
// quiet mode; 0, false, no, or off disables it. A missing config file means
// quiet mode is off.
func QuietEnabled() (bool, error) {
	if raw := strings.ToLower(strings.TrimSpace(os.Getenv("SPELL_QUIET"))); raw != "" {
		switch raw {
		case "1", "true", "yes", "on":
			return true, nil
		case "0", "false", "no", "off":
			return false, nil
		default:
			return false, fmt.Errorf("SPELL_QUIET must be a boolean (1/0, true/false, yes/no, on/off), got %q", raw)
		}
	}
	path, err := ConfigPath()
	if err != nil {
		return false, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read config file %s: %w", path, err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return false, nil
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return false, fmt.Errorf("parse config file %s: %w", path, err)
	}
	return cfg.Quiet, nil
}

// SetQuiet persists quiet mode in the user config file while preserving
// existing provider settings and unknown top-level fields. The file is
// written atomically with 0600 permissions.
func SetQuiet(enabled bool) error {
	path, err := ConfigPath()
	if err != nil {
		return err
	}
	raw := map[string]json.RawMessage{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if strings.TrimSpace(string(data)) != "" {
			if err := json.Unmarshal(data, &raw); err != nil {
				return fmt.Errorf("parse config file %s: %w", path, err)
			}
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return fmt.Errorf("read config file %s: %w", path, err)
	}
	value, err := json.Marshal(enabled)
	if err != nil {
		return err
	}
	raw["quiet"] = value
	out, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".spell-config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary config file: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write config file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close config file: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("set config file permissions: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace config file %s: %w", path, err)
	}
	return nil
}
