package gateway

// RegisterRoutes registers the public creation endpoint and protected endpoints.
func (g *Gateway) RegisterRoutes() {

	g.router.GET("/codegen", g.HandleHealth)
	g.router.POST("/codegen", g.HandleCodegen)

	protected := g.router.Group("/code")
	protected.Use(g.AuthMiddleware())
	protected.GET("/current", g.HandleGetCode)
	protected.POST("/validate", g.HandleValidateCode)
	protected.DELETE("/current", g.HandleDeleteCode)
}

// Run starts the HTTP server.
func (g *Gateway) Run(addr string) error {
	return g.router.Run(addr)
}
