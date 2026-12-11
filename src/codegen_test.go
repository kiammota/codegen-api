package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// memStore is an in-memory Store used only by the tests.
type memStore struct {
	mu      sync.Mutex
	codes   map[string]Code
	pingErr error
}

const testAPIToken = "test-codegen-api-token-with-at-least-32-chars"

func newMemStore() *memStore { return &memStore{codes: map[string]Code{}} }

func (m *memStore) Ping(_ context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pingErr
}

func (m *memStore) Put(_ context.Context, c Code) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.codes[c.Owner] = c
	return nil
}

func (m *memStore) Validate(_ context.Context, owner, code string, now time.Time, maxAttempts int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.codes[owner]
	if !ok || !c.ExpiresAt.After(now) || c.Attempts >= maxAttempts {
		return false, nil
	}
	if c.Code == code {
		delete(m.codes, owner)
		return true, nil
	}
	c.Attempts++
	if c.Attempts >= maxAttempts {
		delete(m.codes, owner)
		return false, nil
	}
	m.codes[owner] = c
	return false, nil
}

func (m *memStore) Delete(_ context.Context, owner string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.codes[owner]
	delete(m.codes, owner)
	return ok, nil
}

func testLimits() Limits {
	return defaultConfig().Limits
}

func call(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+testAPIToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestHealth(t *testing.T) {
	store := newMemStore()
	h := newServer(store, testLimits(), testAPIToken)

	if status, out := call(t, h, "GET", "/codegen", ""); status != 200 || out["status"] != "ok" {
		t.Fatalf("healthy = %d %v", status, out)
	}

	store.pingErr = errors.New("mongo down")
	if status, out := call(t, h, "GET", "/codegen", ""); status != 503 || out["status"] != "unavailable" {
		t.Fatalf("unhealthy = %d %v", status, out)
	}
}

func TestAuthenticationRequiredExceptHealth(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAPIToken)

	for _, authorization := range []string{"", "Bearer invalid-token"} {
		req := httptest.NewRequest("POST", "/codegen/raw", bytes.NewBufferString(`{"digits":6}`))
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthorized request returned %d, want 401", rec.Code)
		}
	}

	// Health checks remain available without the service token, but metrics do not.
	metricsReq := httptest.NewRequest("GET", "/metrics", nil)
	metricsRec := httptest.NewRecorder()
	h.ServeHTTP(metricsRec, metricsReq)
	if metricsRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated metrics request returned %d, want 401", metricsRec.Code)
	}

	req := httptest.NewRequest("GET", "/codegen", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("unauthenticated health check returned %d, want 200", rec.Code)
	}
}

func TestGenerateCode(t *testing.T) {
	maxDigits := testLimits().MaxDigits
	for _, d := range []int{6, 8, 128} {
		code, err := generateCode(d, testLimits().MinDigits, maxDigits)
		if err != nil || len(code) != d {
			t.Fatalf("generateCode(%d) = %q, %v", d, code, err)
		}
		for _, ch := range code {
			if ch < '0' || ch > '9' {
				t.Fatalf("non-digit %q in %q", ch, code)
			}
		}
	}
	for _, d := range []int{0, -1, 5, 129} {
		if _, err := generateCode(d, testLimits().MinDigits, maxDigits); err == nil {
			t.Fatalf("generateCode(%d) should fail", d)
		}
	}
}

func TestRaw(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAPIToken)
	status, out := call(t, h, "POST", "/codegen/raw", `{"digits":8}`)
	if status != 200 || len(out["code"].(string)) != 8 {
		t.Fatalf("raw = %d %v", status, out)
	}
	for _, body := range []string{`{}`, `{"digits":0}`, `{"digits":5}`, `{"digits":129}`, `nope`, `{"digits":6}extra`} {
		if status, _ := call(t, h, "POST", "/codegen/raw", body); status != 400 {
			t.Fatalf("raw %s = %d, want 400", body, status)
		}
	}
}

func TestRandomSourceFailureReturnsInternalServerError(t *testing.T) {
	failingGenerator := func(int, int, int) (string, error) {
		return "", errors.New("random source unavailable")
	}
	h := newServerWithGenerator(newMemStore(), testLimits(), testAPIToken, failingGenerator)

	for _, tc := range []struct {
		name string
		path string
		body string
		want int
	}{
		{name: "raw", path: "/codegen/raw", body: `{"digits":6}`, want: http.StatusInternalServerError},
		{name: "create", path: "/codegen", body: `{"owner":"ana","digits":6}`, want: http.StatusInternalServerError},
		{name: "invalid digits still validation error", path: "/codegen/raw", body: `{"digits":0}`, want: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, _ := call(t, h, http.MethodPost, tc.path, tc.body)
			if status != tc.want {
				t.Fatalf("status = %d, want %d", status, tc.want)
			}
		})
	}
}

func TestMetricsEndpoint(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAPIToken)
	if status, _ := call(t, h, http.MethodPost, "/codegen/raw", `{"digits":6}`); status != http.StatusOK {
		t.Fatalf("raw request = %d, want 200", status)
	}

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics = %d, want 200", rec.Code)
	}
	for _, want := range []string{
		"codegen_http_requests_total",
		`method="POST",route="POST /codegen/raw",status="200"`,
		"codegen_http_requests_in_flight 0",
	} {
		if !bytes.Contains(rec.Body.Bytes(), []byte(want)) {
			t.Fatalf("metrics response does not contain %q: %s", want, rec.Body.String())
		}
	}
}

func TestCreateReplacesExistingCode(t *testing.T) {
	store := newMemStore()
	h := newServer(store, testLimits(), testAPIToken)

	_, first := call(t, h, "POST", "/codegen", `{"owner":"ana","digits":10}`)
	status, second := call(t, h, "POST", "/codegen", `{"owner":"ana","digits":10}`)
	if status != 201 {
		t.Fatalf("second create = %d, want 201 (replace, not conflict)", status)
	}
	if len(store.codes) != 1 || store.codes["ana"].Code != second["code"] {
		t.Fatal("store should hold only the newest code for the owner")
	}
	if first["code"] == second["code"] {
		t.Fatal("10-digit codes collided, extremely unlikely")
	}
	// The old code no longer works, the new one does.
	_, out := call(t, h, "POST", "/codegen/validate", `{"owner":"ana","code":"`+first["code"].(string)+`"}`)
	if out["valid"] != false {
		t.Fatal("old code should be invalid")
	}
	_, out = call(t, h, "POST", "/codegen/validate", `{"owner":"ana","code":"`+second["code"].(string)+`"}`)
	if out["valid"] != true {
		t.Fatal("new code should be valid")
	}
}

func TestCreateValidation(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAPIToken)
	for _, body := range []string{
		`{"digits":6}`,
		`{"owner":"a"}`,
		`{"owner":"a","digits":5}`,
		`{"owner":"a","digits":6,"expiration_seconds":0}`,
		`{"owner":"a","digits":6,"expiration_seconds":-1}`,
		`{"owner":"a","digits":6,"expiration_seconds":99999999999}`,
	} {
		if status, _ := call(t, h, "POST", "/codegen", body); status != 400 {
			t.Fatalf("create %s = %d, want 400", body, status)
		}
	}
}

func TestCustomLimitsEnforced(t *testing.T) {
	limits := testLimits()
	limits.MaxDigits = 4
	limits.MinDigits = 2
	limits.MaxOwnerLength = 5
	limits.MaxExpirationSeconds = 60
	h := newServer(newMemStore(), limits, testAPIToken)

	if status, _ := call(t, h, "POST", "/codegen/raw", `{"digits":5}`); status != 400 {
		t.Fatalf("raw above custom max_digits = %d, want 400", status)
	}
	if status, _ := call(t, h, "POST", "/codegen", `{"owner":"abcdef","digits":4}`); status != 400 {
		t.Fatalf("create above custom max_owner_length = %d, want 400", status)
	}
	if status, _ := call(t, h, "POST", "/codegen", `{"owner":"abc","digits":4,"expiration_seconds":61}`); status != 400 {
		t.Fatalf("create above custom max_expiration_seconds = %d, want 400", status)
	}
}

func TestValidateConsumesCode(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAPIToken)
	_, c := call(t, h, "POST", "/codegen", `{"owner":"bia","digits":6}`)
	body := `{"owner":"bia","code":"` + c["code"].(string) + `"}`
	if _, out := call(t, h, "POST", "/codegen/validate", body); out["valid"] != true {
		t.Fatal("correct code should be valid")
	}
	if _, out := call(t, h, "POST", "/codegen/validate", body); out["valid"] != false {
		t.Fatal("code should work only once")
	}
}

func TestFailedAttemptsDeleteCodeAtLimit(t *testing.T) {
	limits := testLimits()
	limits.MaxAttempts = 3
	store := newMemStore()
	h := newServer(store, limits, testAPIToken)

	_, created := call(t, h, "POST", "/codegen", `{"owner":"lockout-user","digits":6}`)
	validCode := created["code"].(string)
	wrongCode := "000000"
	if wrongCode == validCode {
		wrongCode = "999999"
	}
	body := `{"owner":"lockout-user","code":"` + wrongCode + `"}`

	for attempt := 1; attempt <= limits.MaxAttempts; attempt++ {
		status, result := call(t, h, "POST", "/codegen/validate", body)
		if status != http.StatusOK || result["valid"] != false {
			t.Fatalf("failed attempt %d = %d %v, want 200 valid=false", attempt, status, result)
		}
	}
	if _, exists := store.codes["lockout-user"]; exists {
		t.Fatal("code should be deleted after reaching max_attempts")
	}

	status, result := call(t, h, "POST", "/codegen/validate", `{"owner":"lockout-user","code":"`+validCode+`"}`)
	if status != http.StatusOK || result["valid"] != false {
		t.Fatalf("code should remain invalid after lockout: %d %v", status, result)
	}
}

func TestReplacingCodeResetsFailedAttempts(t *testing.T) {
	limits := testLimits()
	limits.MaxAttempts = 3
	store := newMemStore()
	h := newServer(store, limits, testAPIToken)

	_, created := call(t, h, "POST", "/codegen", `{"owner":"reset-user","digits":6}`)
	wrongCode := "000000"
	if wrongCode == created["code"].(string) {
		wrongCode = "999999"
	}
	for i := 0; i < 2; i++ {
		call(t, h, "POST", "/codegen/validate", `{"owner":"reset-user","code":"`+wrongCode+`"}`)
	}
	if store.codes["reset-user"].Attempts != 2 {
		t.Fatalf("attempt count = %d, want 2", store.codes["reset-user"].Attempts)
	}

	call(t, h, "POST", "/codegen", `{"owner":"reset-user","digits":6}`)
	if store.codes["reset-user"].Attempts != 0 {
		t.Fatalf("replacement attempt count = %d, want 0", store.codes["reset-user"].Attempts)
	}
}

func TestValidateAndPutAreSerializedByStore(t *testing.T) {
	store := newMemStore()
	now := time.Now().UTC()
	if err := store.Put(context.Background(), Code{Owner: "concurrent", Code: "111111", ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}

	const operations = 100
	var wg sync.WaitGroup
	for i := 0; i < operations; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_, _ = store.Validate(context.Background(), "concurrent", "000000", now, operations+1)
		}(i)
		go func(i int) {
			defer wg.Done()
			_ = store.Put(context.Background(), Code{Owner: "concurrent", Code: "222222", ExpiresAt: now.Add(time.Hour)})
		}(i)
	}
	wg.Wait()

	store.mu.Lock()
	defer store.mu.Unlock()
	if current, ok := store.codes["concurrent"]; ok && current.Attempts < 0 {
		t.Fatalf("attempt count must not be negative: %+v", current)
	}
}

func TestExpiredCodeIsInvalid(t *testing.T) {
	store := newMemStore()
	s := &server{store: store, limits: testLimits(), now: time.Now}
	h := func() http.Handler {
		mux := http.NewServeMux()
		mux.HandleFunc("POST /codegen/validate", s.validate)
		return mux
	}()
	store.Put(context.Background(), Code{Owner: "cris", Code: "123456", ExpiresAt: time.Now().Add(-time.Second)})
	if _, out := call(t, h, "POST", "/codegen/validate", `{"owner":"cris","code":"123456"}`); out["valid"] != false {
		t.Fatal("expired code should be invalid")
	}
}

func TestDelete(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAPIToken)
	call(t, h, "POST", "/codegen", `{"owner":"davi","digits":6}`)
	if status, _ := call(t, h, "DELETE", "/codegen/davi", ""); status != 204 {
		t.Fatalf("delete = %d, want 204", status)
	}
	if status, _ := call(t, h, "DELETE", "/codegen/davi", ""); status != 404 {
		t.Fatalf("second delete = %d, want 404", status)
	}
}
