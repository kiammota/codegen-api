package services

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// GenerateToken creates a 256-bit opaque bearer token encoded as hexadecimal.
func GenerateToken() (string, error) {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", fmt.Errorf("generate access token: %w", err)
	}

	return hex.EncodeToString(token[:]), nil
}
