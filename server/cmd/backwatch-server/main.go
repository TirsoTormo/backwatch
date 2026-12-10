// Command backwatch-server receives agent reports, stores them in SQLite,
// runs the rule engine, and serves the password-gated htmx dashboard.
// See server/LICENSE (AGPL-3.0).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/config"
	"github.com/TirsoTormo/backwatch/server/internal/ingest"
	"github.com/TirsoTormo/backwatch/server/internal/rules"
	"github.com/TirsoTormo/backwatch/server/internal/store"
	"github.com/TirsoTormo/backwatch/server/internal/web"
	"github.com/TirsoTormo/backwatch/shared/report"
)

const (
	defaultConfigPath = "/etc/backwatch/server.yaml"
	readHeaderTimeout = 10 * time.Second
	shutdownTimeout   = 10 * time.Second
)

// version is overridden at build time via -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if code := run(os.Args[1:], os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	switch args[0] {
	case "version":
		printVersion(stdout)
		return 0
	case "agent-token":
		if len(args) < 2 || args[1] != "add" {
			printUsage(stderr)
			return 2
		}
		return runAgentTokenAdd(args[2:], stdout, stderr)
	case "serve":
		return runServe(args[1:], stderr)
	default:
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: backwatch-server <version|agent-token add|serve> [flags]")
}

func printVersion(w io.Writer) {
	fmt.Fprintf(w, "backwatch-server %s (report schema v%d)\n", version, report.Version)
}

func runAgentTokenAdd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent-token add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	name := fs.String("name", "", "human-readable agent name")
	cfgPath := fs.String("config", defaultConfigPath, "path to YAML config file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "backwatch-server: unexpected arguments: %v\n", fs.Args())
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(stderr, "backwatch-server:", err)
		return 1
	}

	ctx := context.Background()
	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		fmt.Fprintln(stderr, "backwatch-server:", err)
		return 1
	}
	defer st.Close()

	token, err := ingest.GenerateToken()
	if err != nil {
		fmt.Fprintln(stderr, "backwatch-server:", err)
		return 1
	}
	id, err := st.AddAgent(ctx, *name, ingest.HashToken(token))
	if err != nil {
		fmt.Fprintln(stderr, "backwatch-server:", err)
		return 1
	}

	fmt.Fprintf(stdout, "Agent ID: %d\n", id)
	fmt.Fprintf(stdout, "Token:    %s\n", token)
	fmt.Fprintln(stdout, "Save this token in your agent's config now; it will not be shown again.")
	return 0
}

func runServe(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", defaultConfigPath, "path to YAML config file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "backwatch-server: unexpected arguments: %v\n", fs.Args())
		return 2
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(stderr, "backwatch-server:", err)
		return 1
	}

	logger := slog.New(slog.NewTextHandler(stderr, nil))
	logger.Info("backwatch-server starting",
		"version", version,
		"config", cfg.Redacted(),
	)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		logger.Error("open store failed", "error", err)
		return 1
	}
	defer st.Close()

	eng := rules.New(st)
	mux := newMuxWithLogger(st, eng, cfg.AdminPassword.Reveal(), logger)
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: readHeaderTimeout,
	}

	if err := serveWithShutdown(ctx, srv, logger); err != nil {
		logger.Error("server error", "error", err)
		return 1
	}
	return 0
}

// newMux wires the ingest endpoint and the password-gated dashboard onto one
// ServeMux. Longest-match ensures /api/v1/reports takes precedence over /.
func newMux(st *store.Store, eng *rules.Engine, adminPassword string) *http.ServeMux {
	return newMuxWithLogger(st, eng, adminPassword, nil)
}

func newMuxWithLogger(st *store.Store, eng *rules.Engine, adminPassword string, logger *slog.Logger) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/api/v1/reports", ingest.Handler(st, eng, logger))
	mux.Handle("/", web.Handler(st, eng, adminPassword))
	return mux
}

func serveWithShutdown(ctx context.Context, srv *http.Server, logger *slog.Logger) error {
	errCh := make(chan error, 1)
	go func() {
		logger.Info("server listening", "addr", srv.Addr)
		err := srv.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		logger.Info("shutting down", "reason", ctx.Err())
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}
		if err := <-errCh; err != nil {
			return err
		}
		logger.Info("server stopped")
		return nil
	}
}
