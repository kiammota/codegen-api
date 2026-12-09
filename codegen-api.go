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

	log.Printf("Codegen API listening on %s", addr)
	if err := app.Run(addr); err != nil {
		log.Fatalf("server stopped: %v", err)
	}
}
