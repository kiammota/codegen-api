package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadTemplatesValidAndLocaleFallback(t *testing.T) {
	cat, err := loadTemplatesDir(filepath.Join("testdata", "templates", "valid"))
	if err != nil {
		t.Fatalf("loadTemplatesDir failed: %v", err)
	}
	if st := cat.stats(); st.Services != 1 || st.Templates != 1 || st.Locales != 2 {
		t.Fatalf("unexpected stats: %+v", st)
	}

	tmpl, locale, entry, err := cat.resolve("alpha", "login", "fr-FR")
	if err != nil {
		t.Fatalf("resolve fallback failed: %v", err)
	}
	if locale != "pt-BR" {
		t.Fatalf("fallback locale = %q, want pt-BR", locale)
	}
	fromName, subject, text, err := tmpl.render(entry, map[string]string{
		"name":               "Maria",
		"code":               "123456",
		"expires_in_minutes": "5",
		"expires_at":         "2026-12-12T00:00:00Z",
		"service":            "alpha",
	})
	if err != nil {
		t.Fatalf("render failed: %v", err)
	}
	if fromName != "Alpha" || subject != "Seu código de acesso" || !strings.Contains(text, "123456") || !strings.Contains(text, "Maria") {
		t.Fatalf("unexpected render output: from=%q subj=%q text=%q", fromName, subject, text)
	}
}

func TestLoadTemplatesRejectsUnknownSMSKey(t *testing.T) {
	_, err := loadTemplatesDir(filepath.Join("testdata", "templates", "invalid_sms"))
	if err == nil || !strings.Contains(err.Error(), "alpha.yaml") {
		t.Fatalf("expected error naming alpha.yaml, got %v", err)
	}
}

func TestLoadTemplatesValidationErrors(t *testing.T) {
	cases := []struct {
		name     string
		filename string
		content  string
	}{
		{
			name:     "service_mismatch",
			filename: "alpha.yaml",
			content: `service: beta
default_locale: en
templates:
  login:
    email:
      en:
        from_name: Beta
        subject: Code
        text: "Code: {{.code}}"
`,
		},
		{
			name:     "missing_code_reference",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: en
templates:
  login:
    email:
      en:
        from_name: Alpha
        subject: Code
        text: "Hello world"
`,
		},
		{
			name:     "undeclared_variable",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: en
templates:
  login:
    variables: [name]
    email:
      en:
        from_name: Alpha
        subject: Code
        text: "Hello {{.other}}, code {{.code}}"
`,
		},
		{
			name:     "reserved_variable_declared",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: en
templates:
  login:
    variables: [code]
    email:
      en:
        from_name: Alpha
        subject: Code
        text: "Code {{.code}}"
`,
		},
		{
			name:     "newline_in_subject",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: en
templates:
  login:
    email:
      en:
        from_name: Alpha
        subject: "Line1\nLine2"
        text: "Code {{.code}}"
`,
		},
		{
			name:     "conditional_skips_code",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: en
templates:
  login:
    email:
      en:
        from_name: Alpha
        subject: Code
        text: "{{if false}}{{.code}}{{end}}no code"
`,
		},
		{
			name:     "missing_default_locale_in_template",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: pt-BR
templates:
  login:
    email:
      en:
        from_name: Alpha
        subject: Code
        text: "Code {{.code}}"
`,
		},
		{
			name:     "invalid_locale_tag",
			filename: "alpha.yaml",
			content: `service: alpha
default_locale: en_US
templates:
  login:
    email:
      en_US:
        from_name: Alpha
        subject: Code
        text: "Code {{.code}}"
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, tc.filename)
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := loadTemplatesDir(dir)
			if err == nil || !strings.Contains(err.Error(), tc.filename) {
				t.Fatalf("expected error naming %s, got %v", tc.filename, err)
			}
		})
	}
}

func TestLoadTemplatesDuplicateAndOversizeAndNonRegular(t *testing.T) {
	t.Run("duplicate_yaml_and_yml", func(t *testing.T) {
		dir := t.TempDir()
		valid := "service: alpha\ndefault_locale: en\ntemplates:\n  login:\n    email:\n      en:\n        from_name: A\n        subject: S\n        text: \"{{.code}}\"\n"
		if err := os.WriteFile(filepath.Join(dir, "alpha.yaml"), []byte(valid), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "alpha.yml"), []byte(valid), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := loadTemplatesDir(dir)
		if err == nil || !strings.Contains(err.Error(), "alpha.yml") {
			t.Fatalf("expected duplicate error naming alpha.yml, got %v", err)
		}
	})

	t.Run("oversize_file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "alpha.yaml")
		big := make([]byte, maxTemplateFileBytes+1)
		for i := range big {
			big[i] = 'a'
		}
		if err := os.WriteFile(path, big, 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := loadTemplatesDir(dir)
		if err == nil || !strings.Contains(err.Error(), "alpha.yaml") {
			t.Fatalf("expected oversize error naming alpha.yaml, got %v", err)
		}
	})

	t.Run("directory_named_yaml", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "alpha.yaml"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := loadTemplatesDir(dir)
		if err == nil || !strings.Contains(err.Error(), "alpha.yaml") {
			t.Fatalf("expected non-regular file error naming alpha.yaml, got %v", err)
		}
	})
}

func TestExampleDistIgnoredAndLoadsWhenRenamed(t *testing.T) {
	dir := t.TempDir()
	distBytes, err := os.ReadFile(filepath.Join("..", "templates", "example.yaml.dist"))
	if err != nil {
		t.Fatalf("read example.yaml.dist: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "example.yaml.dist"), distBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitkeep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	cat, err := loadTemplatesDir(dir)
	if err != nil {
		t.Fatalf("loadTemplatesDir with dist failed: %v", err)
	}
	if st := cat.stats(); st.Services != 0 {
		t.Fatalf("expected example.yaml.dist to be ignored, got %+v", st)
	}

	if err := os.WriteFile(filepath.Join(dir, "gavion.yaml"), distBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	cat, err = loadTemplatesDir(dir)
	if err != nil {
		t.Fatalf("loadTemplatesDir with gavion.yaml failed: %v", err)
	}
	if st := cat.stats(); st.Services != 1 || st.Templates != 1 || st.Locales != 2 {
		t.Fatalf("unexpected stats for gavion.yaml: %+v", st)
	}
}
