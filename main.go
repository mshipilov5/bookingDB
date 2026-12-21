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
)

const defaultDatabaseURL = "postgres://booking:booking@127.0.0.1:55432/booking?sslmode=disable"

func main() {
	if err := run(); err != nil {
		slog.Error("bookingDB остановлен", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	store, err := openStore(startup, env("DATABASE_URL", defaultDatabaseURL))
	cancel()
	if err != nil {
		return err
	}
	defer store.pool.Close()

	if err := store.initAdmin(ctx); err != nil {
		return err
	}
	server := &http.Server{
		Addr:              env("ADDR", "127.0.0.1:8088"),
		Handler:           newHandler(store),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}

	serverError := make(chan error, 1)
	go func() {
		slog.Info("bookingDB", "url", "http://"+server.Addr)
		serverError <- server.ListenAndServe()
	}()

	select {
	case err := <-serverError:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	//ctrl c
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
