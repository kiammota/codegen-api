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
	Owner      string        `bson:"_id"`
	Code       string        `bson:"code"`
	ExpiresAt  time.Time     `bson:"expires_at"`
	Attempts   int           `bson:"attempts"`
	Generation bson.ObjectID `bson:"generation,omitempty"`
	Consumed   bool          `bson:"consumed,omitempty"`
}

// Store is the only thing the handlers know about storage.
type Store interface {
	// Ping verifies that the backing storage is reachable.
	Ping(ctx context.Context) error
	// Put saves a fresh generation of the code for its owner, replacing any previous one.
	Put(ctx context.Context, c Code) error
	// Validate atomically consumes a matching code or records a failed attempt
	// against the same document generation. It reports whether the code matched.
	Validate(ctx context.Context, owner, code string, now time.Time, maxAttempts int) (bool, error)
	// Delete removes the owner's code. It reports whether one existed.
	Delete(ctx context.Context, owner string) (bool, error)
}

type mongoStore struct{ col *mongo.Collection }

func newMongoStore(ctx context.Context, col *mongo.Collection) (*mongoStore, error) {
	if err := col.Database().Client().Ping(ctx, nil); err != nil {
		return nil, err
	}
	// TTL index: MongoDB removes documents once expires_at has passed.
	// Its background job runs about once a minute, so Validate also checks expiry.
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
	// A unique generation lets post-update cleanup distinguish this document
	// from a replacement written concurrently for the same owner.
	c.Generation = bson.NewObjectID()
	c.Attempts = 0
	c.Consumed = false
	_, err := s.col.ReplaceOne(ctx, bson.D{{Key: "_id", Value: c.Owner}}, c,
		options.Replace().SetUpsert(true))
	return err
}

func (s *mongoStore) Validate(ctx context.Context, owner, code string, now time.Time, maxAttempts int) (bool, error) {
	filter := bson.D{
		{Key: "_id", Value: owner},
		{Key: "expires_at", Value: bson.D{{Key: "$gt", Value: now}}},
		{Key: "consumed", Value: bson.D{{Key: "$ne", Value: true}}},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: "attempts", Value: bson.D{{Key: "$lt", Value: maxAttempts}}}},
			bson.D{{Key: "attempts", Value: bson.D{{Key: "$exists", Value: false}}}},
		}},
	}

	matchesCode := bson.D{{Key: "$eq", Value: bson.A{"$code", code}}}
	currentAttempts := bson.D{{Key: "$ifNull", Value: bson.A{"$attempts", 0}}}
	nextAttempt := bson.D{{Key: "$add", Value: bson.A{currentAttempts, 1}}}
	update := mongo.Pipeline{
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "attempts", Value: bson.D{{Key: "$cond", Value: bson.A{matchesCode, currentAttempts, nextAttempt}}}},
			{Key: "consumed", Value: bson.D{{Key: "$cond", Value: bson.A{matchesCode, true, false}}}},
		}}},
	}

	var updated Code
	err := s.col.FindOneAndUpdate(
		ctx,
		filter,
		update,
		options.FindOneAndUpdate().SetReturnDocument(options.After),
	).Decode(&updated)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return false, nil
		}
		return false, err
	}

	matched := updated.Consumed
	if matched || updated.Attempts >= maxAttempts {
		// Never delete by owner alone: Put may already have replaced the document.
		// Older documents without a generation are left for the TTL index; every
		// newly written document receives a generation in Put.
		if !updated.Generation.IsZero() {
			_, err = s.col.DeleteOne(ctx, bson.D{
				{Key: "_id", Value: owner},
				{Key: "generation", Value: updated.Generation},
			})
			if err != nil {
				return false, err
			}
		}
	}
	return matched, nil
}

func (s *mongoStore) Delete(ctx context.Context, owner string) (bool, error) {
	res, err := s.col.DeleteOne(ctx, bson.D{{Key: "_id", Value: owner}})
	if err != nil {
		return false, err
	}
	return res.DeletedCount > 0, nil
}
