package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfgPath, err := resolveConfigPath()
	if err != nil {
		return err
	}
	cfg, created, err := loadOrCreateConfig(cfgPath)
	if err != nil {
		return err
	}
	if created {
		log.Printf("generated default config at %s", cfgPath)
	} else {
		log.Printf("loaded config from %s", cfgPath)
	}

	addr := env("CODEGEN_ADDR", ":3060")
	uri := env("MONGODB_URI", "mongodb://localhost:27017")
	apiToken := env("CODEGEN_API_TOKEN", "")
	if len(apiToken) < 32 || strings.TrimSpace(apiToken) != apiToken {
		return errors.New("CODEGEN_API_TOKEN must be set to at least 32 characters with no surrounding whitespace")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return err
	}
	defer func() {
		disCtx, disCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer disCancel()
		if err := client.Disconnect(disCtx); err != nil {
			log.Printf("mongo disconnect: %v", err)
		}
	}()

	store, err := newMongoStore(ctx, client.Database("codegen-codes").Collection("codes"))
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           newServer(store, cfg.Limits, apiToken),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	stop, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-stop.Done()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("http shutdown: %v", err)
		}
	}()

	log.Printf("listening on %s", addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-shutdownDone
	return nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
