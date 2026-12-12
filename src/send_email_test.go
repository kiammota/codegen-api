package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeSender struct {
	mu   sync.Mutex
	sent []Message
	err  error
	hook func()
}

func (f *fakeSender) Send(_ context.Context, m Message) error {
	if f.hook != nil {
		f.hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, m)
	return nil
}

func (f *fakeSender) messages() []Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Message, len(f.sent))
	copy(out, f.sent)
	return out
}

func testCatalog(t *testing.T) *templateCatalog {
	t.Helper()
	cat, err := loadTemplatesDir(filepath.Join("testdata", "templates", "valid"))
	if err != nil {
		t.Fatalf("load test templates: %v", err)
	}
	return cat
}

func TestSendEmailSuccessAndSingleUseValidation(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	h := newServerWithEmail(store, testLimits(), testAdminToken, testCatalog(t), sender)

	body := `{"owner":"user-123","to":"maria@example.com","digits":6,"expiration_seconds":300,"template":"login","locale":"pt-BR","variables":{"name":"Maria"}}`
	status, res, _ := request(t, h, http.MethodPost, "/codegen/send/email", body, testAlphaKey)
	if status != http.StatusOK {
		t.Fatalf("send = %d %v", status, res)
	}
	if res["sent"] != true || res["channel"] != "email" || res["service"] != "alpha" || res["owner"] != "user-123" {
		t.Fatalf("unexpected response: %v", res)
	}
	if _, hasCode := res["code"]; hasCode {
		t.Fatalf("response must never contain code: %v", res)
	}

	msgs := sender.messages()
	if len(msgs) != 1 {
		t.Fatalf("sent messages = %d, want 1", len(msgs))
	}
	re := regexp.MustCompile(`\b[0-9]{6}\b`)
	code := re.FindString(msgs[0].Text)
	if code == "" {
		t.Fatalf("6-digit code not found in body: %q", msgs[0].Text)
	}

	status, valRes, _ := request(t, h, http.MethodPost, "/codegen/validate", `{"owner":"user-123","code":"`+code+`"}`, testAlphaKey)
	if status != http.StatusOK || valRes["valid"] != true {
		t.Fatalf("validate = %d %v", status, valRes)
	}
	status, valRes, _ = request(t, h, http.MethodPost, "/codegen/validate", `{"owner":"user-123","code":"`+code+`"}`, testAlphaKey)
	if status != http.StatusOK || valRes["valid"] != false {
		t.Fatalf("second validate = %d %v", status, valRes)
	}
}

func TestSendEmailInvalidAddresses(t *testing.T) {
	h := newServerWithEmail(newMemStore(), testLimits(), testAdminToken, testCatalog(t), &fakeSender{})
	longLocal := strings.Repeat("a", 250) + "@b.com"
	for _, to := range []string{
		"",
		"a@b.com, c@d.com",
		"Maria <maria@example.com>",
		"maria@example.com\r\nBcc: evil@example.com",
		"maria@localhost",
		longLocal,
	} {
		body := `{"owner":"u1","to":` + `"` + strings.ReplaceAll(strings.ReplaceAll(to, "\r", `\r`), "\n", `\n`) + `"` + `,"digits":6,"template":"login","variables":{"name":"Maria"}}`
		status, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", body, testAlphaKey)
		if status != http.StatusBadRequest {
			t.Fatalf("to=%q status=%d, want 400", to, status)
		}
	}
}

func TestSendEmailVariableValidation(t *testing.T) {
	h := newServerWithEmail(newMemStore(), testLimits(), testAdminToken, testCatalog(t), &fakeSender{})

	cases := []struct {
		name string
		body string
	}{
		{"undeclared_key", `{"owner":"u1","to":"a@b.com","digits":6,"template":"login","variables":{"name":"A","extra":"B"}}`},
		{"missing_key", `{"owner":"u1","to":"a@b.com","digits":6,"template":"login","variables":{}}`},
		{"control_char", `{"owner":"u1","to":"a@b.com","digits":6,"template":"login","variables":{"name":"A\nB"}}`},
		{"too_long", `{"owner":"u1","to":"a@b.com","digits":6,"template":"login","variables":{"name":"` + strings.Repeat("x", 257) + `"}}`},
		{"reserved_override", `{"owner":"u1","to":"a@b.com","digits":6,"template":"login","variables":{"name":"A","code":"999999"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", tc.body, testAlphaKey)
			if status != http.StatusBadRequest {
				t.Fatalf("%s = %d, want 400", tc.name, status)
			}
		})
	}

	// Too many variables (>20)
	var pairs []string
	for i := 0; i < 21; i++ {
		pairs = append(pairs, `"k`+string(rune('a'+i))+`":"v"`)
	}
	tooMany := `{"owner":"u1","to":"a@b.com","digits":6,"template":"login","variables":{` + strings.Join(pairs, ",") + `}}`
	if status, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", tooMany, testAlphaKey); status != http.StatusBadRequest {
		t.Fatalf("too many vars = %d, want 400", status)
	}
}

func TestSendEmailStatusCodesAndIsolation(t *testing.T) {
	dir := t.TempDir()
	noDefault := `service: alpha
templates:
  login:
    variables: [name]
    email:
      en:
        from_name: Alpha
        subject: Code
        text: "Hi {{.name}} {{.code}}"
`
	if err := os.WriteFile(filepath.Join(dir, "alpha.yaml"), []byte(noDefault), 0o644); err != nil {
		t.Fatal(err)
	}
	cat, err := loadTemplatesDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	h := newServerWithEmail(newMemStore(), testLimits(), testAdminToken, cat, &fakeSender{})

	// Unknown template -> 404
	if st, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", `{"owner":"u","to":"a@b.com","digits":6,"template":"missing","variables":{"name":"A"}}`, testAlphaKey); st != http.StatusNotFound {
		t.Fatalf("unknown template = %d, want 404", st)
	}
	// Unavailable locale -> 400
	if st, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", `{"owner":"u","to":"a@b.com","digits":6,"template":"login","locale":"pt-BR","variables":{"name":"A"}}`, testAlphaKey); st != http.StatusBadRequest {
		t.Fatalf("unavailable locale = %d, want 400", st)
	}
	// Service B cannot use service A's template -> 404
	if st, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", `{"owner":"u","to":"a@b.com","digits":6,"template":"login","locale":"en","variables":{"name":"A"}}`, testBetaKey); st != http.StatusNotFound {
		t.Fatalf("cross-service template = %d, want 404", st)
	}
	// Unauthenticated -> 401
	if st, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", `{"owner":"u","to":"a@b.com","digits":6,"template":"login","variables":{"name":"A"}}`, ""); st != http.StatusUnauthorized {
		t.Fatalf("unauth = %d, want 401", st)
	}
	// Unknown JSON field -> 400
	if st, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", `{"owner":"u","to":"a@b.com","digits":6,"template":"login","variables":{"name":"A"},"extra":1}`, testAlphaKey); st != http.StatusBadRequest {
		t.Fatalf("unknown field = %d, want 400", st)
	}

	// Email not configured -> 503
	hDisabled := newServer(newMemStore(), testLimits(), testAdminToken)
	if st, _, _ := request(t, hDisabled, http.MethodPost, "/codegen/send/email", `{"owner":"u","to":"a@b.com","digits":6,"template":"login","variables":{"name":"A"}}`, testAlphaKey); st != http.StatusServiceUnavailable {
		t.Fatalf("disabled = %d, want 503", st)
	}
}

func TestSendEmailProviderFailureRollbacksCodeAndCooldown(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{err: errors.New("smtp 550 failed")}
	h := newServerWithEmail(store, testLimits(), testAdminToken, testCatalog(t), sender)

	body := `{"owner":"u1","to":"a@b.com","digits":6,"template":"login","variables":{"name":"A"}}`
	st, res, _ := request(t, h, http.MethodPost, "/codegen/send/email", body, testAlphaKey)
	if st != http.StatusBadGateway || res["sent"] != false {
		t.Fatalf("provider failure = %d %v", st, res)
	}
	if _, exists := store.codes[scopedKey("alpha", "u1")]; exists {
		t.Fatal("failed send must delete stored code")
	}

	// Immediate retry must succeed when provider recovers (cooldown was released).
	sender.err = nil
	st, res, _ = request(t, h, http.MethodPost, "/codegen/send/email", body, testAlphaKey)
	if st != http.StatusOK || res["sent"] != true {
		t.Fatalf("retry after failure = %d %v", st, res)
	}
}

func TestSendEmailCooldownPreservesExistingCode(t *testing.T) {
	store := newMemStore()
	sender := &fakeSender{}
	h := newServerWithEmail(store, testLimits(), testAdminToken, testCatalog(t), sender)

	body := `{"owner":"u1","to":"a@b.com","digits":6,"template":"login","variables":{"name":"A"}}`
	st, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", body, testAlphaKey)
	if st != http.StatusOK {
		t.Fatalf("first send = %d", st)
	}
	code := regexp.MustCompile(`\b[0-9]{6}\b`).FindString(sender.messages()[0].Text)

	st, res, hdr := request(t, h, http.MethodPost, "/codegen/send/email", body, testAlphaKey)
	if st != http.StatusTooManyRequests || hdr.Get("Retry-After") == "" || res["retry_after_seconds"] == nil {
		t.Fatalf("cooldown = %d %v %v", st, res, hdr)
	}

	// Existing code must still validate true (rate limit happened before Put).
	st, valRes, _ := request(t, h, http.MethodPost, "/codegen/validate", `{"owner":"u1","code":"`+code+`"}`, testAlphaKey)
	if st != http.StatusOK || valRes["valid"] != true {
		t.Fatalf("validate after 429 = %d %v", st, valRes)
	}
}

func TestSendEmailRecipientHourlyLimitCaseInsensitiveAndServiceScoped(t *testing.T) {
	limits := testLimits()
	limits.SendMaxPerRecipientPerHour = 2

	dir := t.TempDir()
	for _, svc := range []string{"alpha", "beta"} {
		content := "service: " + svc + "\ndefault_locale: en\ntemplates:\n  login:\n    variables: [name]\n    email:\n      en:\n        from_name: S\n        subject: Code\n        text: \"{{.code}}\"\n"
		if err := os.WriteFile(filepath.Join(dir, svc+".yaml"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cat, err := loadTemplatesDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	h := newServerWithEmail(newMemStore(), limits, testAdminToken, cat, &fakeSender{})

	for i, owner := range []string{"o1", "o2"} {
		addr := "Maria@Example.com"
		if i == 1 {
			addr = "maria@example.com"
		}
		st, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", `{"owner":"`+owner+`","to":"`+addr+`","digits":6,"template":"login","variables":{"name":"A"}}`, testAlphaKey)
		if st != http.StatusOK {
			t.Fatalf("send %d = %d", i+1, st)
		}
	}
	// 3rd send in alpha to same address -> 429
	st, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", `{"owner":"o3","to":"MARIA@EXAMPLE.COM","digits":6,"template":"login","variables":{"name":"A"}}`, testAlphaKey)
	if st != http.StatusTooManyRequests {
		t.Fatalf("3rd send = %d, want 429", st)
	}
	// Beta is unaffected
	st, _, _ = request(t, h, http.MethodPost, "/codegen/send/email", `{"owner":"o3","to":"maria@example.com","digits":6,"template":"login","variables":{"name":"A"}}`, testBetaKey)
	if st != http.StatusOK {
		t.Fatalf("beta send = %d, want 200", st)
	}
}

func TestSendEmailRollbackDoesNotDeleteNewerCode(t *testing.T) {
	store := newMemStore()
	var sender *fakeSender
	sender = &fakeSender{
		err: errors.New("smtp error"),
		hook: func() {
			// Simulate a newer code stored for the same owner while SMTP is in flight.
			_ = store.Put(context.Background(), Code{
				Service:   "alpha",
				Owner:     "u1",
				Code:      "654321",
				ExpiresAt: time.Now().UTC().Add(time.Minute),
			})
		},
	}
	h := newServerWithEmail(store, testLimits(), testAdminToken, testCatalog(t), sender)

	st, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", `{"owner":"u1","to":"a@b.com","digits":6,"template":"login","variables":{"name":"A"}}`, testAlphaKey)
	if st != http.StatusBadGateway {
		t.Fatalf("send = %d, want 502", st)
	}
	st, valRes, _ := request(t, h, http.MethodPost, "/codegen/validate", `{"owner":"u1","code":"654321"}`, testAlphaKey)
	if st != http.StatusOK || valRes["valid"] != true {
		t.Fatalf("newer code should still validate: %d %v", st, valRes)
	}
}

func TestSendEmailLogsMaskAddressAndOmitCodeAndMetricsRouteIsConstant(t *testing.T) {
	var logBuf bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(oldLogger)

	sender := &fakeSender{}
	h := newServerWithEmail(newMemStore(), testLimits(), testAdminToken, testCatalog(t), sender)

	st, _, _ := request(t, h, http.MethodPost, "/codegen/send/email", `{"owner":"u1","to":"secret.person@example.com","digits":6,"template":"login","variables":{"name":"Maria"}}`, testAlphaKey)
	if st != http.StatusOK {
		t.Fatalf("send = %d", st)
	}

	code := regexp.MustCompile(`\b[0-9]{6}\b`).FindString(sender.messages()[0].Text)
	logs := logBuf.String()
	if strings.Contains(logs, code) {
		t.Fatalf("logs leaked verification code %q: %s", code, logs)
	}
	if strings.Contains(logs, "secret.person@example.com") {
		t.Fatalf("logs leaked full email address: %s", logs)
	}
	if !strings.Contains(logs, "s***@example.com") {
		t.Fatalf("expected masked email in logs: %s", logs)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+testAdminToken)
	h.ServeHTTP(rec, req)
	metricsBody := rec.Body.String()
	if !strings.Contains(metricsBody, `route="POST /codegen/send/email"`) {
		t.Fatalf("missing constant route label in metrics:\n%s", metricsBody)
	}
	if !strings.Contains(metricsBody, `codegen_deliveries_total{channel="email",service="alpha",result="sent"} 1`) {
		t.Fatalf("missing delivery counter in metrics:\n%s", metricsBody)
	}

	// Also verify fallback routeLabel directly (e.g. before mux pattern is attached).
	r := httptest.NewRequest(http.MethodPost, "/codegen/send/email", nil)
	if got := routeLabel(r); got != "POST /codegen/send/email" {
		t.Fatalf("routeLabel fallback = %q, want POST /codegen/send/email", got)
	}
}
