package main

import (
	"encoding/json"
	"log"
	"net/http"
	"time"
)

const (
	maxOwnerLen       = 4096
	defaultExpiration = 300            // seconds
	maxExpiration     = 30 * 24 * 3600 // 30 days
)

type server struct {
	store Store
	now   func() time.Time
}

func newServer(store Store) http.Handler {
	s := &server{store: store, now: time.Now}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /codegen", s.health)
	mux.HandleFunc("POST /codegen", s.create)
	mux.HandleFunc("POST /codegen/raw", s.raw)
	mux.HandleFunc("POST /codegen/validate", s.validate)
	mux.HandleFunc("DELETE /codegen/{owner}", s.remove)
	return mux
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// POST /codegen/raw  {"digits": 6}  ->  {"code": "084291"}
// Generates a code and returns it. Nothing is stored.
func (s *server) raw(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Digits int `json:"digits"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	code, err := generateCode(req.Digits)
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
		ExpirationSeconds int    `json:"expiration_seconds"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Owner == "" || len(req.Owner) > maxOwnerLen {
		writeError(w, http.StatusBadRequest, "owner is required (max 4096 characters)")
		return
	}
	if req.ExpirationSeconds == 0 {
		req.ExpirationSeconds = defaultExpiration
	}
	if req.ExpirationSeconds < 0 || req.ExpirationSeconds > maxExpiration {
		writeError(w, http.StatusBadRequest, "expiration_seconds must be between 1 and 2592000")
		return
	}
	code, err := generateCode(req.Digits)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	expiresAt := s.now().UTC().Add(time.Duration(req.ExpirationSeconds) * time.Second)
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
	if !readJSON(w, r, &req) {
		return
	}
	if req.Owner == "" || req.Code == "" {
		writeError(w, http.StatusBadRequest, "owner and code are required")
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
	found, err := s.store.Delete(r.Context(), r.PathValue("owner"))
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

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
