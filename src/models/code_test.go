package models

import (
	"testing"
	"time"
)

func TestCodeExpirationUsesFullPrecision(t *testing.T) {
	createdAt := time.Date(2026, time.December, 8, 13, 0, 0, 900_000_000, time.UTC)
	code := Code{CreatedAt: createdAt, ExpirationSeconds: 1}

	if code.IsExpired(createdAt.Add(999 * time.Millisecond)) {
		t.Fatal("code expired before its full one-second lifetime elapsed")
	}
	if !code.IsExpired(createdAt.Add(time.Second)) {
		t.Fatal("code should expire after its full one-second lifetime")
	}
}

func TestCodeExpirationSupportsLargeIntervals(t *testing.T) {
	createdAt := time.Now()
	code := Code{CreatedAt: createdAt, ExpirationSeconds: ^uint64(0)}

	if code.IsExpired(createdAt.Add(100 * 365 * 24 * time.Hour)) {
		t.Fatal("a maximum uint64 lifetime should not overflow into an expired state")
	}
}
