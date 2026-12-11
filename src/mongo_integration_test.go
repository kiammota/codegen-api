package main

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// This test intentionally uses a real MongoDB server. CI supplies an
// authenticated MongoDB service through CODEGEN_TEST_MONGODB_URI; local runs
// skip it unless the same variable is configured.
func TestMongoStoreIntegration(t *testing.T) {
	uri := os.Getenv("CODEGEN_TEST_MONGODB_URI")
	if uri == "" {
		t.Skip("set CODEGEN_TEST_MONGODB_URI to run MongoDB integration tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatalf("connect to MongoDB: %v", err)
	}
	defer func() {
		disconnectCtx, disconnectCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer disconnectCancel()
		if err := client.Disconnect(disconnectCtx); err != nil {
			t.Errorf("disconnect MongoDB: %v", err)
		}
	}()

	database := client.Database("codegen-codes")
	collection := database.Collection("integration_" + bson.NewObjectID().Hex())
	defer func() {
		if err := collection.Drop(context.Background()); err != nil {
			t.Errorf("drop integration collection: %v", err)
		}
	}()

	store, err := newMongoStore(ctx, collection)
	if err != nil {
		t.Fatalf("initialize MongoDB store: %v", err)
	}
	if err := store.Ping(ctx); err != nil {
		t.Fatalf("ping MongoDB store: %v", err)
	}

	now := time.Now().UTC()
	const maxAttempts = 2
	if err := store.Put(ctx, Code{Owner: "integration-user", Code: "123456", ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatalf("put code: %v", err)
	}

	valid, err := store.Validate(ctx, "integration-user", "000000", now, maxAttempts)
	if err != nil || valid {
		t.Fatalf("first wrong code = (%v, %v), want (false, nil)", valid, err)
	}

	var persisted Code
	if err := collection.FindOne(ctx, bson.D{{Key: "_id", Value: "integration-user"}}).Decode(&persisted); err != nil {
		t.Fatalf("read failed-attempt counter: %v", err)
	}
	if persisted.Attempts != 1 {
		t.Fatalf("persisted attempts = %d, want 1", persisted.Attempts)
	}

	valid, err = store.Validate(ctx, "integration-user", "123456", now, maxAttempts)
	if err != nil || !valid {
		t.Fatalf("correct code = (%v, %v), want (true, nil)", valid, err)
	}
	valid, err = store.Validate(ctx, "integration-user", "123456", now, maxAttempts)
	if err != nil || valid {
		t.Fatalf("consumed code = (%v, %v), want (false, nil)", valid, err)
	}

	if err := store.Put(ctx, Code{Owner: "lockout-user", Code: "654321", ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatalf("put lockout code: %v", err)
	}
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		valid, err := store.Validate(ctx, "lockout-user", fmt.Sprintf("%06d", attempt), now, maxAttempts)
		if err != nil || valid {
			t.Fatalf("wrong attempt %d = (%v, %v), want (false, nil)", attempt, valid, err)
		}
	}
	var lockedOut Code
	err = collection.FindOne(ctx, bson.D{{Key: "_id", Value: "lockout-user"}}).Decode(&lockedOut)
	if err == nil {
		t.Fatalf("lockout document still exists after %d attempts: %+v", maxAttempts, lockedOut)
	}
	if err != nil && err != mongo.ErrNoDocuments {
		t.Fatalf("check lockout cleanup: %v", err)
	}

	if err := store.Put(ctx, Code{Owner: "replace-user", Code: "111111", ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatalf("put replacement baseline: %v", err)
	}
	if _, err := store.Validate(ctx, "replace-user", "000000", now, maxAttempts); err != nil {
		t.Fatalf("record failure before replacement: %v", err)
	}
	if err := store.Put(ctx, Code{Owner: "replace-user", Code: "222222", ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatalf("replace code: %v", err)
	}
	valid, err = store.Validate(ctx, "replace-user", "222222", now, maxAttempts)
	if err != nil || !valid {
		t.Fatalf("replacement code after failed old attempt = (%v, %v), want (true, nil)", valid, err)
	}
}
