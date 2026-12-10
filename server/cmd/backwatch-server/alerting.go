package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/alerts"
	"github.com/TirsoTormo/backwatch/server/internal/config"
	"github.com/TirsoTormo/backwatch/server/internal/notify"
	"github.com/TirsoTormo/backwatch/server/internal/rules"
)

// kickingEvaluator runs the rules engine (persisting group state) and then
// nudges the alert loop so a just-ingested report is alerted on promptly
// instead of waiting for the next tick. It implements ingest.Evaluator.
type kickingEvaluator struct {
	base *rules.Engine
	kick chan<- struct{}
}

func (k *kickingEvaluator) Evaluate(ctx context.Context, agentID int64, now time.Time) error {
	err := k.base.Evaluate(ctx, agentID, now)
	// Non-blocking: a pending kick already queued is enough.
	select {
	case k.kick <- struct{}{}:
	default:
	}
	return err
}

// buildNotifier constructs the fan-out notifier from the configured channels.
// With no channels it is an empty MultiNotifier whose Notify is a no-op, so the
// alert engine still runs (and the dashboard still reflects state) without
// sending anything.
func buildNotifier(cfg config.Config) *notify.MultiNotifier {
	var ns []notify.Notifier
	for _, nc := range cfg.Notifiers {
		switch nc.Type {
		case "telegram":
			ns = append(ns, notify.NewTelegram(nc.Token.Reveal(), nc.ChatID, nil))
		case "email":
			ns = append(ns, notify.NewEmail(nc.SMTPHost, nc.SMTPPort, nc.SMTPUsername, nc.SMTPPassword.Reveal(), nc.From, nc.To))
		case "ntfy":
			ns = append(ns, notify.NewNtfy(nc.NtfyServer, nc.NtfyTopic, nc.Token.Reveal(), nil))
		case "discord":
			ns = append(ns, notify.NewDiscord(nc.WebhookURL.Reveal(), nil))
		case "webhook":
			ns = append(ns, notify.NewWebhook(nc.URL, nc.AuthHeader.Reveal(), nil))
		case "resend":
			ns = append(ns, notify.NewResend(nc.APIKey.Reveal(), nc.From, nc.To, nil))
		}
	}
	return &notify.MultiNotifier{Notifiers: ns}
}

func notifierNames(mn *notify.MultiNotifier) string {
	names := make([]string, 0, len(mn.Notifiers))
	for _, n := range mn.Notifiers {
		names = append(names, n.Name())
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ",")
}

// alertMessage renders an alert Notification into a channel-agnostic message.
// Metadata only — the fields already come from the metadata-only rule engine.
func alertMessage(n alerts.Notification) notify.Message {
	var verb string
	switch n.Reason {
	case "firing":
		verb = "ALERT"
	case "reminder":
		verb = "STILL FIRING"
	case "recovery":
		verb = "RECOVERED"
	default:
		verb = strings.ToUpper(n.Reason)
	}
	return notify.Message{
		Title:    fmt.Sprintf("Backwatch %s: %s", verb, n.Kind),
		Body:     n.Message,
		Severity: n.Severity,
	}
}

// dispatchAlerts reconciles alert state once and sends the due notifications.
// A single channel failing is logged, not fatal — the alert state has already
// been persisted by Sync, so the dashboard stays correct regardless.
func dispatchAlerts(ctx context.Context, eng *alerts.Engine, n notify.Notifier, now time.Time, logger *slog.Logger) error {
	notifs, err := eng.Sync(ctx, now)
	if err != nil {
		return err
	}
	for _, m := range notifs {
		if err := n.Notify(ctx, alertMessage(m)); err != nil {
			logger.Error("notification failed", "kind", m.Kind, "reason", m.Reason, "error", err)
		}
	}
	return nil
}

// sendWeeklySummary composes the digest from stored state and sends it.
func sendWeeklySummary(ctx context.Context, eng *alerts.Engine, n notify.Notifier, now time.Time, logger *slog.Logger) {
	d, err := alerts.Compose(ctx, eng.Store, now, eng.AgentDownAfter)
	if err != nil {
		logger.Error("weekly summary compose failed", "error", err)
		return
	}
	title, body := d.Render()
	if err := n.Notify(ctx, notify.Message{Title: title, Body: body, Severity: "info"}); err != nil {
		logger.Error("weekly summary send failed", "error", err)
	}
}

// runAlertLoop drives alert evaluation on a ticker, on each ingest kick, and the
// weekly summary on its schedule, until ctx is cancelled.
func runAlertLoop(ctx context.Context, eng *alerts.Engine, n notify.Notifier, cfg config.Config, kick <-chan struct{}, logger *slog.Logger) {
	ticker := time.NewTicker(cfg.TickInterval.Duration)
	defer ticker.Stop()

	next := alerts.NextWeekly(time.Now(), cfg.Weekday(), cfg.SummaryHour, 0)
	summary := time.NewTimer(time.Until(next))
	defer summary.Stop()
	logger.Info("alert loop started", "next_summary", next.Format(time.RFC3339))

	run := func() {
		if err := dispatchAlerts(ctx, eng, n, time.Now().UTC(), logger); err != nil {
			logger.Error("alert evaluation failed", "error", err)
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run()
		case <-kick:
			run()
		case <-summary.C:
			sendWeeklySummary(ctx, eng, n, time.Now().UTC(), logger)
			next = alerts.NextWeekly(time.Now(), cfg.Weekday(), cfg.SummaryHour, 0)
			summary.Reset(time.Until(next))
		}
	}
}
