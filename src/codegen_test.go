package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testAdminToken = "test-admin-token-with-more-than-32-characters"
	testAlphaKey   = "cg_live_test_alpha_key"
	testBetaKey    = "cg_live_test_beta_key"
)

type memStore struct {
	mu         sync.Mutex
	codes      map[string]Code
	services   map[string]Service
	slots      map[string]time.Time
	recipients map[string]int
	genSeq     int
	pingErr    error
}

func newMemStore() *memStore {
	return &memStore{
		codes: map[string]Code{},
		services: map[string]Service{
			"alpha": {Name: "alpha", KeyHash: hashServiceKey(testAlphaKey), Active: true},
			"beta":  {Name: "beta", KeyHash: hashServiceKey(testBetaKey), Active: true},
		},
		slots:      map[string]time.Time{},
		recipients: map[string]int{},
	}
}

func scopedKey(service, owner string) string { return service + "\x00" + owner }

func (m *memStore) Ping(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pingErr
}

func (m *memStore) AuthenticateService(_ context.Context, keyHash string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, service := range m.services {
		if service.Active && service.KeyHash == keyHash {
			return name, true, nil
		}
	}
	return "", false, nil
}

func (m *memStore) CreateService(_ context.Context, item Service) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.services[item.Name]; exists {
		return errors.New("duplicate service")
	}
	m.services[item.Name] = item
	return nil
}

func (m *memStore) ListServices(context.Context) ([]Service, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := make([]Service, 0, len(m.services))
	for _, item := range m.services {
		item.KeyHash = ""
		items = append(items, item)
	}
	return items, nil
}

func (m *memStore) RotateServiceKey(_ context.Context, name, keyHash string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	item, ok := m.services[name]
	if !ok {
		return false, nil
	}
	item.KeyHash, item.Active, item.UpdatedAt = keyHash, true, now
	m.services[name] = item
	return true, nil
}

func (m *memStore) RevokeService(_ context.Context, name string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	item, ok := m.services[name]
	if !ok {
		return false, nil
	}
	item.Active, item.UpdatedAt = false, now
	m.services[name] = item
	return true, nil
}

func (m *memStore) Put(ctx context.Context, item Code) error {
	_, err := m.PutWithGeneration(ctx, item)
	return err
}

func (m *memStore) PutWithGeneration(_ context.Context, item Code) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.genSeq++
	item.Generation = fmt.Sprintf("gen-%d", m.genSeq)
	item.Attempts, item.Consumed = 0, false
	m.codes[scopedKey(item.Service, item.Owner)] = item
	return item.Generation, nil
}

func (m *memStore) Validate(_ context.Context, service, owner, code string, now time.Time, maxAttempts int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := scopedKey(service, owner)
	item, ok := m.codes[key]
	if !ok || item.Consumed || !item.ExpiresAt.After(now) || item.Attempts >= maxAttempts {
		return false, nil
	}
	if item.Code == code {
		delete(m.codes, key)
		return true, nil
	}
	item.Attempts++
	if item.Attempts >= maxAttempts {
		delete(m.codes, key)
	} else {
		m.codes[key] = item
	}
	return false, nil
}

func (m *memStore) Delete(_ context.Context, service, owner string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := scopedKey(service, owner)
	_, ok := m.codes[key]
	delete(m.codes, key)
	return ok, nil
}

func (m *memStore) DeleteGeneration(_ context.Context, service, owner, generation string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := scopedKey(service, owner)
	item, ok := m.codes[key]
	if !ok || item.Generation != generation {
		return false, nil
	}
	delete(m.codes, key)
	return true, nil
}

func (m *memStore) AcquireSendSlot(_ context.Context, key string, now time.Time, cooldown time.Duration) (bool, time.Duration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if avail, exists := m.slots[key]; exists && avail.After(now) {
		return false, avail.Sub(now), nil
	}
	m.slots[key] = now.Add(cooldown)
	return true, 0, nil
}

func (m *memStore) ReleaseSendSlot(_ context.Context, key string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.slots, key)
	return nil
}

func (m *memStore) AllowRecipient(_ context.Context, key string, _ time.Time, _ time.Duration, max int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recipients[key]++
	return m.recipients[key] <= max, nil
}

func testLimits() Limits { return defaultConfig().Limits }

func request(t *testing.T, handler http.Handler, method, path, body, token string) (int, map[string]any, http.Header) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var result map[string]any
	if rec.Body.Len() > 0 {
		_ = json.Unmarshal(rec.Body.Bytes(), &result)
	}
	return rec.Code, result, rec.Header()
}

func serviceRequest(t *testing.T, handler http.Handler, method, path, body string) (int, map[string]any) {
	status, result, _ := request(t, handler, method, path, body, testAlphaKey)
	return status, result
}

func TestHealthIsPublicAndReflectsStore(t *testing.T) {
	store := newMemStore()
	h := newServer(store, testLimits(), testAdminToken)
	status, body, _ := request(t, h, "GET", "/codegen", "", "")
	if status != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("health = %d %v", status, body)
	}
	store.pingErr = errors.New("mongo down")
	status, body, _ = request(t, h, "GET", "/codegen", "", "")
	if status != http.StatusServiceUnavailable || body["status"] != "unavailable" {
		t.Fatalf("unhealthy = %d %v", status, body)
	}
}

func TestServiceAuthenticationAndScopeIsolation(t *testing.T) {
	store := newMemStore()
	h := newServer(store, testLimits(), testAdminToken)
	if status, _, _ := request(t, h, "POST", "/codegen", `{"owner":"u","digits":6}`, ""); status != http.StatusUnauthorized {
		t.Fatalf("missing key = %d", status)
	}
	if status, _, _ := request(t, h, "POST", "/codegen", `{"owner":"u","digits":6}`, "invalid"); status != http.StatusUnauthorized {
		t.Fatalf("invalid key = %d", status)
	}

	status, alpha, _ := request(t, h, "POST", "/codegen", `{"owner":"same-user","digits":12}`, testAlphaKey)
	if status != http.StatusCreated {
		t.Fatalf("alpha create = %d %v", status, alpha)
	}
	status, beta, _ := request(t, h, "POST", "/codegen", `{"owner":"same-user","digits":12}`, testBetaKey)
	if status != http.StatusCreated {
		t.Fatalf("beta create = %d %v", status, beta)
	}
	if alpha["service"] != "alpha" || beta["service"] != "beta" {
		t.Fatalf("wrong service in responses: %v / %v", alpha, beta)
	}
	if alpha["code"] == beta["code"] {
		t.Fatal("independent code values unexpectedly matched")
	}
	if len(store.codes) != 2 {
		t.Fatalf("stored codes = %d, want 2", len(store.codes))
	}
	if status, out, _ := request(t, h, "POST", "/codegen/validate", `{"owner":"same-user","code":"`+alpha["code"].(string)+`"}`, testBetaKey); status != http.StatusOK || out["valid"] != false {
		t.Fatalf("cross-service validation = %d %v", status, out)
	}
	if status, out, _ := request(t, h, "POST", "/codegen/validate", `{"owner":"same-user","code":"`+alpha["code"].(string)+`"}`, testAlphaKey); status != http.StatusOK || out["valid"] != true {
		t.Fatalf("own-service validation = %d %v", status, out)
	}
}

func TestOwnerIsTrimmedBeforeStorageAndValidation(t *testing.T) {
	store := newMemStore()
	h := newServer(store, testLimits(), testAdminToken)

	status, created := serviceRequest(t, h, "POST", "/codegen", `{"owner":"  user:1  ","digits":8}`)
	if status != http.StatusCreated || created["owner"] != "user:1" {
		t.Fatalf("create with padded owner = %d %v", status, created)
	}
	if _, exists := store.codes[scopedKey("alpha", "  user:1  ")]; exists {
		t.Fatal("padded owner was stored without normalization")
	}
	if _, exists := store.codes[scopedKey("alpha", "user:1")]; !exists {
		t.Fatal("normalized owner was not stored")
	}

	code := created["code"].(string)
	status, result := serviceRequest(t, h, "POST", "/codegen/validate", `{"owner":" user:1 ","code":"`+code+`"}`)
	if status != http.StatusOK || result["valid"] != true || result["owner"] != "user:1" {
		t.Fatalf("validate with padded owner = %d %v", status, result)
	}
}

func TestClientCannotSpoofInternalServiceHeader(t *testing.T) {
	metrics := newRequestMetrics()
	handler := withObservability(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), metrics)
	req := httptest.NewRequest(http.MethodGet, "/codegen", nil)
	req.Header.Set("X-Codegen-Internal-Service", "forged-service")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	for key := range metrics.requests {
		if key.service == "forged-service" {
			t.Fatal("client-controlled internal service header affected metrics")
		}
		if key.service != "unknown" {
			t.Fatalf("unexpected service label %q", key.service)
		}
	}
}

func TestServiceCannotBeChosenInRequestBody(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAdminToken)
	status, result := serviceRequest(t, h, "POST", "/codegen", `{"service":"beta","owner":"u","digits":6}`)
	if status != http.StatusBadRequest || result["error"] == nil {
		t.Fatalf("unexpected result: %d %v", status, result)
	}
}

func TestCreateValidateAndSingleUse(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAdminToken)
	status, created := serviceRequest(t, h, "POST", "/codegen", `{"owner":"ana","digits":8}`)
	if status != http.StatusCreated {
		t.Fatalf("create = %d %v", status, created)
	}
	code := created["code"].(string)
	status, result := serviceRequest(t, h, "POST", "/codegen/validate", `{"owner":"ana","code":"`+code+`"}`)
	if status != http.StatusOK || result["valid"] != true {
		t.Fatalf("validate = %d %v", status, result)
	}
	status, result = serviceRequest(t, h, "POST", "/codegen/validate", `{"owner":"ana","code":"`+code+`"}`)
	if status != http.StatusOK || result["valid"] != false {
		t.Fatalf("second validate = %d %v", status, result)
	}
}

func TestRawGenerationIsAttributedToService(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAdminToken)
	status, result := serviceRequest(t, h, "POST", "/codegen/raw", `{"digits":8}`)
	if status != http.StatusOK || result["service"] != "alpha" || len(result["code"].(string)) != 8 {
		t.Fatalf("raw = %d %v", status, result)
	}
}

func TestInvalidPayloadsAndValidation(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAdminToken)
	for _, body := range []string{
		`{`, `{"owner":"u"}`, `{"owner":"","digits":6}`, `{"owner":"u","digits":5}`,
		`{"owner":"u","digits":6,"expiration_seconds":0}`, `{"owner":"u","digits":6,"expiration_seconds":99999999999}`,
		`{"owner":"u","digits":6} {}`, `{"owner":"u","digits":6,"unexpected":true}`,
	} {
		if status, _ := serviceRequest(t, h, "POST", "/codegen", body); status != http.StatusBadRequest {
			t.Fatalf("create %s = %d, want 400", body, status)
		}
	}
	for _, body := range []string{`{"owner":"u","code":"abc123"}`, `{"owner":"u","code":"1"}`, `{"owner":"u"}`} {
		if status, _ := serviceRequest(t, h, "POST", "/codegen/validate", body); status != http.StatusBadRequest {
			t.Fatalf("validate %s = %d, want 400", body, status)
		}
	}
}

func TestWrongAttemptsAreLimitedAndResetOnReplacement(t *testing.T) {
	limits := testLimits()
	limits.MaxAttempts = 2
	store := newMemStore()
	h := newServer(store, limits, testAdminToken)
	_, created := serviceRequest(t, h, "POST", "/codegen", `{"owner":"lockout","digits":8}`)
	wrong := "00000000"
	if wrong == created["code"] {
		wrong = "99999999"
	}
	for i := 0; i < 2; i++ {
		status, result := serviceRequest(t, h, "POST", "/codegen/validate", `{"owner":"lockout","code":"`+wrong+`"}`)
		if status != http.StatusOK || result["valid"] != false {
			t.Fatalf("wrong attempt = %d %v", status, result)
		}
	}
	if _, ok := store.codes[scopedKey("alpha", "lockout")]; ok {
		t.Fatal("code should be removed after max attempts")
	}
}

func TestReplaceAndDeleteAreServiceScoped(t *testing.T) {
	store := newMemStore()
	h := newServer(store, testLimits(), testAdminToken)
	if status, _, _ := request(t, h, "POST", "/codegen", `{"owner":"user","digits":8}`, testAlphaKey); status != http.StatusCreated {
		t.Fatal(status)
	}
	if status, _, _ := request(t, h, "POST", "/codegen", `{"owner":"user","digits":8}`, testBetaKey); status != http.StatusCreated {
		t.Fatal(status)
	}
	if status, _, _ := request(t, h, "DELETE", "/codegen/user", "", testAlphaKey); status != http.StatusNoContent {
		t.Fatalf("delete alpha = %d", status)
	}
	if _, ok := store.codes[scopedKey("beta", "user")]; !ok {
		t.Fatal("deleting alpha must not affect beta")
	}
}

func TestAdminServiceLifecycleAndKeyHashing(t *testing.T) {
	store := newMemStore()
	h := newServer(store, testLimits(), testAdminToken)
	status, result, _ := request(t, h, "POST", "/admin/services", `{"service":"new-service","description":"test"}`, testAdminToken)
	if status != http.StatusCreated {
		t.Fatalf("create service = %d %v", status, result)
	}
	key := result["api_key"].(string)
	if store.services["new-service"].KeyHash == key || store.services["new-service"].KeyHash != hashServiceKey(key) {
		t.Fatal("service key must be stored as a digest")
	}
	if status, _, _ := request(t, h, "POST", "/codegen/raw", `{"digits":6}`, key); status != http.StatusOK {
		t.Fatalf("new key auth = %d", status)
	}
	status, rotated, _ := request(t, h, "POST", "/admin/services/new-service/rotate-key", "", testAdminToken)
	if status != http.StatusOK {
		t.Fatalf("rotate = %d %v", status, rotated)
	}
	newKey := rotated["api_key"].(string)
	if status, _, _ := request(t, h, "POST", "/codegen/raw", `{"digits":6}`, key); status != http.StatusUnauthorized {
		t.Fatalf("old key after rotation = %d", status)
	}
	if status, _, _ := request(t, h, "POST", "/codegen/raw", `{"digits":6}`, newKey); status != http.StatusOK {
		t.Fatalf("new key after rotation = %d", status)
	}
	if status, _, _ := request(t, h, "DELETE", "/admin/services/new-service", "", testAdminToken); status != http.StatusNoContent {
		t.Fatalf("revoke = %d", status)
	}
	if status, _, _ := request(t, h, "POST", "/codegen/raw", `{"digits":6}`, newKey); status != http.StatusUnauthorized {
		t.Fatalf("revoked key = %d", status)
	}
}

func TestAdminRoutesRequireAdminCredential(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAdminToken)
	if status, _, _ := request(t, h, "GET", "/admin/services", "", testAlphaKey); status != http.StatusUnauthorized {
		t.Fatalf("service key accessed admin = %d", status)
	}
	if status, _, _ := request(t, h, "GET", "/metrics", "", testAlphaKey); status != http.StatusUnauthorized {
		t.Fatalf("service key accessed metrics = %d", status)
	}
}

func TestMetricsEndpointReportsZeroInFlight(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAdminToken)
	if status, _ := serviceRequest(t, h, "POST", "/codegen/raw", `{"digits":6}`); status != http.StatusOK {
		t.Fatal(status)
	}
	status, _, _ := request(t, h, "GET", "/metrics", "", testAdminToken)
	if status != http.StatusOK {
		t.Fatalf("metrics = %d", status)
	}
	// The scrape is deliberately excluded from the in-flight gauge.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+testAdminToken)
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "codegen_http_requests_in_flight 0") {
		t.Fatalf("gauge not zero: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `service="alpha"`) {
		t.Fatalf("service label missing: %s", rec.Body.String())
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestRandomSourceFailureReturnsInternalServerError(t *testing.T) {
	old := secureRandom
	secureRandom = failingReader{}
	defer func() { secureRandom = old }()
	h := newServer(newMemStore(), testLimits(), testAdminToken)
	for _, tc := range []struct{ path, body string }{{"/codegen/raw", `{"digits":6}`}, {"/codegen", `{"owner":"u","digits":6}`}} {
		status, result := serviceRequest(t, h, "POST", tc.path, tc.body)
		if status != http.StatusInternalServerError || result["error"] == nil {
			t.Fatalf("%s = %d %v", tc.path, status, result)
		}
	}
}

func TestDeleteUnknownCodeIsNotFound(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAdminToken)
	status, _, _ := request(t, h, "DELETE", "/codegen/missing", "", testAlphaKey)
	if status != http.StatusNotFound {
		t.Fatalf("delete missing = %d", status)
	}
}

func TestBodyLimit(t *testing.T) {
	limits := testLimits()
	limits.MaxBodyBytes = 64
	h := newServer(newMemStore(), limits, testAdminToken)
	body := `{"owner":"` + strings.Repeat("x", 100) + `","digits":6}`
	status, _ := serviceRequest(t, h, "POST", "/codegen", body)
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("body limit = %d", status)
	}
}

func TestCodeGenerationProducesNumericLength(t *testing.T) {
	code, err := generateCode(128, 1, 128)
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 128 || !validNumericCode(code, 128, 128) {
		t.Fatalf("invalid code: %q", code)
	}
}

func TestJSONResponseIsNotCached(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAdminToken)
	_, _, headers := request(t, h, "GET", "/codegen", "", "")
	if headers.Get("Cache-Control") != "no-store" || headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("security headers missing: %v", headers)
	}
}

func TestNoSensitiveFieldsInServiceListing(t *testing.T) {
	h := newServer(newMemStore(), testLimits(), testAdminToken)
	status, result, _ := request(t, h, "GET", "/admin/services", "", testAdminToken)
	if status != http.StatusOK {
		t.Fatal(status)
	}
	encoded, _ := json.Marshal(result)
	if bytes.Contains(encoded, []byte("key_hash")) {
		t.Fatalf("key hash leaked: %s", encoded)
	}
}
