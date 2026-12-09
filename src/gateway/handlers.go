package gateway

import (
	"errors"
	"net/http"

	"codegen/models"
	"codegen/services"

	"github.com/gin-gonic/gin"
)

const authenticatedCodeKey = "authenticated_code"
const authenticatedTokenKey = "authenticated_token"

func (g *Gateway) HandleCodegen(c *gin.Context) {
	var req models.CodeGenerateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	token, code, err := g.createCode(c.Request.Context(), req)
	if err != nil {
		switch {
		case errors.Is(err, ErrOwnerAlreadyHasCode):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		case errors.Is(err, ErrExpirationTooLarge):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		case errors.Is(err, ErrCodeStorageUnavailable):
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "code storage is temporarily unavailable"})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not generate code"})
		}
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"message":            "code generated successfully",
		"owner":              code.Owner,
		"code":               code.Code,
		"token":              token,
		"created_at":         code.CreatedAt,
		"expires_at":         code.ExpiresAt,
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
		"expires_at":         code.ExpiresAt,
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
	c.JSON(http.StatusOK, gin.H{"valid": services.ValidateCode(req.Code, code.Code)})
}

// HandleDeleteCode revokes the authenticated code.
func (g *Gateway) HandleDeleteCode(c *gin.Context) {
	token := c.GetString(authenticatedTokenKey)
	deleted, err := g.deleteCode(c.Request.Context(), token)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "code storage is temporarily unavailable"})
		return
	}
	if !deleted {
		c.JSON(http.StatusNotFound, gin.H{"error": "code not found"})
		return
	}
	c.Status(http.StatusNoContent)
}

func (g *Gateway) HandleHealth(ctx *gin.Context) {
	ctx.JSON(http.StatusOK, gin.H{"status": "ok", "service": "codegen-api"})
}
