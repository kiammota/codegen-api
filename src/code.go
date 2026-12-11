package main

import (
	"crypto/rand"
	"fmt"
	"math/big"
)

// generateCode returns a cryptographically random decimal string. Leading zeros are valid.
func generateCode(digits, minDigits, maxDigits int) (string, error) {
	if digits < minDigits || digits > maxDigits {
		return "", fmt.Errorf("digits must be between %d and %d", minDigits, maxDigits)
	}
	out := make([]byte, digits)
	ten := big.NewInt(10)
	for i := range out {
		n, err := rand.Int(secureRandom, ten)
		if err != nil {
			return "", err
		}
		out[i] = '0' + byte(n.Int64())
	}
	return string(out), nil
}
