package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckValidDirectoryWithoutMongoOrAdminToken(t *testing.T) {
	t.Setenv("MONGODB_URI", "")
	t.Setenv("CODEGEN_ADMIN_TOKEN", "")
	t.Setenv("CODEGEN_SMTP_HOST", "")
	t.Setenv("CODEGEN_TEMPLATES_DIR", "")

	cfgPath := filepath.Join(t.TempDir(), "missing-codegen.toml")
	t.Setenv("CODEGEN_CONFIG", cfgPath)

	report, err := runCheck([]string{"--templates", filepath.Join("testdata", "templates", "valid")})
	if err != nil {
		t.Fatalf("runCheck failed: %v\n%s", err, report)
	}
	if _, statErr := os.Stat(cfgPath); !os.IsNotExist(statErr) {
		t.Fatalf("check must not create %s", cfgPath)
	}
	if !strings.Contains(report, "1 services, 1 templates, 2 locales") {
		t.Fatalf("unexpected report:\n%s", report)
	}
}

func TestCheckBrokenDirectoryReportsOffendingFile(t *testing.T) {
	t.Setenv("CODEGEN_CONFIG", filepath.Join(t.TempDir(), "missing.toml"))
	t.Setenv("CODEGEN_SMTP_HOST", "")

	report, err := runCheck([]string{"--templates", filepath.Join("testdata", "templates", "invalid_sms")})
	if err == nil {
		t.Fatalf("expected error for broken templates directory, got:\n%s", report)
	}
	if !strings.Contains(report, "alpha.yaml") {
		t.Fatalf("expected offending file in report:\n%s", report)
	}
}

func TestCheckInvalidSMTPConfigFails(t *testing.T) {
	t.Setenv("CODEGEN_CONFIG", filepath.Join(t.TempDir(), "missing.toml"))
	t.Setenv("CODEGEN_TEMPLATES_DIR", "")
	t.Setenv("CODEGEN_SMTP_HOST", "smtp.example.com")
	t.Setenv("CODEGEN_SMTP_SECURITY", "none")
	t.Setenv("CODEGEN_SMTP_USERNAME", "user")
	t.Setenv("CODEGEN_SMTP_PASSWORD", "pass")
	t.Setenv("CODEGEN_SMTP_FROM_ADDRESS", "no-reply@example.com")

	_, err := runCheck(nil)
	if err == nil {
		t.Fatal("expected error when credentials are set with security=none")
	}
}
