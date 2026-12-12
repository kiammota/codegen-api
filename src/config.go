package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Limits holds all configurable validation and payload limits loaded from codegen.toml.
// Network binding (port/address) is intentionally configured via CODEGEN_ADDR, not TOML.
type Limits struct {
	MaxDigits                  int
	MinDigits                  int
	MaxOwnerLength             int
	MaxAttempts                int
	DefaultExpirationSeconds   int
	MaxExpirationSeconds       int
	MaxBodyBytes               int64
	SendCooldownSeconds        int
	SendMaxPerRecipientPerHour int
}

// Config represents the contents of codegen.toml.
type Config struct {
	Limits Limits
}

func defaultConfig() Config {
	return Config{
		Limits: Limits{
			MaxDigits:                  128,
			MinDigits:                  6,
			MaxOwnerLength:             4096,
			MaxAttempts:                5,
			DefaultExpirationSeconds:   300,
			MaxExpirationSeconds:       30 * 24 * 3600, // 2592000 (30 days)
			MaxBodyBytes:               1 << 20,        // 1048576 (1 MiB)
			SendCooldownSeconds:        60,
			SendMaxPerRecipientPerHour: 5,
		},
	}
}

func (c Config) validate() error {
	l := c.Limits
	if l.MaxDigits < 1 {
		return errors.New("limits.max_digits must be >= 1")
	}
	if l.MinDigits < 1 || l.MinDigits > l.MaxDigits {
		return errors.New("limits.min_digits must be between 1 and limits.max_digits")
	}
	if l.MaxOwnerLength < 1 {
		return errors.New("limits.max_owner_length must be >= 1")
	}
	if l.MaxAttempts < 1 {
		return errors.New("limits.max_attempts must be >= 1")
	}
	if l.DefaultExpirationSeconds < 1 {
		return errors.New("limits.default_expiration_seconds must be >= 1")
	}
	if l.MaxExpirationSeconds < l.DefaultExpirationSeconds {
		return errors.New("limits.max_expiration_seconds must be >= limits.default_expiration_seconds")
	}
	if l.MaxBodyBytes < 64 {
		return errors.New("limits.max_body_bytes must be >= 64")
	}
	if l.SendCooldownSeconds < 1 {
		return errors.New("limits.send_cooldown_seconds must be >= 1")
	}
	if l.SendMaxPerRecipientPerHour < 1 {
		return errors.New("limits.send_max_per_recipient_per_hour must be >= 1")
	}
	return nil
}

// resolveConfigPath returns CODEGEN_CONFIG if set, otherwise <UserConfigDir>/codegen.toml
// (e.g. ~/.config/codegen.toml on Linux, %AppData%\codegen.toml on Windows).
func resolveConfigPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv("CODEGEN_CONFIG")); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(dir, "codegen.toml"), nil
}

// loadConfigReadOnly reads and validates the TOML config at path without creating it if missing.
func loadConfigReadOnly(path string) (cfg Config, exists bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return defaultConfig(), false, nil
		}
		return Config{}, false, fmt.Errorf("read config %q: %w", path, err)
	}
	cfg, err = parseConfigTOML(data)
	if err != nil {
		return Config{}, true, fmt.Errorf("parse config %q: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return Config{}, true, fmt.Errorf("invalid config %q: %w", path, err)
	}
	return cfg, true, nil
}

// loadOrCreateConfig reads the TOML config at path, or auto-generates it with defaults if missing.
func loadOrCreateConfig(path string) (cfg Config, created bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return Config{}, false, fmt.Errorf("read config %q: %w", path, err)
		}
		cfg = defaultConfig()
		if err := writeDefaultConfig(path, cfg); err != nil {
			return Config{}, false, err
		}
		return cfg, true, nil
	}

	cfg, err = parseConfigTOML(data)
	if err != nil {
		return Config{}, false, fmt.Errorf("parse config %q: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return Config{}, false, fmt.Errorf("invalid config %q: %w", path, err)
	}
	return cfg, false, nil
}

func writeDefaultConfig(path string, cfg Config) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create config directory %q: %w", dir, err)
	}

	content := renderConfigTOML(cfg)
	tmp, err := os.CreateTemp(dir, ".codegen.toml.*")
	if err != nil {
		return fmt.Errorf("create temp config in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp config %q: %w", tmpName, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp config %q: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config %q: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("save config %q: %w", path, err)
	}
	cleanup = false
	return nil
}

func renderConfigTOML(cfg Config) string {
	l := cfg.Limits
	return fmt.Sprintf(`# Codegen API configuration (auto-generated)
# Only operational limits belong here. HTTP bind address uses CODEGEN_ADDR.

[limits]
max_digits = %d
min_digits = %d
max_owner_length = %d
max_attempts = %d
default_expiration_seconds = %d
max_expiration_seconds = %d
max_body_bytes = %d
send_cooldown_seconds = %d
send_max_per_recipient_per_hour = %d
`,
		l.MaxDigits,
		l.MinDigits,
		l.MaxOwnerLength,
		l.MaxAttempts,
		l.DefaultExpirationSeconds,
		l.MaxExpirationSeconds,
		l.MaxBodyBytes,
		l.SendCooldownSeconds,
		l.SendMaxPerRecipientPerHour,
	)
}

func parseConfigTOML(data []byte) (Config, error) {
	cfg := defaultConfig()
	scanner := bufio.NewScanner(bytes.NewReader(data))
	section := ""
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		line := stripTOMLComment(scanner.Text())
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			sec := strings.TrimSpace(line[1 : len(line)-1])
			if sec != "limits" {
				return Config{}, fmt.Errorf("line %d: unknown section [%s] (only [limits] is supported)", lineNum, sec)
			}
			section = sec
			continue
		}

		if section != "" && section != "limits" {
			return Config{}, fmt.Errorf("line %d: unexpected section %q", lineNum, section)
		}

		key, rawVal, ok := strings.Cut(line, "=")
		if !ok {
			return Config{}, fmt.Errorf("line %d: expected key = value", lineNum)
		}
		key = strings.TrimSpace(key)
		rawVal = strings.TrimSpace(rawVal)
		if key == "" || rawVal == "" {
			return Config{}, fmt.Errorf("line %d: empty key or value", lineNum)
		}

		val, err := parseTOMLInt(rawVal)
		if err != nil {
			return Config{}, fmt.Errorf("line %d: %s: %w", lineNum, key, err)
		}

		switch key {
		case "max_digits":
			cfg.Limits.MaxDigits = int(val)
		case "min_digits":
			cfg.Limits.MinDigits = int(val)
		case "max_owner_length":
			cfg.Limits.MaxOwnerLength = int(val)
		case "max_attempts":
			cfg.Limits.MaxAttempts = int(val)
		case "default_expiration_seconds":
			cfg.Limits.DefaultExpirationSeconds = int(val)
		case "max_expiration_seconds":
			cfg.Limits.MaxExpirationSeconds = int(val)
		case "max_body_bytes":
			cfg.Limits.MaxBodyBytes = val
		case "send_cooldown_seconds":
			cfg.Limits.SendCooldownSeconds = int(val)
		case "send_max_per_recipient_per_hour":
			cfg.Limits.SendMaxPerRecipientPerHour = int(val)
		default:
			return Config{}, fmt.Errorf("line %d: unknown key %q", lineNum, key)
		}
	}

	if err := scanner.Err(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func stripTOMLComment(line string) string {
	if idx := strings.IndexByte(line, '#'); idx >= 0 {
		return line[:idx]
	}
	return line
}

func parseTOMLInt(raw string) (int64, error) {
	cleaned := strings.ReplaceAll(raw, "_", "")
	return strconv.ParseInt(cleaned, 10, 64)
}
