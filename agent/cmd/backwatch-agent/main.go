// Command backwatch-agent runs inside the network, reads Proxmox Backup Server
// read-only, and pushes metadata-only reports to the backwatch server over
// outbound HTTPS. See agent/LICENSE (MIT).
//
// Subcommands:
//
//	version          print the binary version and report schema version
//	run [flags]      load config, read PBS, and POST reports to the server
//
// run flags:
//
//	--config <path>  path to the YAML config (default ""; env-only is allowed)
//	--once           run a single poll cycle and exit, instead of looping
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/TirsoTormo/backwatch/agent/internal/collect"
	"github.com/TirsoTormo/backwatch/agent/internal/config"
	"github.com/TirsoTormo/backwatch/agent/internal/pbs"
	"github.com/TirsoTormo/backwatch/agent/internal/sender"
	"github.com/TirsoTormo/backwatch/shared/report"
)

// version is overridden at build time via -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	switch os.Args[1] {
	case "version":
		fmt.Printf("backwatch-agent %s (report schema v%d)\n", version, report.Version)
	case "run":
		if err := runCmd(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "backwatch-agent:", err)
			os.Exit(1)
		}
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, "usage: backwatch-agent <version|run> [flags]\n")
}

// runCmd parses the `run` subcommand flags, loads config, and hands off to
// runAgent. Flag or config errors return before any polling starts.
func runCmd(args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	cfgPath := fs.String("config", "", "path to YAML config file (env-only if empty)")
	once := fs.Bool("once", false, "run a single poll cycle and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	// Stop cleanly on SIGINT/SIGTERM. Harmless for --once (it returns first).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	return runAgent(ctx, cfg, *once, logger)
}

// agentID returns a stable identifier for this agent. We use the OS hostname;
// it is stable across restarts and human-recognizable in the dashboard. The
// server also derives the agent from its auth token, so this is informational.
// If the hostname cannot be read we fall back to "unknown-agent".
func agentID() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unknown-agent"
	}
	return h
}

// runAgent builds the PBS client and runs the poll loop. It logs the redacted
// config at startup (never raw secrets). With once=true it runs one cycle and
// returns; otherwise it ticks every cfg.PollInterval until ctx is cancelled.
//
// If the PBS client cannot be constructed we still attempt to send one
// unreachable report so the server learns the agent is alive but blind, then
// carry on (looping) or return (once).
func runAgent(ctx context.Context, cfg config.Config, once bool, logger *slog.Logger) error {
	id := agentID()
	logger.Info("backwatch-agent starting",
		"version", version,
		"agent_id", id,
		"once", once,
		"config", cfg.String(), // redacted; secrets self-redact
	)

	client, clientErr := pbs.NewClient(
		cfg.PBS.BaseURL,
		cfg.PBS.TokenID,
		cfg.PBS.TokenSecret.Reveal(),
		cfg.PBS.Fingerprint,
	)
	if clientErr != nil {
		// Alive but blind: tell the server rather than going silent.
		logger.Error("pbs client construction failed; sending unreachable report", "err", clientErr)
	}

	cycle := func() {
		runOnce(ctx, client, clientErr, cfg, id, time.Now(), logger)
	}

	if once {
		cycle()
		// A send failure is logged inside runOnce, not returned: --once exits 0
		// so cron-style callers do not thrash on a transient server outage.
		return nil
	}

	cycle() // first cycle immediately, then on the ticker
	ticker := time.NewTicker(cfg.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			logger.Info("shutting down", "reason", ctx.Err())
			return nil
		case <-ticker.C:
			cycle()
		}
	}
}

// runOnce performs a single poll cycle: build a report from PBS and send it.
//
// When client is nil (construction failed, carried in clientErr), it builds and
// sends a Reachable=false report instead of reading PBS. Collect never panics
// and always yields a sendable report, so this always attempts a send. A send
// failure is logged, not returned: the caller decides what a failed send means.
func runOnce(ctx context.Context, client *pbs.Client, clientErr error, cfg config.Config, id string, now time.Time, logger *slog.Logger) {
	opts := collect.Options{
		AgentID: id,
		// Node = "localhost" for now; the real PBS node name is its hostname.
		// TODO(verify): discover the node name (e.g. GET /nodes) — see the
		// "Node name in the tasks route" note in docs/pbs-api-notes.md.
		Node:      "localhost",
		Anonymize: cfg.AnonymizeNames,
	}

	var rep report.Report
	if client == nil {
		rep = report.Report{
			ReportVersion: report.Version,
			AgentID:       id,
			SentAt:        now.UTC().Format(time.RFC3339),
			PBS: report.PBSStatus{
				Node:      opts.Node,
				Reachable: false,
				Error:     fmt.Sprintf("pbs client unavailable: %v", clientErr),
			},
			Datastores:  []report.Datastore{},
			Groups:      []report.Group{},
			FailedTasks: []report.FailedTask{},
		}
	} else {
		rep = collect.Build(ctx, client, opts, now)
	}

	if !rep.PBS.Reachable {
		logger.Warn("PBS unreachable; reporting blind", "err", rep.PBS.Error)
	} else {
		logger.Info("PBS read ok",
			"datastores", len(rep.Datastores),
			"groups", len(rep.Groups),
			"failed_tasks", len(rep.FailedTasks),
		)
	}

	if err := sender.Send(ctx, cfg.ServerURL, cfg.AgentToken.Reveal(), rep); err != nil {
		// A context cancellation during shutdown is expected, not an alarm.
		if errors.Is(err, context.Canceled) {
			logger.Info("send cancelled during shutdown")
			return
		}
		logger.Error("send report failed", "err", err)
		return
	}
	logger.Info("report sent", "reachable", rep.PBS.Reachable)
}
