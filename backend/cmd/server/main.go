package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"seats/internal/httpapi"
	"seats/internal/mailer"
	"seats/internal/migrations"
	"seats/internal/outbox"
	"seats/internal/seed"
	"seats/internal/service"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("server stopped", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	port := envOr("PORT", "8080")
	publicURL := envOr("PUBLIC_URL", "http://localhost:"+port)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := connect(ctx, dbURL, logger)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := migrations.Apply(ctx, pool); err != nil {
		return err
	}
	if os.Getenv("SEED_DEMO_DATA") == "true" {
		if err := seed.Run(ctx, pool, logger, publicURL); err != nil {
			return err
		}
	}

	svcOpts := []service.Option{service.WithPublicURL(publicURL)}
	workerDone := make(chan struct{})
	if smtpAddr := os.Getenv("SMTP_ADDR"); smtpAddr != "" {
		m, err := mailer.NewSMTP(smtpAddr, os.Getenv("SMTP_FROM"))
		if err != nil {
			return err
		}
		worker := outbox.NewWorker(pool, m, logger)
		svcOpts = append(svcOpts, service.WithOutboxNotify(worker.Notify))
		go func() {
			defer close(workerDone)
			worker.Run(ctx)
		}()
		logger.Info("outbox email worker enabled", "smtp_addr", smtpAddr)
	} else {
		close(workerDone)
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           httpapi.NewHandler(service.New(pool, svcOpts...), pool, logger, os.Getenv("STATIC_DIR")),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "url", publicURL)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		stop()
		<-workerDone
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	shutdownErr := srv.Shutdown(shutdownCtx)
	<-workerDone
	return shutdownErr
}

// connect retries briefly so the app tolerates the database still booting.
func connect(ctx context.Context, url string, logger *slog.Logger) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	for attempt := 1; ; attempt++ {
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err = pool.Ping(pingCtx)
		cancel()
		if err == nil {
			return pool, nil
		}
		if attempt == 15 {
			pool.Close()
			return nil, err
		}
		logger.Info("waiting for database", "attempt", attempt, "err", err)
		select {
		case <-ctx.Done():
			pool.Close()
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
