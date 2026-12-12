package main

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Code belongs to exactly one service and one owner inside that service.
type Code struct {
	Service    string    `bson:"service" json:"service"`
	Owner      string    `bson:"owner" json:"owner"`
	Code       string    `bson:"code" json:"code"`
	ExpiresAt  time.Time `bson:"expires_at" json:"expires_at"`
	Attempts   int       `bson:"attempts" json:"attempts"`
	Generation string    `bson:"generation" json:"-"`
	Consumed   bool      `bson:"consumed" json:"-"`
}

// Service stores only a SHA-256 digest of the consumer's API key.
type Service struct {
	Name        string    `bson:"_id" json:"service"`
	Description string    `bson:"description,omitempty" json:"description,omitempty"`
	KeyHash     string    `bson:"key_hash" json:"-"`
	Active      bool      `bson:"active" json:"active"`
	CreatedAt   time.Time `bson:"created_at" json:"created_at"`
	UpdatedAt   time.Time `bson:"updated_at" json:"updated_at"`
}

type Store interface {
	Ping(context.Context) error
	AuthenticateService(context.Context, string) (string, bool, error)
	CreateService(context.Context, Service) error
	ListServices(context.Context) ([]Service, error)
	RotateServiceKey(context.Context, string, string, time.Time) (bool, error)
	RevokeService(context.Context, string, time.Time) (bool, error)
	Put(context.Context, Code) error
	PutWithGeneration(context.Context, Code) (string, error)
	Validate(context.Context, string, string, string, time.Time, int) (bool, error)
	Delete(context.Context, string, string) (bool, error)
	DeleteGeneration(context.Context, string, string, string) (bool, error)
	AcquireSendSlot(context.Context, string, time.Time, time.Duration) (bool, time.Duration, error)
	ReleaseSendSlot(context.Context, string, time.Time) error
	AllowRecipient(context.Context, string, time.Time, time.Duration, int) (bool, error)
}

type mongoStore struct {
	codes      *mongo.Collection
	services   *mongo.Collection
	deliveries *mongo.Collection
}

func newMongoStore(ctx context.Context, db *mongo.Database) (*mongoStore, error) {
	if err := db.Client().Ping(ctx, nil); err != nil {
		return nil, err
	}
	codes := db.Collection("codes")
	services := db.Collection("services")
	deliveries := db.Collection("deliveries")

	// Preserve pre-multiservice records and assign them to the reserved legacy service.
	_, err := codes.UpdateMany(ctx, bson.D{{Key: "service", Value: bson.D{{Key: "$exists", Value: false}}}}, mongo.Pipeline{
		{{Key: "$set", Value: bson.D{
			{Key: "service", Value: "legacy"},
			{Key: "owner", Value: bson.D{{Key: "$toString", Value: "$_id"}}},
			{Key: "generation", Value: bson.D{{Key: "$concat", Value: bson.A{"legacy:", bson.D{{Key: "$toString", Value: "$_id"}}}}}},
			{Key: "attempts", Value: bson.D{{Key: "$ifNull", Value: bson.A{"$attempts", 0}}}},
			{Key: "consumed", Value: false},
		}}},
	})
	if err != nil {
		return nil, err
	}

	_, err = codes.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "service", Value: 1}, {Key: "owner", Value: 1}}, Options: options.Index().SetUnique(true).SetName("service_owner_unique")},
		{Keys: bson.D{{Key: "expires_at", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)},
	})
	if err != nil {
		return nil, err
	}
	_, err = services.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "key_hash", Value: 1}},
		Options: options.Index().SetUnique(true).SetName("service_key_hash_unique"),
	})
	if err != nil {
		return nil, err
	}
	_, err = deliveries.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "expires_at", Value: 1}},
		Options: options.Index().SetExpireAfterSeconds(0),
	})
	if err != nil {
		return nil, err
	}
	return &mongoStore{codes: codes, services: services, deliveries: deliveries}, nil
}

func (s *mongoStore) Ping(ctx context.Context) error {
	return s.codes.Database().Client().Ping(ctx, nil)
}

func (s *mongoStore) AuthenticateService(ctx context.Context, keyHash string) (string, bool, error) {
	var item struct {
		Name string `bson:"_id"`
	}
	err := s.services.FindOne(ctx, bson.D{{Key: "key_hash", Value: keyHash}, {Key: "active", Value: true}}, options.FindOne().SetProjection(bson.D{{Key: "_id", Value: 1}})).Decode(&item)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return item.Name, true, nil
}

func (s *mongoStore) CreateService(ctx context.Context, item Service) error {
	_, err := s.services.InsertOne(ctx, item)
	return err
}

func (s *mongoStore) ListServices(ctx context.Context) ([]Service, error) {
	cur, err := s.services.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	items := make([]Service, 0)
	if err := cur.All(ctx, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *mongoStore) RotateServiceKey(ctx context.Context, name, keyHash string, now time.Time) (bool, error) {
	res, err := s.services.UpdateOne(ctx, bson.D{{Key: "_id", Value: name}}, bson.D{{Key: "$set", Value: bson.D{{Key: "key_hash", Value: keyHash}, {Key: "active", Value: true}, {Key: "updated_at", Value: now}}}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount > 0, nil
}

func (s *mongoStore) RevokeService(ctx context.Context, name string, now time.Time) (bool, error) {
	res, err := s.services.UpdateOne(ctx, bson.D{{Key: "_id", Value: name}}, bson.D{{Key: "$set", Value: bson.D{{Key: "active", Value: false}, {Key: "updated_at", Value: now}}}})
	if err != nil {
		return false, err
	}
	return res.MatchedCount > 0, nil
}

func (s *mongoStore) Put(ctx context.Context, item Code) error {
	_, err := s.PutWithGeneration(ctx, item)
	return err
}

func (s *mongoStore) PutWithGeneration(ctx context.Context, item Code) (string, error) {
	item.Generation = bson.NewObjectID().Hex()
	item.Attempts = 0
	item.Consumed = false
	_, err := s.codes.ReplaceOne(ctx,
		bson.D{{Key: "service", Value: item.Service}, {Key: "owner", Value: item.Owner}},
		item,
		options.Replace().SetUpsert(true),
	)
	if err != nil {
		return "", err
	}
	return item.Generation, nil
}

// Validate updates the matched record atomically. Cleanup is generation-scoped,
// so a concurrent Put cannot have its replacement removed by an older validation.
func (s *mongoStore) Validate(ctx context.Context, service, owner, code string, now time.Time, maxAttempts int) (bool, error) {
	filter := bson.D{
		{Key: "service", Value: service},
		{Key: "owner", Value: owner},
		{Key: "expires_at", Value: bson.D{{Key: "$gt", Value: now}}},
		{Key: "consumed", Value: bson.D{{Key: "$ne", Value: true}}},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: "attempts", Value: bson.D{{Key: "$lt", Value: maxAttempts}}}},
			bson.D{{Key: "attempts", Value: bson.D{{Key: "$exists", Value: false}}}},
		}},
	}
	update := mongo.Pipeline{{{Key: "$set", Value: bson.D{
		{Key: "consumed", Value: bson.D{{Key: "$eq", Value: bson.A{"$code", code}}}},
		{Key: "attempts", Value: bson.D{{Key: "$cond", Value: bson.A{
			bson.D{{Key: "$eq", Value: bson.A{"$code", code}}},
			bson.D{{Key: "$ifNull", Value: bson.A{"$attempts", 0}}},
			bson.D{{Key: "$add", Value: bson.A{bson.D{{Key: "$ifNull", Value: bson.A{"$attempts", 0}}}, 1}}},
		}}}},
	}}}}
	var updated Code
	err := s.codes.FindOneAndUpdate(ctx, filter, update, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&updated)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	valid := updated.Consumed
	if valid || updated.Attempts >= maxAttempts {
		_, err = s.codes.DeleteOne(ctx, bson.D{
			{Key: "service", Value: service},
			{Key: "owner", Value: owner},
			{Key: "generation", Value: updated.Generation},
		})
		if err != nil {
			return false, err
		}
	}
	return valid, nil
}

func (s *mongoStore) Delete(ctx context.Context, service, owner string) (bool, error) {
	res, err := s.codes.DeleteOne(ctx, bson.D{{Key: "service", Value: service}, {Key: "owner", Value: owner}})
	if err != nil {
		return false, err
	}
	return res.DeletedCount > 0, nil
}

func (s *mongoStore) DeleteGeneration(ctx context.Context, service, owner, generation string) (bool, error) {
	res, err := s.codes.DeleteOne(ctx, bson.D{
		{Key: "service", Value: service},
		{Key: "owner", Value: owner},
		{Key: "generation", Value: generation},
	})
	if err != nil {
		return false, err
	}
	return res.DeletedCount > 0, nil
}

func (s *mongoStore) AcquireSendSlot(ctx context.Context, key string, now time.Time, cooldown time.Duration) (bool, time.Duration, error) {
	for attempt := 0; attempt < 2; attempt++ {
		filter := bson.D{
			{Key: "_id", Value: key},
			{Key: "available_at", Value: bson.D{{Key: "$lte", Value: now}}},
		}
		update := bson.D{{Key: "$set", Value: bson.D{
			{Key: "available_at", Value: now.Add(cooldown)},
			{Key: "expires_at", Value: now.Add(cooldown + time.Hour)},
		}}}
		_, err := s.deliveries.UpdateOne(ctx, filter, update, options.UpdateOne().SetUpsert(true))
		if err == nil {
			return true, 0, nil
		}
		if !mongo.IsDuplicateKeyError(err) {
			return false, 0, err
		}

		var doc struct {
			AvailableAt time.Time `bson:"available_at"`
		}
		err = s.deliveries.FindOne(ctx, bson.D{{Key: "_id", Value: key}}).Decode(&doc)
		if errors.Is(err, mongo.ErrNoDocuments) {
			continue
		}
		if err != nil {
			return false, 0, err
		}
		retryAfter := doc.AvailableAt.Sub(now)
		if retryAfter <= 0 {
			continue
		}
		return false, retryAfter, nil
	}
	return false, time.Second, nil
}

func (s *mongoStore) ReleaseSendSlot(ctx context.Context, key string, _ time.Time) error {
	_, err := s.deliveries.DeleteOne(ctx, bson.D{{Key: "_id", Value: key}})
	return err
}

func (s *mongoStore) AllowRecipient(ctx context.Context, key string, now time.Time, window time.Duration, max int) (bool, error) {
	var doc struct {
		Count int `bson:"count"`
	}
	err := s.deliveries.FindOneAndUpdate(
		ctx,
		bson.D{{Key: "_id", Value: key}},
		bson.D{
			{Key: "$inc", Value: bson.D{{Key: "count", Value: 1}}},
			{Key: "$setOnInsert", Value: bson.D{{Key: "expires_at", Value: now.Add(window + 2*time.Hour)}}},
		},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&doc)
	if err != nil {
		return false, err
	}
	return doc.Count <= max, nil
}
