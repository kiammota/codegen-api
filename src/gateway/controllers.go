package gateway

import (
	"context"
	"errors"
	"fmt"
	"time"

	"codegen/models"
	"codegen/services"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

var ErrOwnerAlreadyHasCode = errors.New("an active code already exists for this owner")
var ErrCodeStorageUnavailable = errors.New("code storage is unavailable")
var ErrExpirationTooLarge = errors.New("expiration_seconds exceeds the supported maximum")

const maxExpirationSeconds = uint64((1<<63 - 1) / 1_000_000_000)

// createCode stores short-lived codes in memory and longer-lived codes in
// MongoDB. The create lock preserves the one-active-code-per-owner rule within
// this API instance across both storage layers.
func (g *Gateway) createCode(ctx context.Context, req models.CodeGenerateRequest) (string, models.Code, error) {
	if req.ExpirationSeconds > maxExpirationSeconds {
		return "", models.Code{}, ErrExpirationTooLarge
	}

	codeValue, err := services.GenerateCode(req.Digits)
	if err != nil {
		return "", models.Code{}, err
	}

	token, err := services.GenerateToken()
	if err != nil {
		return "", models.Code{}, err
	}

	g.createMu.Lock()
	defer g.createMu.Unlock()

	now := time.Now().UTC()
	g.mu.Lock()
	g.removeExpiredLocked(now)
	_, cachedOwnerExists := g.owners[req.Owner]
	g.mu.Unlock()
	if cachedOwnerExists {
		return "", models.Code{}, ErrOwnerAlreadyHasCode
	}

	if g.collection != nil {
		var existing models.Code
		err := g.collection.FindOne(ctx, bson.D{{Key: "owner", Value: req.Owner}}).Decode(&existing)
		switch {
		case err == nil:
			if !existing.IsExpired(now) {
				return "", models.Code{}, ErrOwnerAlreadyHasCode
			}
			if _, err := g.collection.DeleteOne(ctx, bson.D{{Key: "token", Value: existing.Token}}); err != nil {
				return "", models.Code{}, fmt.Errorf("%w: remove expired owner code: %w", ErrCodeStorageUnavailable, err)
			}
		case errors.Is(err, mongo.ErrNoDocuments):
			// No active persistent code exists for this owner.
		case err != nil:
			return "", models.Code{}, fmt.Errorf("%w: find existing owner code: %w", ErrCodeStorageUnavailable, err)
		}
	}

	code := models.Code{
		Token:             token,
		Owner:             req.Owner,
		Code:              codeValue,
		CreatedAt:         now,
		ExpirationSeconds: req.ExpirationSeconds,
		ExpiresAt:         now.Add(time.Duration(req.ExpirationSeconds) * time.Second),
	}

	// Codes expiring within three minutes remain in process memory. Longer-lived
	// codes are persisted so they survive restarts.
	if g.collection == nil || req.ExpirationSeconds <= uint64(shortCodeCacheTTL/time.Second) {
		g.mu.Lock()
		g.codes[token] = code
		g.owners[req.Owner] = token
		g.mu.Unlock()
		return token, code, nil
	}

	if _, err := g.collection.InsertOne(ctx, code); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return "", models.Code{}, ErrOwnerAlreadyHasCode
		}
		return "", models.Code{}, fmt.Errorf("%w: persist generated code: %w", ErrCodeStorageUnavailable, err)
	}

	return token, code, nil
}

// getActiveCode checks the memory cache first, then MongoDB.
func (g *Gateway) getActiveCode(ctx context.Context, token string) (models.Code, bool, error) {
	now := time.Now()

	g.mu.RLock()
	code, exists := g.codes[token]
	g.mu.RUnlock()

	if exists {
		if !code.IsExpired(now) {
			return code, true, nil
		}
		g.mu.Lock()
		current, stillExists := g.codes[token]
		if stillExists && current.IsExpired(now) {
			g.removeCodeLocked(token)
		}
		g.mu.Unlock()
		return models.Code{}, false, nil
	}

	if g.collection == nil {
		return models.Code{}, false, nil
	}

	var persistent models.Code
	if err := g.collection.FindOne(ctx, bson.D{{Key: "token", Value: token}}).Decode(&persistent); err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return models.Code{}, false, nil
		}
		return models.Code{}, false, fmt.Errorf("find code by token: %w", err)
	}

	if persistent.IsExpired(now) {
		if _, err := g.collection.DeleteOne(ctx, bson.D{{Key: "token", Value: token}}); err != nil {
			return models.Code{}, false, fmt.Errorf("delete expired code: %w", err)
		}
		return models.Code{}, false, nil
	}

	return persistent, true, nil
}

// deleteCode revokes a token from whichever storage layer contains it.
func (g *Gateway) deleteCode(ctx context.Context, token string) (bool, error) {
	g.mu.Lock()
	if _, exists := g.codes[token]; exists {
		g.removeCodeLocked(token)
		g.mu.Unlock()
		return true, nil
	}
	g.mu.Unlock()

	if g.collection == nil {
		return false, nil
	}

	result, err := g.collection.DeleteOne(ctx, bson.D{{Key: "token", Value: token}})
	if err != nil {
		return false, fmt.Errorf("revoke code: %w", err)
	}
	return result.DeletedCount > 0, nil
}

func (g *Gateway) cleanupExpired(ctx context.Context) error {
	now := time.Now()

	g.mu.Lock()
	g.removeExpiredLocked(now)
	g.mu.Unlock()

	if g.collection == nil {
		return nil
	}

	_, err := g.collection.DeleteMany(ctx, bson.D{{Key: "expires_at", Value: bson.D{{Key: "$lte", Value: now}}}})
	if err != nil {
		return fmt.Errorf("delete expired MongoDB codes: %w", err)
	}
	return nil
}

func (g *Gateway) removeExpiredLocked(now time.Time) {
	for token, code := range g.codes {
		if code.IsExpired(now) {
			g.removeCodeLocked(token)
		}
	}
}

func (g *Gateway) removeCodeLocked(token string) {
	code, exists := g.codes[token]
	if !exists {
		return
	}
	delete(g.codes, token)
	if ownerToken, exists := g.owners[code.Owner]; exists && ownerToken == token {
		delete(g.owners, code.Owner)
	}
}
