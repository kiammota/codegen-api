package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

type codeGenerator func(digits, minDigits, maxDigits int) (string, error)

type server struct {
	store        Store
	limits       Limits
	now          func() time.Time
	generateCode codeGenerator
	logger       *slog.Logger
}

func newServer(store Store, limits Limits, apiToken string) http.Handler {
	return newServerWithGenerator(store, limits, apiToken, generateCode)
}

func newServerWithGenerator(store Store, limits Limits, apiToken string, generator codeGenerator) http.Handler {
	s := &server{
		store:        store,
		limits:       limits,
		now:          time.Now,
		generateCode: generator,
		logger:       slog.Default(),
	}
	metrics := newRequestMetrics()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /codegen", s.health)
	mux.HandleFunc("POST /codegen", s.create)
	mux.HandleFunc("POST /codegen/raw", s.raw)
	mux.HandleFunc("POST /codegen/validate", s.validate)
	mux.HandleFunc("DELETE /codegen/{owner}", s.remove)
	mux.Handle("GET /metrics", metrics)
	return withMiddleware(withAuth(mux, apiToken), s.logger, metrics)
}

func withAuth(next http.Handler, apiToken string) http.Handler {
	expected := sha256.Sum256([]byte(apiToken))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Keep health probes accessible to the orchestrator. All operational
		// endpoints, including metrics, require the service token.
		if r.Method == http.MethodGet && r.URL.Path == "/codegen" {
			next.ServeHTTP(w, r)
			return
		}

		const bearerPrefix = "Bearer "
		header := r.Header.Get("Authorization")
		provided := ""
		if strings.HasPrefix(header, bearerPrefix) {
			provided = strings.TrimSpace(strings.TrimPrefix(header, bearerPrefix))
		}
		actual := sha256.Sum256([]byte(provided))
		if subtle.ConstantTimeCompare(expected[:], actual[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.wroteHeader {
		return
	}
	r.status = code
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(p)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func withMiddleware(next http.Handler, logger *slog.Logger, metrics *requestMetrics) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		// A scrape must not report itself as an in-flight application request.
		// Otherwise every GET /metrics response would necessarily expose a gauge
		// value of at least one.
		trackInFlight := !(r.Method == http.MethodGet && r.URL.Path == "/metrics")
		if trackInFlight {
			metrics.begin()
		}
		defer func() {
			if recovered := recover(); recovered != nil {
				logger.Error("http handler panic", "error", recovered, "stack", string(debug.Stack()))
				if !rec.wroteHeader {
					writeError(rec, http.StatusInternalServerError, "internal server error")
				}
			}
			duration := time.Since(start)
			route := routeLabel(r)
			metrics.observe(r.Method, route, rec.status, duration, trackInFlight)
			logger.Info("http request",
				"method", r.Method,
				"route", route,
				"status", rec.status,
				"duration_ms", duration.Seconds()*1000,
			)
		}()

		next.ServeHTTP(rec, r)
	})
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		s.logger.Error("health check failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// POST /codegen/raw  {"digits": 6}  ->  {"code": "084291"}
// Generates a code and returns it. Nothing is stored.
func (s *server) raw(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Digits int `json:"digits"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	if !s.validDigits(w, req.Digits) {
		return
	}
	code, err := s.generateCode(req.Digits, s.limits.MinDigits, s.limits.MaxDigits)
	if err != nil {
		s.logger.Error("code generation failed", "operation", "raw", "error", err)
		writeError(w, http.StatusInternalServerError, "code generation failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"code": code})
}

// POST /codegen  {"owner": "user-123", "digits": 6, "expiration_seconds": 300}
// Generates a code for the owner. If the owner already has one, it is replaced.
func (s *server) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Owner             string `json:"owner"`
		Digits            int    `json:"digits"`
		ExpirationSeconds *int   `json:"expiration_seconds"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	if req.Owner == "" || len(req.Owner) > s.limits.MaxOwnerLength {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("owner is required (max %d characters)", s.limits.MaxOwnerLength))
		return
	}
	if !s.validDigits(w, req.Digits) {
		return
	}

	exp := s.limits.DefaultExpirationSeconds
	if req.ExpirationSeconds != nil {
		exp = *req.ExpirationSeconds
		if exp < 1 || exp > s.limits.MaxExpirationSeconds {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("expiration_seconds must be between 1 and %d", s.limits.MaxExpirationSeconds))
			return
		}
	}

	code, err := s.generateCode(req.Digits, s.limits.MinDigits, s.limits.MaxDigits)
	if err != nil {
		s.logger.Error("code generation failed", "operation", "create", "error", err)
		writeError(w, http.StatusInternalServerError, "code generation failed")
		return
	}
	expiresAt := s.now().UTC().Add(time.Duration(exp) * time.Second)
	if err := s.store.Put(r.Context(), Code{Owner: req.Owner, Code: code, ExpiresAt: expiresAt}); err != nil {
		s.logger.Error("storage operation failed", "operation", "put", "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"owner":      req.Owner,
		"code":       code,
		"expires_at": expiresAt,
	})
}

// POST /codegen/validate  {"owner": "user-123", "code": "084291"}  ->  {"valid": true}
// A correct code is consumed: it cannot be validated a second time.
func (s *server) validate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Owner string `json:"owner"`
		Code  string `json:"code"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	if req.Owner == "" || req.Code == "" {
		writeError(w, http.StatusBadRequest, "owner and code are required")
		return
	}
	if len(req.Owner) > s.limits.MaxOwnerLength || len(req.Code) < s.limits.MinDigits || len(req.Code) > s.limits.MaxDigits {
		writeError(w, http.StatusBadRequest, "owner or code is outside configured limits")
		return
	}

	valid, err := s.store.Validate(r.Context(), req.Owner, req.Code, s.now().UTC(), s.limits.MaxAttempts)
	if err != nil {
		s.logger.Error("storage operation failed", "operation", "validate", "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"valid": valid})
}

// DELETE /codegen/{owner}  -> 204, or 404 if the owner has no code.
func (s *server) remove(w http.ResponseWriter, r *http.Request) {
	owner := r.PathValue("owner")
	if owner == "" || len(owner) > s.limits.MaxOwnerLength {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("owner is required (max %d characters)", s.limits.MaxOwnerLength))
		return
	}
	found, err := s.store.Delete(r.Context(), owner)
	if err != nil {
		s.logger.Error("storage operation failed", "operation", "delete", "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "code not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) validDigits(w http.ResponseWriter, digits int) bool {
	if digits < s.limits.MinDigits || digits > s.limits.MaxDigits {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("digits must be between %d and %d", s.limits.MinDigits, s.limits.MaxDigits))
		return false
	}
	return true
}

func (s *server) readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, s.limits.MaxBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("response encoding failed", "error", err)
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
