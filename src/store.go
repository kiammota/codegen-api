package main

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Code is what we persist: one document per owner. The owner is the _id,
// so MongoDB itself guarantees "one code per owner".
type Code struct {
	Owner     string    `bson:"_id"`
	Code      string    `bson:"code"`
	ExpiresAt time.Time `bson:"expires_at"`
	Attempts  int       `bson:"attempts"`
}

// Store is the only thing the handlers know about storage.
type Store interface {
	// Ping verifies that the backing storage is reachable.
	Ping(ctx context.Context) error
	// Put saves the code for its owner, replacing any previous one.
	Put(ctx context.Context, c Code) error
	// Take deletes the owner's code if it matches and has not expired.
	// It reports whether that happened (atomic, so a code works only once).
	Take(ctx context.Context, owner, code string, now time.Time, maxAttempts int) (bool, error)
	// RecordFailure increments the active code's failed validation count and
	// removes it when maxAttempts is reached. Missing/expired codes are ignored.
	RecordFailure(ctx context.Context, owner string, now time.Time, maxAttempts int) error
	// Delete removes the owner's code. It reports whether one existed.
	Delete(ctx context.Context, owner string) (bool, error)
}

type mongoStore struct{ col *mongo.Collection }

func newMongoStore(ctx context.Context, col *mongo.Collection) (*mongoStore, error) {
	if err := col.Database().Client().Ping(ctx, nil); err != nil {
		return nil, err
	}
	// TTL index: MongoDB removes documents once expires_at has passed.
	// (Its background job runs about once a minute, so Take also checks expiry.)
	_, err := col.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "expires_at", Value: 1}},
		Options: options.Index().SetExpireAfterSeconds(0),
	})
	if err != nil {
		return nil, err
	}
	return &mongoStore{col: col}, nil
}

func (s *mongoStore) Ping(ctx context.Context) error {
	return s.col.Database().Client().Ping(ctx, nil)
}

func (s *mongoStore) Put(ctx context.Context, c Code) error {
	_, err := s.col.ReplaceOne(ctx, bson.D{{Key: "_id", Value: c.Owner}}, c,
		options.Replace().SetUpsert(true))
	return err
}

func (s *mongoStore) Take(ctx context.Context, owner, code string, now time.Time, maxAttempts int) (bool, error) {
	res, err := s.col.DeleteOne(ctx, bson.D{
		{Key: "_id", Value: owner},
		{Key: "code", Value: code},
		{Key: "expires_at", Value: bson.D{{Key: "$gt", Value: now}}},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: "attempts", Value: bson.D{{Key: "$lt", Value: maxAttempts}}}},
			bson.D{{Key: "attempts", Value: bson.D{{Key: "$exists", Value: false}}}},
		}},
	})
	if err != nil {
		return false, err
	}
	return res.DeletedCount > 0, nil
}

func (s *mongoStore) RecordFailure(ctx context.Context, owner string, now time.Time, maxAttempts int) error {
	filter := bson.D{
		{Key: "_id", Value: owner},
		{Key: "expires_at", Value: bson.D{{Key: "$gt", Value: now}}},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: "attempts", Value: bson.D{{Key: "$lt", Value: maxAttempts}}}},
			bson.D{{Key: "attempts", Value: bson.D{{Key: "$exists", Value: false}}}},
		}},
	}

	var updated Code
	err := s.col.FindOneAndUpdate(
		ctx,
		filter,
		bson.D{{Key: "$inc", Value: bson.D{{Key: "attempts", Value: 1}}}},
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			// Also clean up a code that reached the limit if a previous cleanup
			// operation failed. The attempts filter protects a replacement code.
			_, cleanupErr := s.col.DeleteOne(ctx, bson.D{
				{Key: "_id", Value: owner},
				{Key: "attempts", Value: bson.D{{Key: "$gte", Value: maxAttempts}}},
			})
			return cleanupErr
		}
		return err
	}

	if updated.Attempts >= maxAttempts {
		// The attempts predicate prevents a concurrent replacement (which resets
		// Attempts to zero) from being deleted by this cleanup.
		_, err = s.col.DeleteOne(ctx, bson.D{
			{Key: "_id", Value: owner},
			{Key: "attempts", Value: bson.D{{Key: "$gte", Value: maxAttempts}}},
		})
		return err
	}
	return nil
}

func (s *mongoStore) Delete(ctx context.Context, owner string) (bool, error) {
	res, err := s.col.DeleteOne(ctx, bson.D{{Key: "_id", Value: owner}})
	if err != nil {
		return false, err
	}
	return res.DeletedCount > 0, nil
}
