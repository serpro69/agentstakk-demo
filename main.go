// Command relay accepts events over HTTP and forwards them to subscribers.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/serpro69/agentstakk-demo/relay"
	"github.com/serpro69/agentstakk-demo/server"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(logger); err != nil {
		logger.Error("relay stopped", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	r := relay.New(relay.Config{
		Subscribers: splitList(os.Getenv("RELAY_SUBSCRIBERS")),
		Workers:     envInt("RELAY_WORKERS", 4),
		QueueSize:   envInt("RELAY_QUEUE_SIZE", 1024),
		MaxAttempts: envInt("RELAY_MAX_ATTEMPTS", 6),
		BaseDelay:   time.Duration(envInt("RELAY_RETRY_BASE_DELAY_MS", 1000)) * time.Millisecond,
		MaxInFlight: envInt("RELAY_MAX_IN_FLIGHT", 4096),
		Client:      &http.Client{Timeout: 10 * time.Second},
		Logger:      logger,
	})
	r.Start(context.Background())
	defer r.Close()

	srv := &http.Server{
		Addr:              envOr("RELAY_ADDR", ":8080"),
		Handler:           server.New(r),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	logger.Info("relay listening", "addr", srv.Addr)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(key)); err == nil && n > 0 {
		return n
	}
	return def
}
