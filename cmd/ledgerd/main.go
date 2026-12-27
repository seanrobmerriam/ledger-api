// Command ledgerd runs the ledger API server.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/seanrobmerriam/ledger-api/internal/httpapi"
	"github.com/seanrobmerriam/ledger-api/internal/ledger"
)

func main() {
	addr := flag.String("addr", envOr("LEDGER_ADDR", ":8080"), "listen address")
	dbPath := flag.String("db", envOr("LEDGER_DB", "ledger.db"), `SQLite file, or ":memory:" for a throwaway ledger`)
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(*addr, *dbPath, log); err != nil {
		log.Error("ledgerd stopped", "err", err)
		os.Exit(1)
	}
}

func run(addr, dbPath string, log *slog.Logger) error {
	l, err := ledger.Open(context.Background(), dbPath)
	if err != nil {
		return err
	}
	defer l.Close()

	srv := &http.Server{
		Addr:              addr,
		Handler:           httpapi.New(httpapi.Config{Ledger: l, Logger: log}),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errc := make(chan error, 1)
	go func() {
		log.Info("ledgerd listening", "addr", addr, "db", dbPath)
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
