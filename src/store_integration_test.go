package main

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// This test exercises the real MongoDB driver and indexes. CI supplies a MongoDB service;
// local runs can opt in with CODEGEN_TEST_MONGODB_URI.
func TestMongoStoreIntegration(t *testing.T) {
	uri := os.Getenv("CODEGEN_TEST_MONGODB_URI")
	if uri == "" {
		t.Skip("CODEGEN_TEST_MONGODB_URI is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetServerSelectionTimeout(8 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Disconnect(context.Background()) }()
	dbName := "codegen_test_" + bson.NewObjectID().Hex()
	db := client.Database(dbName)
	defer func() { _ = db.Drop(context.Background()) }()

	// Seed an old-format document to verify automatic migration into service=legacy.
	_, err = db.Collection("codes").InsertOne(ctx, bson.D{
		{Key: "_id", Value: "old-owner"}, {Key: "code", Value: "123456"},
		{Key: "expires_at", Value: time.Now().UTC().Add(time.Minute)}, {Key: "attempts", Value: 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	store, err := newMongoStore(ctx, db)
	if err != nil {
		t.Fatal(err)
	}

	valid, err := store.Validate(ctx, "legacy", "old-owner", "123456", time.Now().UTC(), 5)
	if err != nil || !valid {
		t.Fatalf("legacy migrated validation = %v, %v", valid, err)
	}

	// The compound index must permit one owner in different services but reject
	// a second document for the same service/owner pair.
	indexExpiry := time.Now().UTC().Add(time.Minute)
	if err := store.Put(ctx, Code{Service: "integration", Owner: "unique-owner", Code: "111111", ExpiresAt: indexExpiry}); err != nil {
		t.Fatal(err)
	}
	_, duplicateErr := store.codes.InsertOne(ctx, bson.D{
		{Key: "service", Value: "integration"}, {Key: "owner", Value: "unique-owner"},
		{Key: "code", Value: "222222"}, {Key: "expires_at", Value: indexExpiry},
	})
	if !mongo.IsDuplicateKeyError(duplicateErr) {
		t.Fatalf("compound service/owner index did not reject duplicate: %v", duplicateErr)
	}

	keyHash := hashServiceKey("integration-key")
	now := time.Now().UTC()
	if err := store.CreateService(ctx, Service{Name: "integration", KeyHash: keyHash, Active: true, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	name, ok, err := store.AuthenticateService(ctx, keyHash)
	if err != nil || !ok || name != "integration" {
		t.Fatalf("authenticate = %q %v %v", name, ok, err)
	}

	for _, service := range []string{"integration", "other"} {
		if err := store.Put(ctx, Code{Service: service, Owner: "same-owner", Code: "654321", ExpiresAt: now.Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	valid, err = store.Validate(ctx, "integration", "same-owner", "654321", now, 5)
	if err != nil || !valid {
		t.Fatalf("scoped validate = %v, %v", valid, err)
	}
	valid, err = store.Validate(ctx, "other", "same-owner", "654321", now, 5)
	if err != nil || !valid {
		t.Fatalf("other service must retain independent code: %v, %v", valid, err)
	}

	// Wrong attempts are persisted atomically and invalidate the code at the limit.
	if err := store.Put(ctx, Code{Service: "integration", Owner: "attempt-owner", Code: "333333", ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		got, validateErr := store.Validate(ctx, "integration", "attempt-owner", "999999", time.Now().UTC(), 2)
		if validateErr != nil || got {
			t.Fatalf("wrong attempt %d = %v, %v", attempt+1, got, validateErr)
		}
	}
	got, err := store.Validate(ctx, "integration", "attempt-owner", "333333", time.Now().UTC(), 2)
	if err != nil || got {
		t.Fatalf("code should be removed at max attempts: %v, %v", got, err)
	}

	// Concurrent validations of one code must have exactly one successful consumer.
	if err := store.Put(ctx, Code{Service: "integration", Owner: "concurrent-owner", Code: "777777", ExpiresAt: now.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}
	const validators = 24
	var wg sync.WaitGroup
	results := make(chan bool, validators)
	errorsCh := make(chan error, validators)
	for i := 0; i < validators; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, validateErr := store.Validate(ctx, "integration", "concurrent-owner", "777777", time.Now().UTC(), 5)
			if validateErr != nil {
				errorsCh <- validateErr
				return
			}
			results <- got
		}()
	}
	wg.Wait()
	close(results)
	close(errorsCh)
	for validateErr := range errorsCh {
		t.Fatalf("concurrent validate: %v", validateErr)
	}
	successes := 0
	for got := range results {
		if got {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent validations succeeded %d times, want exactly 1", successes)
	}

	if found, err := store.Delete(ctx, "integration", "missing"); err != nil || found {
		t.Fatalf("delete missing = %v, %v", found, err)
	}
}
