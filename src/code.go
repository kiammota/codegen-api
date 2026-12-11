package main

import (
	"crypto/rand"
	"fmt"
	"math/big"
)

// generateCode returns a random numeric string with exactly `digits` digits
// (leading zeros allowed). It uses crypto/rand, one digit at a time, so every
// digit is uniform with no modulo bias.
func generateCode(digits, minDigits, maxDigits int) (string, error) {
	if digits < minDigits || digits > maxDigits {
		return "", fmt.Errorf("digits must be between %d and %d", minDigits, maxDigits)
	}
	out := make([]byte, digits)
	ten := big.NewInt(10)
	for i := range out {
		n, err := rand.Int(rand.Reader, ten)
		if err != nil {
			return "", err
		}
		out[i] = '0' + byte(n.Int64())
	}
	return string(out), nil
}
