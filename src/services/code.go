package services

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
)

// GenerateCode returns a uniformly distributed decimal code with exactly digits
// characters. Rejection sampling avoids the modulo bias introduced by b % 10.
func GenerateCode(digits int) (string, error) {
	if digits < 1 || digits > 128 {
		return "", fmt.Errorf("digits must be between 1 and 128")
	}

	code := make([]byte, digits)
	for written := 0; written < digits; {
		var random [64]byte
		if _, err := rand.Read(random[:]); err != nil {
			return "", fmt.Errorf("generate random code: %w", err)
		}

		for _, value := range random {
			if value >= 250 {
				continue
			}

			code[written] = '0' + value%10
			written++
			if written == digits {
				break
			}
		}
	}

	return string(code), nil
}

// ValidateCode compares two codes without data-dependent early exits.
func ValidateCode(provided, expected string) bool {
	return len(provided) == len(expected) &&
		subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}
