package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxTemplateVariables     = 20
	maxTemplateVariableChars = 256
)

func (s *server) sendEmail(w http.ResponseWriter, r *http.Request) {
	if s.sender == nil {
		writeError(w, http.StatusServiceUnavailable, "email delivery not configured")
		return
	}

	var req struct {
		Owner             string            `json:"owner"`
		To                string            `json:"to"`
		Digits            int               `json:"digits"`
		ExpirationSeconds *int              `json:"expiration_seconds,omitempty"`
		Template          string            `json:"template"`
		Locale            string            `json:"locale,omitempty"`
		Variables         map[string]string `json:"variables"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}

	owner, errMsg := validateOwner(req.Owner, s.limits.MaxOwnerLength)
	if errMsg != "" {
		writeError(w, http.StatusBadRequest, errMsg)
		return
	}
	if errMsg := validateDigits(req.Digits, s.limits.MinDigits, s.limits.MaxDigits); errMsg != "" {
		writeError(w, http.StatusBadRequest, errMsg)
		return
	}
	expiration, errMsg := validateExpiration(req.ExpirationSeconds, s.limits.DefaultExpirationSeconds, s.limits.MaxExpirationSeconds)
	if errMsg != "" {
		writeError(w, http.StatusBadRequest, errMsg)
		return
	}
	to, err := validateEmailAddress(req.To)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !templateNamePattern.MatchString(req.Template) {
		writeError(w, http.StatusBadRequest, "invalid template name")
		return
	}
	if req.Locale != "" && !localeTagPattern.MatchString(req.Locale) {
		writeError(w, http.StatusBadRequest, "invalid locale")
		return
	}
	if len(req.Variables) > maxTemplateVariables {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("variables must not exceed %d entries", maxTemplateVariables))
		return
	}
	for k, v := range req.Variables {
		if _, isReserved := reservedTemplateVars[k]; isReserved {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("variable %q is reserved", k))
			return
		}
		if hasControlChar(v) || utf8.RuneCountInString(v) > maxTemplateVariableChars {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("variable %q exceeds %d characters or contains control characters", k, maxTemplateVariableChars))
			return
		}
	}

	service := serviceFromContext(r.Context())
	tmpl, chosenLocale, localeEntry, err := s.templates.resolve(service, req.Template, req.Locale)
	if err != nil {
		if errors.Is(err, ErrTemplateNotFound) {
			writeError(w, http.StatusNotFound, "template not found")
			return
		}
		if errors.Is(err, ErrLocaleNotAvailable) {
			writeError(w, http.StatusBadRequest, "locale not available")
			return
		}
		writeError(w, http.StatusInternalServerError, "template resolution failed")
		return
	}

	for k := range req.Variables {
		if _, declared := tmpl.variables[k]; !declared {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("undeclared variable %q", k))
			return
		}
	}
	for k := range tmpl.variables {
		if _, ok := req.Variables[k]; !ok {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("missing required variable %q", k))
			return
		}
	}

	code, err := generateCode(req.Digits, s.limits.MinDigits, s.limits.MaxDigits)
	if err != nil {
		slog.Error("code generation failed", "operation", "send_email", "service", service, "error", err)
		writeError(w, http.StatusInternalServerError, "code generation failed")
		return
	}

	now := s.now().UTC()
	expiresAt := now.Add(time.Duration(expiration) * time.Second)
	expiresInMinutes := (expiration + 59) / 60

	renderData := make(map[string]string, len(req.Variables)+len(reservedTemplateVars))
	for k, v := range req.Variables {
		renderData[k] = v
	}
	renderData["code"] = code
	renderData["expires_in_minutes"] = strconv.Itoa(expiresInMinutes)
	renderData["expires_at"] = expiresAt.UTC().Format(time.RFC3339)
	renderData["service"] = service

	fromName, subject, text, err := tmpl.render(localeEntry, renderData)
	if err != nil {
		slog.Error("template rendering failed", "service", service, "template", req.Template, "locale", chosenLocale, "error", err)
		writeError(w, http.StatusBadRequest, "template rendering failed")
		return
	}

	start := time.Now()
	maskedTo := maskEmail(to)
	cdKey := "cd:" + service + ":" + owner + ":email"
	cooldown := time.Duration(s.limits.SendCooldownSeconds) * time.Second

	ok, retryAfter, err := s.store.AcquireSendSlot(r.Context(), cdKey, now, cooldown)
	if err != nil {
		slog.Error("send cooldown check failed", "service", service, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if !ok {
		retrySec := int(math.Ceil(retryAfter.Seconds()))
		if retrySec < 1 {
			retrySec = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		s.metrics.recordDelivery("email", service, "limited")
		slog.Info("email delivery", "service", service, "template", req.Template, "locale", chosenLocale, "to", maskedTo, "result", "limited", "duration_ms", float64(time.Since(start).Microseconds())/1000)
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "send cooldown active", "retry_after_seconds": retrySec})
		return
	}

	addrDigest := sha256.Sum256([]byte(service + "\x00" + strings.ToLower(to)))
	hourBucket := now.UTC().Truncate(time.Hour).Unix()
	rcKey := fmt.Sprintf("rc:%s:%s:%d", service, hex.EncodeToString(addrDigest[:]), hourBucket)
	allowed, err := s.store.AllowRecipient(r.Context(), rcKey, now, time.Hour, s.limits.SendMaxPerRecipientPerHour)
	if err != nil {
		_ = s.store.ReleaseSendSlot(r.Context(), cdKey, now)
		slog.Error("recipient limit check failed", "service", service, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if !allowed {
		_ = s.store.ReleaseSendSlot(r.Context(), cdKey, now)
		nextHour := now.UTC().Truncate(time.Hour).Add(time.Hour)
		retrySec := int(math.Ceil(nextHour.Sub(now.UTC()).Seconds()))
		if retrySec < 1 {
			retrySec = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		s.metrics.recordDelivery("email", service, "limited")
		slog.Info("email delivery", "service", service, "template", req.Template, "locale", chosenLocale, "to", maskedTo, "result", "limited", "duration_ms", float64(time.Since(start).Microseconds())/1000)
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "recipient hourly limit exceeded", "retry_after_seconds": retrySec})
		return
	}

	gen, err := s.store.PutWithGeneration(r.Context(), Code{
		Service:   service,
		Owner:     owner,
		Code:      code,
		ExpiresAt: expiresAt,
	})
	if err != nil {
		_ = s.store.ReleaseSendSlot(r.Context(), cdKey, now)
		slog.Error("code storage failed", "operation", "send_email", "service", service, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}

	err = s.sender.Send(r.Context(), Message{
		To:       to,
		FromName: fromName,
		Subject:  subject,
		Text:     text,
	})
	if err != nil {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
		defer cancel()
		_, _ = s.store.DeleteGeneration(rollbackCtx, service, owner, gen)
		_ = s.store.ReleaseSendSlot(rollbackCtx, cdKey, now)

		s.metrics.recordDelivery("email", service, "failed")
		slog.Error("email delivery failed", "service", service, "template", req.Template, "locale", chosenLocale, "to", maskedTo, "result", "failed", "duration_ms", float64(time.Since(start).Microseconds())/1000, "error", err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"service": service,
			"owner":   owner,
			"channel": "email",
			"sent":    false,
			"error":   "email delivery failed",
		})
		return
	}

	s.metrics.recordDelivery("email", service, "sent")
	slog.Info("email delivery", "service", service, "template", req.Template, "locale", chosenLocale, "to", maskedTo, "result", "sent", "duration_ms", float64(time.Since(start).Microseconds())/1000)
	writeJSON(w, http.StatusOK, map[string]any{
		"service":    service,
		"owner":      owner,
		"channel":    "email",
		"sent":       true,
		"expires_at": expiresAt,
	})
}
