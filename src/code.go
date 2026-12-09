package main

import (
	"crypto/rand"
	"errors"
	"math/big"
)

const maxDigits = 128

// generateCode returns a random numeric string with exactly `digits` digits
// (leading zeros allowed). It uses crypto/rand, one digit at a time, so every
// digit is uniform with no modulo bias.
func generateCode(digits int) (string, error) {
	if digits < 1 || digits > maxDigits {
		return "", errors.New("digits must be between 1 and 128")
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
