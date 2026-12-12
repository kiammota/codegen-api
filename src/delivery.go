package main

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"unicode/utf8"
)

var (
	ErrEmailNotConfigured = errors.New("email delivery not configured")
	ErrTemplateNotFound   = errors.New("template not found")
	ErrLocaleNotAvailable = errors.New("locale not available")
)

// Message represents a rendered plain-text email ready for delivery.
type Message struct {
	To       string
	FromName string
	Subject  string
	Text     string
}

// Sender delivers rendered email messages.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

func maskEmail(addr string) string {
	local, domain, ok := strings.Cut(addr, "@")
	if !ok || local == "" || domain == "" {
		return "***"
	}
	r, _ := utf8.DecodeRuneInString(local)
	if r == utf8.RuneError {
		return "***@" + domain
	}
	return string(r) + "***@" + domain
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func validateEmailAddress(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 254 || hasControlChar(trimmed) {
		return "", errors.New("invalid email address")
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil {
		return "", errors.New("invalid email address")
	}
	if addr.Name != "" || addr.Address != trimmed {
		return "", errors.New("email address must not include a display name or extra formatting")
	}
	_, domain, ok := strings.Cut(addr.Address, "@")
	if !ok || domain == "" || !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", errors.New("email domain must contain a dot")
	}
	return addr.Address, nil
}
