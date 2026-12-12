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
	"regexp"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
)

const serviceContextKey contextKey = "codegen-service"

type contextKey string

type server struct {
	store      Store
	limits     Limits
	adminToken string
	now        func() time.Time
	metrics    *requestMetrics
	templates  *templateCatalog
	sender     Sender
}

var serviceNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)

func newServer(store Store, limits Limits, adminToken string) http.Handler {
	return newServerWithEmail(store, limits, adminToken, nil, nil)
}

func newServerWithEmail(store Store, limits Limits, adminToken string, templates *templateCatalog, sender Sender) http.Handler {
	s := &server{
		store:      store,
		limits:     limits,
		adminToken: adminToken,
		now:        time.Now,
		metrics:    newRequestMetrics(),
		templates:  templates,
		sender:     sender,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /codegen", s.health)
	mux.HandleFunc("POST /codegen/raw", s.raw)
	mux.HandleFunc("POST /codegen", s.create)
	mux.HandleFunc("POST /codegen/send/email", s.sendEmail)
	mux.HandleFunc("POST /codegen/validate", s.validate)
	mux.HandleFunc("DELETE /codegen/{owner}", s.remove)
	mux.HandleFunc("GET /metrics", s.metrics.ServeHTTP)
	mux.HandleFunc("GET /admin/services", s.listServices)
	mux.HandleFunc("POST /admin/services", s.createService)
	mux.HandleFunc("POST /admin/services/{service}/rotate-key", s.rotateServiceKey)
	mux.HandleFunc("DELETE /admin/services/{service}", s.revokeService)
	return withObservability(s.withAuth(mux), s.metrics)
}

func bearerToken(r *http.Request) string {
	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(header, prefix))
}

func secureEqual(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

func (s *server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/codegen" {
			next.ServeHTTP(w, r)
			return
		}
		token := bearerToken(r)
		if strings.HasPrefix(r.URL.Path, "/admin/") || r.URL.Path == "/metrics" {
			if token == "" || !secureEqual(token, s.adminToken) {
				w.Header().Set("WWW-Authenticate", "Bearer")
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			r.Header.Set("X-Codegen-Internal-Service", "admin")
			r = r.WithContext(context.WithValue(r.Context(), serviceContextKey, "admin"))
			next.ServeHTTP(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/codegen") || token == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		service, ok, err := s.store.AuthenticateService(r.Context(), hashServiceKey(token))
		if err != nil {
			slog.Error("service authentication failed", "error", err)
			writeError(w, http.StatusServiceUnavailable, "authentication unavailable")
			return
		}
		if !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		r.Header.Set("X-Codegen-Internal-Service", service)
		r = r.WithContext(context.WithValue(r.Context(), serviceContextKey, service))
		next.ServeHTTP(w, r)
	})
}

func serviceFromContext(ctx context.Context) string {
	service, _ := ctx.Value(serviceContextKey).(string)
	return service
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		slog.Error("health check failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) raw(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Digits int `json:"digits"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	if errMsg := validateDigits(req.Digits, s.limits.MinDigits, s.limits.MaxDigits); errMsg != "" {
		writeError(w, http.StatusBadRequest, errMsg)
		return
	}
	code, err := generateCode(req.Digits, s.limits.MinDigits, s.limits.MaxDigits)
	if err != nil {
		slog.Error("code generation failed", "operation", "raw", "error", err)
		writeError(w, http.StatusInternalServerError, "code generation failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"service": serviceFromContext(r.Context()), "code": code})
}

func validateOwner(raw string, maxLen int) (string, string) {
	owner := strings.TrimSpace(raw)
	if owner == "" || len(owner) > maxLen {
		return "", fmt.Sprintf("owner is required (max %d characters)", maxLen)
	}
	return owner, ""
}

func validateDigits(digits, minDigits, maxDigits int) string {
	if digits < minDigits || digits > maxDigits {
		return fmt.Sprintf("digits must be between %d and %d", minDigits, maxDigits)
	}
	return ""
}

func validateExpiration(raw *int, defaultExp, maxExp int) (int, string) {
	expiration := defaultExp
	if raw != nil {
		expiration = *raw
		if expiration < 1 || expiration > maxExp {
			return 0, fmt.Sprintf("expiration_seconds must be between 1 and %d", maxExp)
		}
	}
	return expiration, ""
}

func (s *server) create(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Owner             string `json:"owner"`
		Digits            int    `json:"digits"`
		ExpirationSeconds *int   `json:"expiration_seconds,omitempty"`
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
	code, err := generateCode(req.Digits, s.limits.MinDigits, s.limits.MaxDigits)
	if err != nil {
		slog.Error("code generation failed", "operation", "create", "error", err)
		writeError(w, http.StatusInternalServerError, "code generation failed")
		return
	}
	service := serviceFromContext(r.Context())
	expiresAt := s.now().UTC().Add(time.Duration(expiration) * time.Second)
	if err := s.store.Put(r.Context(), Code{Service: service, Owner: owner, Code: code, ExpiresAt: expiresAt}); err != nil {
		slog.Error("code storage failed", "operation", "put", "service", service, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"service": service, "owner": owner, "code": code, "expires_at": expiresAt})
}

func (s *server) validate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Owner string `json:"owner"`
		Code  string `json:"code"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	req.Owner = strings.TrimSpace(req.Owner)
	if req.Owner == "" || len(req.Owner) > s.limits.MaxOwnerLength || !validNumericCode(req.Code, s.limits.MinDigits, s.limits.MaxDigits) {
		writeError(w, http.StatusBadRequest, "owner and a numeric code within configured limits are required")
		return
	}
	service := serviceFromContext(r.Context())
	valid, err := s.store.Validate(r.Context(), service, req.Owner, req.Code, s.now().UTC(), s.limits.MaxAttempts)
	if err != nil {
		slog.Error("code validation failed", "service", service, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"service": service, "owner": req.Owner, "valid": valid})
}

func validNumericCode(code string, minDigits, maxDigits int) bool {
	if len(code) < minDigits || len(code) > maxDigits {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

func (s *server) remove(w http.ResponseWriter, r *http.Request) {
	owner := strings.TrimSpace(r.PathValue("owner"))
	if owner == "" || len(owner) > s.limits.MaxOwnerLength {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("owner is required (max %d characters)", s.limits.MaxOwnerLength))
		return
	}
	service := serviceFromContext(r.Context())
	found, err := s.store.Delete(r.Context(), service, owner)
	if err != nil {
		slog.Error("code deletion failed", "service", service, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "code not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) createService(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Service     string `json:"service"`
		Description string `json:"description,omitempty"`
	}
	if !s.readJSON(w, r, &req) {
		return
	}
	if !serviceNamePattern.MatchString(req.Service) {
		writeError(w, http.StatusBadRequest, "service must be a lowercase slug (letters, numbers and hyphens)")
		return
	}
	if len(req.Description) > 256 {
		writeError(w, http.StatusBadRequest, "description must not exceed 256 characters")
		return
	}
	plain, hash, err := generateServiceKey()
	if err != nil {
		slog.Error("service key generation failed", "service", req.Service, "error", err)
		writeError(w, http.StatusInternalServerError, "credential generation failed")
		return
	}
	now := s.now().UTC()
	item := Service{Name: req.Service, Description: req.Description, KeyHash: hash, Active: true, CreatedAt: now, UpdatedAt: now}
	if err := s.store.CreateService(r.Context(), item); err != nil {
		if mongoDuplicateKey(err) {
			writeError(w, http.StatusConflict, "service already exists")
			return
		}
		slog.Error("service creation failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"service": item.Name, "description": item.Description, "active": true, "api_key": plain, "created_at": now, "updated_at": now})
}

func (s *server) listServices(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListServices(r.Context())
	if err != nil {
		slog.Error("service listing failed", "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"services": items})
}

func (s *server) rotateServiceKey(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("service")
	if !serviceNamePattern.MatchString(name) {
		writeError(w, http.StatusBadRequest, "invalid service name")
		return
	}
	plain, hash, err := generateServiceKey()
	if err != nil {
		slog.Error("service key generation failed", "service", name, "error", err)
		writeError(w, http.StatusInternalServerError, "credential generation failed")
		return
	}
	updated, err := s.store.RotateServiceKey(r.Context(), name, hash, s.now().UTC())
	if err != nil {
		slog.Error("service key rotation failed", "service", name, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if !updated {
		writeError(w, http.StatusNotFound, "service not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"service": name, "api_key": plain})
}

func (s *server) revokeService(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("service")
	if !serviceNamePattern.MatchString(name) {
		writeError(w, http.StatusBadRequest, "invalid service name")
		return
	}
	updated, err := s.store.RevokeService(r.Context(), name, s.now().UTC())
	if err != nil {
		slog.Error("service revocation failed", "service", name, "error", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if !updated {
		writeError(w, http.StatusNotFound, "service not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func mongoDuplicateKey(err error) bool {
	return mongo.IsDuplicateKeyError(err)
}

func (s *server) readJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, s.limits.MaxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		} else {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
		}
		return false
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Error("response encoding failed", "error", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
