package services

import (
	"strconv"
	"testing"
)

func TestGenerateCode(t *testing.T) {
	for _, digits := range []int{1, 6, 32, 128} {
		t.Run(strconv.Itoa(digits), func(t *testing.T) {
			code, err := GenerateCode(digits)
			if err != nil {
				t.Fatalf("GenerateCode(%d): %v", digits, err)
			}
			if len(code) != digits {
				t.Fatalf("expected %d digits, got %d (%q)", digits, len(code), code)
			}
			for _, digit := range code {
				if digit < '0' || digit > '9' {
					t.Fatalf("generated non-decimal character %q", digit)
				}
			}
		})
	}
}

func TestGenerateCodeRejectsInvalidLength(t *testing.T) {
	for _, digits := range []int{0, -1, 129} {
		if _, err := GenerateCode(digits); err == nil {
			t.Errorf("GenerateCode(%d) expected an error", digits)
		}
	}
}

func TestGenerateToken(t *testing.T) {
	first, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	second, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}

	if len(first) != 64 {
		t.Fatalf("expected a 64-character hex token, got %d characters", len(first))
	}
	if first == second {
		t.Fatal("two generated tokens unexpectedly matched")
	}
}

func TestValidateCode(t *testing.T) {
	if !ValidateCode("001234", "001234") {
		t.Fatal("matching codes should validate")
	}
	if ValidateCode("001235", "001234") {
		t.Fatal("different codes should not validate")
	}
	if ValidateCode("1234", "001234") {
		t.Fatal("codes with different lengths should not validate")
	}
}
