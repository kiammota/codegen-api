package gateway

import (
	"errors"
	"net/http"
	"strings"

	"codegen/models"
	"codegen/services"

	"github.com/gin-gonic/gin"
)

const authenticatedCodeKey = "authenticated_code"
const authenticatedTokenKey = "authenticated_token"

// HandleCodegen creates a code and returns the bearer token needed to access it.
func (g *Gateway) HandleCodegen(c *gin.Context) {
	var req models.CodeGenerateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	token, code, err := g.createCode(req)
	if err != nil {
		switch {
		case errors.Is(err, ErrOwnerAlreadyHasCode):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not generate code"})
		}
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"message":            "code generated successfully",
		"owner":              code.Owner,
		"token":              token,
		"created_at":         code.CreatedAt,
		"expiration_seconds": code.ExpirationSeconds,
	})
}

// HandleGetCode returns the code associated with the authenticated token.
func (g *Gateway) HandleGetCode(c *gin.Context) {
	code := c.MustGet(authenticatedCodeKey).(models.Code)
	c.JSON(http.StatusOK, gin.H{
		"owner":              code.Owner,
		"code":               code.Code,
		"created_at":         code.CreatedAt,
		"expiration_seconds": code.ExpirationSeconds,
	})
}

// HandleValidateCode validates a submitted code against the authenticated record.
func (g *Gateway) HandleValidateCode(c *gin.Context) {
	var req models.CodeValidateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	code := c.MustGet(authenticatedCodeKey).(models.Code)
	c.JSON(http.StatusOK, gin.H{
		"valid": services.ValidateCode(req.Code, code.Code),
	})
}

// HandleDeleteCode revokes the authenticated token and its code.
func (g *Gateway) HandleDeleteCode(c *gin.Context) {
	token := c.MustGet(authenticatedTokenKey).(string)
	if !g.deleteCode(token) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired access token"})
		return
	}
	c.Status(http.StatusNoContent)
}

// AuthMiddleware requires a valid, unexpired bearer token.
func (g *Gateway) AuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		parts := strings.Fields(c.GetHeader("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing or invalid bearer token"})
			return
		}

		token := parts[1]
		code, exists := g.getActiveCode(token)
		if !exists {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired access token"})
			return
		}

		c.Set(authenticatedTokenKey, token)
		c.Set(authenticatedCodeKey, code)
		c.Next()
	}
}

func (g *Gateway) HandleHealth(ctx *gin.Context) {
	ctx.JSON(http.StatusOK, gin.H{
		"status":  "ok",
		"service": "codegen-api",
	})
}
