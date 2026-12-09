package gateway

import (
	"context"
	"errors"
	"testing"
	"time"

	"codegen/models"
)

func TestCreateCodeEnforcesOwnerUniquenessAndRevocation(t *testing.T) {
	app := New()
	request := models.CodeGenerateRequest{
		Owner:             "controller-test-owner",
		Digits:            12,
		ExpirationSeconds: 300,
	}

	token, code, err := app.createCode(context.Background(), request)
	if err != nil {
		t.Fatalf("createCode: %v", err)
	}
	if len(token) != 64 {
		t.Fatalf("token length = %d, want 64", len(token))
	}
	if len(code.Code) != request.Digits {
		t.Fatalf("code length = %d, want %d", len(code.Code), request.Digits)
	}

	if _, _, err := app.createCode(context.Background(), request); !errors.Is(err, ErrOwnerAlreadyHasCode) {
		t.Fatalf("second createCode error = %v, want ErrOwnerAlreadyHasCode", err)
	}

	deleted, err := app.deleteCode(context.Background(), token)
	if err != nil {
		t.Fatalf("deleteCode: %v", err)
	}
	if !deleted {
		t.Fatal("deleteCode should revoke an existing token")
	}
	if _, exists, err := app.getActiveCode(context.Background(), token); err != nil {
		t.Fatalf("getActiveCode: %v", err)
	} else if exists {
		t.Fatal("revoked token should not return an active code")
	}

	if _, _, err := app.createCode(context.Background(), request); err != nil {
		t.Fatalf("owner should be able to create a new code after revocation: %v", err)
	}
}

func TestExpiredCodeIsRemovedFromBothIndexes(t *testing.T) {
	app := New()
	createdAt := time.Now().Add(-2 * time.Second)
	app.codes["expired-token"] = models.Code{
		Owner:             "expired-owner",
		Code:              "123456",
		CreatedAt:         createdAt,
		ExpirationSeconds: 1,
	}
	app.owners["expired-owner"] = "expired-token"

	if _, exists, err := app.getActiveCode(context.Background(), "expired-token"); err != nil {
		t.Fatalf("getActiveCode: %v", err)
	} else if exists {
		t.Fatal("expired token should not return a code")
	}
	if _, exists := app.codes["expired-token"]; exists {
		t.Fatal("expired code should be removed")
	}
	if _, exists := app.owners["expired-owner"]; exists {
		t.Fatal("expired owner's index should be removed")
	}
}

func TestCreateCodeRejectsUnsupportedExpiration(t *testing.T) {
	app := New()
	request := models.CodeGenerateRequest{
		Owner:             "expiration-limit-owner",
		Digits:            6,
		ExpirationSeconds: maxExpirationSeconds + 1,
	}

	if _, _, err := app.createCode(context.Background(), request); !errors.Is(err, ErrExpirationTooLarge) {
		t.Fatalf("createCode error = %v, want ErrExpirationTooLarge", err)
	}
}
