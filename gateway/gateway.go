package gateway

import (
	"sync"

	"codegen/models"

	"github.com/gin-gonic/gin"
)

// Gateway owns the HTTP router and the in-memory code store.
type Gateway struct {
	router *gin.Engine
	mu     sync.RWMutex
	codes  map[string]models.Code
	owners map[string]string
}

// New creates a Gateway with an empty in-memory store.
func New() *Gateway {
	return &Gateway{
		router: gin.Default(),
		codes:  make(map[string]models.Code),
		owners: make(map[string]string),
	}
}
