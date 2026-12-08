package gateway

import (
	"errors"
	"time"

	"codegen/models"
	"codegen/services"
)

var ErrOwnerAlreadyHasCode = errors.New("an active code already exists for this owner")

// createCode creates and stores a code and its associated bearer token.
func (g *Gateway) createCode(req models.CodeGenerateRequest) (string, models.Code, error) {
	codeValue, err := services.GenerateCode(req.Digits)
	if err != nil {
		return "", models.Code{}, err
	}

	token, err := services.GenerateToken()
	if err != nil {
		return "", models.Code{}, err
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	now := time.Now()
	g.removeExpiredLocked(now)
	if _, exists := g.owners[req.Owner]; exists {
		return "", models.Code{}, ErrOwnerAlreadyHasCode
	}

	code := models.Code{
		Owner:             req.Owner,
		Code:              codeValue,
		CreatedAt:         now,
		ExpirationSeconds: req.ExpirationSeconds,
	}

	// A token collision is extraordinarily unlikely, but the store still checks it.
	for {
		if _, collision := g.codes[token]; !collision {
			break
		}
		token, err = services.GenerateToken()
		if err != nil {
			return "", models.Code{}, err
		}
	}

	g.codes[token] = code
	g.owners[req.Owner] = token
	return token, code, nil
}

// getActiveCode returns a code only while its token is valid. Expired entries
// are removed lazily when they are accessed.
func (g *Gateway) getActiveCode(token string) (models.Code, bool) {
	now := time.Now()

	g.mu.RLock()
	code, exists := g.codes[token]
	g.mu.RUnlock()

	if !exists {
		return models.Code{}, false
	}
	if !code.IsExpired(now) {
		return code, true
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	current, stillExists := g.codes[token]
	if stillExists && current.IsExpired(now) {
		g.removeCodeLocked(token)
	}
	return models.Code{}, false
}

// deleteCode revokes a token and removes the associated code.
func (g *Gateway) deleteCode(token string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()

	if _, exists := g.codes[token]; !exists {
		return false
	}
	g.removeCodeLocked(token)
	return true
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
