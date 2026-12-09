package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"runtime/debug"
	"time"
)

type server struct {
	store  Store
	limits Limits
	now    func() time.Time
}

func newServer(store Store, limits Limits) http.Handler {
	s := &server{store: store, limits: limits, now: time.Now}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /codegen", s.health)
	mux.HandleFunc("POST /codegen", s.create)
	mux.HandleFunc("POST /codegen/raw", s.raw)
	mux.HandleFunc("POST /codegen/validate", s.validate)
	mux.HandleFunc("DELETE /codegen/{owner}", s.remove)
	return withMiddleware(mux)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		defer func() {
			if err := recover(); err != nil {
				log.Printf("panic recovered: %v\n%s", err, debug.Stack())
				if rec.status == http.StatusOK {
					writeError(rec, http.StatusInternalServerError, "internal server error")
				}
			}
			log.Printf("%s %s %d %s", r.Method, r.URL.Path, rec.status, time.Since(start).Round(time.Millisecond))
		}()

		next.ServeHTTP(rec, r)
	})
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		log.Printf("health ping: %v", err)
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
	code, err := generateCode(req.Digits, s.limits.MaxDigits)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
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

	exp := s.limits.DefaultExpirationSeconds
	if req.ExpirationSeconds != nil {
		exp = *req.ExpirationSeconds
		if exp < 1 || exp > s.limits.MaxExpirationSeconds {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("expiration_seconds must be between 1 and %d", s.limits.MaxExpirationSeconds))
			return
		}
	}

	code, err := generateCode(req.Digits, s.limits.MaxDigits)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	expiresAt := s.now().UTC().Add(time.Duration(exp) * time.Second)
	if err := s.store.Put(r.Context(), Code{Owner: req.Owner, Code: code, ExpiresAt: expiresAt}); err != nil {
		log.Printf("store put: %v", err)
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
	if len(req.Owner) > s.limits.MaxOwnerLength || len(req.Code) > s.limits.MaxDigits {
		writeError(w, http.StatusBadRequest, "owner or code exceeds configured limits")
		return
	}
	ok, err := s.store.Take(r.Context(), req.Owner, req.Code, s.now().UTC())
	if err != nil {
		log.Printf("store take: %v", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"valid": ok})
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
		log.Printf("store delete: %v", err)
		writeError(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "code not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
		log.Printf("write json: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
