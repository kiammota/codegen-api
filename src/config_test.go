package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadOrCreateConfigGeneratesDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "codegen.toml")

	cfg, created, err := loadOrCreateConfig(path)
	if err != nil {
		t.Fatalf("loadOrCreateConfig error: %v", err)
	}
	if !created {
		t.Fatal("expected created = true for missing file")
	}
	if cfg != defaultConfig() {
		t.Fatalf("got %+v, want %+v", cfg, defaultConfig())
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated file: %v", err)
	}
	if !strings.Contains(string(raw), "[limits]") {
		t.Fatalf("unexpected generated TOML:\n%s", string(raw))
	}
	if !strings.Contains(string(raw), "send_cooldown_seconds = 60") || !strings.Contains(string(raw), "send_max_per_recipient_per_hour = 5") {
		t.Fatalf("missing delivery limits in generated TOML:\n%s", string(raw))
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(stripTOMLComment(line))
		key, _, ok := strings.Cut(line, "=")
		if ok && (strings.TrimSpace(key) == "port" || strings.TrimSpace(key) == "addr" || strings.TrimSpace(key) == "address") {
			t.Fatalf("network binding must not be configured in TOML:\n%s", string(raw))
		}
	}

	// Second load should read existing file without recreating.
	cfg2, created2, err := loadOrCreateConfig(path)
	if err != nil {
		t.Fatalf("second load error: %v", err)
	}
	if created2 {
		t.Fatal("expected created = false on second load")
	}
	if cfg2 != cfg {
		t.Fatalf("got %+v, want %+v", cfg2, cfg)
	}
}

func TestParseCustomTOMLAndOverrides(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "codegen.toml")
	content := `
# Custom limits
[limits]
max_digits = 64 # inline comment
min_digits = 4
max_owner_length = 2_048
max_attempts = 3
default_expiration_seconds = 120
max_expiration_seconds = 86_400
send_cooldown_seconds = 30
send_max_per_recipient_per_hour = 10
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, created, err := loadOrCreateConfig(path)
	if err != nil {
		t.Fatalf("loadOrCreateConfig error: %v", err)
	}
	if created {
		t.Fatal("expected created = false")
	}
	if cfg.Limits.MaxDigits != 64 ||
		cfg.Limits.MinDigits != 4 ||
		cfg.Limits.MaxOwnerLength != 2048 ||
		cfg.Limits.MaxAttempts != 3 ||
		cfg.Limits.DefaultExpirationSeconds != 120 ||
		cfg.Limits.MaxExpirationSeconds != 86400 ||
		cfg.Limits.MaxBodyBytes != defaultConfig().Limits.MaxBodyBytes ||
		cfg.Limits.SendCooldownSeconds != 30 ||
		cfg.Limits.SendMaxPerRecipientPerHour != 10 {
		t.Fatalf("unexpected limits: %+v", cfg.Limits)
	}
}

func TestOldConfigWithoutDeliveryLimitsUsesDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "codegen.toml")
	content := `
[limits]
max_digits = 32
min_digits = 6
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, created, err := loadOrCreateConfig(path)
	if err != nil {
		t.Fatalf("loadOrCreateConfig error: %v", err)
	}
	if created {
		t.Fatal("expected created = false")
	}
	if cfg.Limits.SendCooldownSeconds != 60 || cfg.Limits.SendMaxPerRecipientPerHour != 5 {
		t.Fatalf("expected default delivery limits, got %+v", cfg.Limits)
	}
}

func TestInvalidTOMLRejected(t *testing.T) {
	cases := []string{
		"[server]\nport = 3060\n",
		"[limits]\nport = 3060\n",
		"[limits]\nmax_digits = 0\n",
		"[limits]\nmin_digits = 0\n",
		"[limits]\nmax_digits = 5\nmin_digits = 6\n",
		"[limits]\nmax_attempts = 0\n",
		"[limits]\ndefault_expiration_seconds = 500\nmax_expiration_seconds = 100\n",
		"[limits]\nmax_digits = abc\n",
		"[limits]\nsend_cooldown_seconds = 0\n",
		"[limits]\nsend_max_per_recipient_per_hour = 0\n",
	}
	for _, body := range cases {
		dir := t.TempDir()
		path := filepath.Join(dir, "codegen.toml")
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := loadOrCreateConfig(path); err == nil {
			t.Fatalf("expected error for TOML:\n%s", body)
		}
	}
}

func TestResolveConfigPathEnvOverride(t *testing.T) {
	t.Setenv("CODEGEN_CONFIG", "/tmp/custom-codegen.toml")
	p, err := resolveConfigPath()
	if err != nil {
		t.Fatalf("resolveConfigPath error: %v", err)
	}
	if p != "/tmp/custom-codegen.toml" {
		t.Fatalf("got %q, want /tmp/custom-codegen.toml", p)
	}
}
