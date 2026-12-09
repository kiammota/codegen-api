package main

import (
	"crypto/rand"
	"fmt"
	"math/big"
)

// generateCode returns a random numeric string with exactly `digits` digits
// (leading zeros allowed). It uses crypto/rand, one digit at a time, so every
// digit is uniform with no modulo bias.
func generateCode(digits, maxDigits int) (string, error) {
	if digits < 1 || digits > maxDigits {
		return "", fmt.Errorf("digits must be between 1 and %d", maxDigits)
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
