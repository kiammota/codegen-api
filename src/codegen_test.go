package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// memStore is an in-memory Store used only by the tests.
type memStore struct {
	mu    sync.Mutex
	codes map[string]Code
}

func newMemStore() *memStore { return &memStore{codes: map[string]Code{}} }

func (m *memStore) Put(_ context.Context, c Code) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.codes[c.Owner] = c
	return nil
}

func (m *memStore) Take(_ context.Context, owner, code string, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.codes[owner]
	if !ok || c.Code != code || !c.ExpiresAt.After(now) {
		return false, nil
	}
	delete(m.codes, owner)
	return true, nil
}

func (m *memStore) Delete(_ context.Context, owner string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.codes[owner]
	delete(m.codes, owner)
	return ok, nil
}

func call(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestGenerateCode(t *testing.T) {
	for _, d := range []int{1, 6, 128} {
		code, err := generateCode(d)
		if err != nil || len(code) != d {
			t.Fatalf("generateCode(%d) = %q, %v", d, code, err)
		}
		for _, ch := range code {
			if ch < '0' || ch > '9' {
				t.Fatalf("non-digit %q in %q", ch, code)
			}
		}
	}
	for _, d := range []int{0, -1, 129} {
		if _, err := generateCode(d); err == nil {
			t.Fatalf("generateCode(%d) should fail", d)
		}
	}
}

func TestRaw(t *testing.T) {
	h := newServer(newMemStore())
	status, out := call(t, h, "POST", "/codegen/raw", `{"digits":8}`)
	if status != 200 || len(out["code"].(string)) != 8 {
		t.Fatalf("raw = %d %v", status, out)
	}
	for _, body := range []string{`{}`, `{"digits":0}`, `{"digits":129}`, `nope`} {
		if status, _ := call(t, h, "POST", "/codegen/raw", body); status != 400 {
			t.Fatalf("raw %s = %d, want 400", body, status)
		}
	}
}

func TestCreateReplacesExistingCode(t *testing.T) {
	store := newMemStore()
	h := newServer(store)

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
	h := newServer(newMemStore())
	for _, body := range []string{
		`{"digits":6}`,
		`{"owner":"a"}`,
		`{"owner":"a","digits":6,"expiration_seconds":-1}`,
		`{"owner":"a","digits":6,"expiration_seconds":99999999999}`,
	} {
		if status, _ := call(t, h, "POST", "/codegen", body); status != 400 {
			t.Fatalf("create %s = %d, want 400", body, status)
		}
	}
}

func TestValidateConsumesCode(t *testing.T) {
	h := newServer(newMemStore())
	_, c := call(t, h, "POST", "/codegen", `{"owner":"bia","digits":6}`)
	body := `{"owner":"bia","code":"` + c["code"].(string) + `"}`
	if _, out := call(t, h, "POST", "/codegen/validate", body); out["valid"] != true {
		t.Fatal("correct code should be valid")
	}
	if _, out := call(t, h, "POST", "/codegen/validate", body); out["valid"] != false {
		t.Fatal("code should work only once")
	}
}

func TestExpiredCodeIsInvalid(t *testing.T) {
	store := newMemStore()
	s := &server{store: store, now: time.Now}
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
	h := newServer(newMemStore())
	call(t, h, "POST", "/codegen", `{"owner":"davi","digits":6}`)
	if status, _ := call(t, h, "DELETE", "/codegen/davi", ""); status != 204 {
		t.Fatalf("delete = %d, want 204", status)
	}
	if status, _ := call(t, h, "DELETE", "/codegen/davi", ""); status != 404 {
		t.Fatalf("second delete = %d, want 404", status)
	}
}
