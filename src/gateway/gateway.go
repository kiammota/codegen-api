package gateway

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"codegen/models"

	"github.com/gin-gonic/gin"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

const shortCodeCacheTTL = 3 * time.Minute

// Gateway owns the HTTP router, the short-lived in-memory cache, and the
// optional MongoDB collection used for codes that live longer than the cache threshold.
type Gateway struct {
	router     *gin.Engine
	collection *mongo.Collection

	mu       sync.RWMutex
	createMu sync.Mutex
	codes    map[string]models.Code
	owners   map[string]string
}

// New creates a Gateway. Supplying a MongoDB collection enables persistent
// storage for codes whose expiration is greater than three minutes. Without a
// collection, all codes use memory (useful for isolated tests).
func New(collection ...*mongo.Collection) *Gateway {
	gin.SetMode(gin.ReleaseMode)

	router := gin.New()
	router.Use(gin.Recovery())
	router.SetTrustedProxies(nil)

	g := &Gateway{
		router: router,
		codes:  make(map[string]models.Code),
		owners: make(map[string]string),
	}
	if len(collection) > 0 {
		g.collection = collection[0]
	}

	return g
}

// Handler exposes the configured HTTP router for http.Server.
func (g *Gateway) Handler() http.Handler {
	return g.router
}

// StartCleanup runs expiration cleanup on both storage layers at the requested
// interval. The loop stops when ctx is canceled and never starts overlapping
// cleanup queries.
func (g *Gateway) StartCleanup(ctx context.Context, interval time.Duration) <-chan struct{} {
	if interval <= 0 {
		interval = time.Second
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := g.cleanupExpired(ctx); err != nil && ctx.Err() == nil {
					log.Printf("code expiration cleanup failed: %v", err)
				}
			}
		}
	}()
	return done
}
