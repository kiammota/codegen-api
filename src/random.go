package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
)

var secureRandom io.Reader = rand.Reader

func generateServiceKey() (plain, hash string, err error) {
	buf := make([]byte, 32)
	if _, err = io.ReadFull(secureRandom, buf); err != nil {
		return "", "", err
	}
	plain = "cg_live_" + base64.RawURLEncoding.EncodeToString(buf)
	digest := sha256.Sum256([]byte(plain))
	return plain, base64.RawURLEncoding.EncodeToString(digest[:]), nil
}

func hashServiceKey(key string) string {
	digest := sha256.Sum256([]byte(key))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}
