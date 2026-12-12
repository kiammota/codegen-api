package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "check" {
		report, err := runCheck(os.Args[2:])
		if report != "" {
			_, _ = fmt.Fprint(os.Stdout, report)
		}
		if err != nil {
			os.Exit(1)
		}
		return
	}

	if err := run(); err != nil {
		slog.Error("application stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	cfgPath, err := resolveConfigPath()
	if err != nil {
		return err
	}
	cfg, created, err := loadOrCreateConfig(cfgPath)
	if err != nil {
		return err
	}
	if created {
		slog.Info("generated default configuration", "path", cfgPath)
	} else {
		slog.Info("loaded configuration", "path", cfgPath)
	}

	templatesDir := os.Getenv("CODEGEN_TEMPLATES_DIR")
	templates, err := loadTemplatesDir(templatesDir)
	if err != nil {
		return fmt.Errorf("load templates: %w", err)
	}
	if templates != nil {
		st := templates.stats()
		slog.Info("loaded email templates", "dir", templatesDir, "services", st.Services, "templates", st.Templates, "locales", st.Locales)
	}

	smtpCfg, err := loadSMTPConfigFromEnv()
	if err != nil {
		return fmt.Errorf("configure SMTP: %w", err)
	}
	var sender Sender
	if smtpCfg == nil {
		slog.Info("email delivery disabled")
	} else {
		s, err := newSMTPSender(smtpCfg)
		if err != nil {
			return fmt.Errorf("initialize SMTP sender: %w", err)
		}
		sender = s
		slog.Info("email delivery enabled", "host", smtpCfg.Host, "port", smtpCfg.Port, "security", smtpCfg.Security, "timeout", smtpCfg.Timeout.String())
	}

	addr := env("CODEGEN_ADDR", ":3060")
	uri := os.Getenv("MONGODB_URI")
	if uri == "" {
		return errors.New("MONGODB_URI must be configured (use an authenticated MongoDB connection; TLS is required in production)")
	}
	adminToken := os.Getenv("CODEGEN_ADMIN_TOKEN")
	if len(adminToken) < 32 {
		return errors.New("CODEGEN_ADMIN_TOKEN must be set to at least 32 characters")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetServerSelectionTimeout(8 * time.Second))
	if err != nil {
		return fmt.Errorf("connect to MongoDB: %w", err)
	}
	defer func() {
		disCtx, disCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer disCancel()
		if err := client.Disconnect(disCtx); err != nil {
			slog.Error("MongoDB disconnect failed", "error", err)
		}
	}()

	store, err := newMongoStore(ctx, client.Database("codegen-codes"))
	if err != nil {
		return fmt.Errorf("initialize MongoDB store: %w", err)
	}
	server := &http.Server{
		Addr:              addr,
		Handler:           newServerWithEmail(store, cfg.Limits, adminToken, templates, sender),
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
		if err := server.Shutdown(shutdownCtx); err != nil {
			slog.Error("HTTP shutdown failed", "error", err)
		}
	}()

	slog.Info("HTTP server listening", "address", addr)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-shutdownDone
	return nil
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
