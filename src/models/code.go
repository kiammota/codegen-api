package models

import "time"

// Code is a generated code with an expiration interval measured from CreatedAt.
// Token is stored in MongoDB but is deliberately excluded from JSON responses.
type Code struct {
	Token             string    `json:"-" bson:"token"`
	Code              string    `json:"code" bson:"code"`
	Owner             string    `json:"owner" bson:"owner"`
	CreatedAt         time.Time `json:"created_at" bson:"created_at"`
	ExpirationSeconds uint64    `json:"expiration_seconds" bson:"expiration_seconds"`
	ExpiresAt         time.Time `json:"expires_at" bson:"expires_at"`
}

// IsExpired reports whether the configured interval has elapsed. It compares
// seconds and nanoseconds separately so it also works for uint64-sized TTLs
// without overflowing time.Duration.
func (c Code) IsExpired(now time.Time) bool {
	elapsedSeconds := now.Unix() - c.CreatedAt.Unix()
	if elapsedSeconds < 0 {
		return false
	}

	elapsed := uint64(elapsedSeconds)
	if elapsed > c.ExpirationSeconds {
		return true
	}
	if elapsed < c.ExpirationSeconds {
		return false
	}

	return now.Nanosecond() >= c.CreatedAt.Nanosecond()
}
