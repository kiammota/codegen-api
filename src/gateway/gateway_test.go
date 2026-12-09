package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"codegen/models"
	"github.com/gin-gonic/gin"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	app := New()
	app.RegisterRoutes()
	server := httptest.NewServer(app.router)
	t.Cleanup(server.Close)
	return server
}

func request(t *testing.T, method, url, token string, body []byte) *http.Response {
	t.Helper()
	request, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("create request %s %s: %v", method, url, err)
	}
	if len(body) > 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("request %s %s: %v", method, url, err)
	}
	return response
}

func TestCodegenLifecycle(t *testing.T) {
	server := newTestServer(t)

	createBody := []byte(`{"owner":"test-owner","digits":6,"expiration_seconds":60}`)
	response := request(t, http.MethodPost, server.URL+"/codegen", "", createBody)
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, want %d", response.StatusCode, http.StatusCreated)
	}

	var created struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(response.Body).Decode(&created); err != nil {
		response.Body.Close()
		t.Fatalf("decode create response: %v", err)
	}
	response.Body.Close()
	if created.Token == "" {
		t.Fatal("create response did not include a token")
	}

	response = request(t, http.MethodPost, server.URL+"/codegen", "", createBody)
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate owner status = %d, want %d", response.StatusCode, http.StatusConflict)
	}
	response.Body.Close()

	response = request(t, http.MethodGet, server.URL+"/code/current", created.Token, nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("get current status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	var current struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(response.Body).Decode(&current); err != nil {
		response.Body.Close()
		t.Fatalf("decode current response: %v", err)
	}
	response.Body.Close()
	if len(current.Code) != 6 {
		t.Fatalf("current code has %d digits, want 6", len(current.Code))
	}

	validateBody, _ := json.Marshal(map[string]string{"code": current.Code})
	response = request(t, http.MethodPost, server.URL+"/code/validate", created.Token, validateBody)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("validate status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	var validation struct {
		Valid bool `json:"valid"`
	}
	if err := json.NewDecoder(response.Body).Decode(&validation); err != nil {
		response.Body.Close()
		t.Fatalf("decode validation response: %v", err)
	}
	response.Body.Close()
	if !validation.Valid {
		t.Fatal("matching code was rejected")
	}

	response = request(t, http.MethodDelete, server.URL+"/code/current", created.Token, nil)
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("delete status = %d, want %d", response.StatusCode, http.StatusNoContent)
	}
	response.Body.Close()

	response = request(t, http.MethodGet, server.URL+"/code/current", created.Token, nil)
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("request after deletion status = %d, want %d", response.StatusCode, http.StatusUnauthorized)
	}
	response.Body.Close()
}

func TestProtectedRoutesRequireBearerToken(t *testing.T) {
	server := newTestServer(t)

	for _, endpoint := range []struct {
		method string
		path   string
		body   []byte
	}{
		{http.MethodGet, "/code/current", nil},
		{http.MethodPost, "/code/validate", []byte(`{"code":"123456"}`)},
		{http.MethodDelete, "/code/current", nil},
	} {
		response := request(t, endpoint.method, server.URL+endpoint.path, "", endpoint.body)
		if response.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s status = %d, want %d", endpoint.method, endpoint.path, response.StatusCode, http.StatusUnauthorized)
		}
		response.Body.Close()
	}
}

func TestExpiredCodeIsRemoved(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := New()
	app.RegisterRoutes()

	app.mu.Lock()
	app.codes["expired-token"] = models.Code{Token: "expired-token", Owner: "expired-owner", Code: "123456", CreatedAt: time.Now().Add(-2 * time.Minute), ExpirationSeconds: 60}
	app.owners["expired-owner"] = "expired-token"
	app.mu.Unlock()

	server := httptest.NewServer(app.router)
	defer server.Close()

	response := request(t, http.MethodGet, server.URL+"/code/current", "expired-token", nil)
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired token status = %d, want %d", response.StatusCode, http.StatusUnauthorized)
	}

	app.mu.RLock()
	_, codeExists := app.codes["expired-token"]
	_, ownerExists := app.owners["expired-owner"]
	app.mu.RUnlock()
	if codeExists || ownerExists {
		t.Fatal("expired code and owner index should have been removed")
	}
}
