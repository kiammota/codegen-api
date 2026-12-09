package main

import (
	"log"
	"os"

	"codegen/gateway"
)

func main() {
	addr := os.Getenv("CODEGEN_ADDR")
	if addr == "" {
		addr = ":3060"
	}

	app := gateway.New()
	app.RegisterRoutes()

	log.Println("🚀 Codegen API is up and running")
	log.Printf("🌐 Listening on %s", addr)
	log.Println("📦 Service ready to generate and validate codes")

	if err := app.Run(addr); err != nil {
		log.Fatalf("server stopped: %v", err)
	}
}
