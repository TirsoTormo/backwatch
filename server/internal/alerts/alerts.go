// Package alerts implements the Backwatch alert state machine.
//
// It reconciles the rule engine's point-in-time conditions and agent-level
// liveness/PBS-reachability checks against persisted alert rows to emit
// deduplicated firing, reminder, and recovery notifications.
package alerts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/rules"
	"github.com/TirsoTormo/backwatch/server/internal/store"
)

const (
	defaultReminderInterval = 6 * time.Hour
	defaultAgentDownAfter   = 15 * time.Minute
)

// Notification is a due message the dispatcher (T3/T5) will send. Metadata only.
type Notification struct {
	AgentID  int64
	Kind     string // "late","failed","verify_failed",...,"agent_unreadable","agent_down"
	Subject  string // stable identity: "group:<id>" | "datastore:<name>" | "" (agent-level)
	Severity string // "warning" | "critical"
	Message  string
	Reason   string // "firing" | "reminder" | "recovery"
	At       time.Time
}

// Engine reconciles active conditions against persisted alert state.
type Engine struct {
	Store            *store.Store
	Rules            *rules.Engine
	ReminderInterval time.Duration // default 6h
	AgentDownAfter   time.Duration // default 15m
}

// New returns an Engine configured with default reminder and agent-down thresholds.
func New(st *store.Store, r *rules.Engine) *Engine {
	return &Engine{
		Store:            st,
		Rules:            r,
		ReminderInterval: defaultReminderInterval,
		AgentDownAfter:   defaultAgentDownAfter,
	}
}

type alertKey struct {
	agentID int64
	kind    string
	subject string
}

type desiredAlert struct {
	agentID  int64
	kind     string
	subject  string
	severity string
	message  string
}

// Sync reconciles persisted alert state against the current conditions for
// every agent and returns the notifications that are due now. It is
// idempotent: calling it repeatedly without state change yields no
// notifications (until a reminder is due). `now` is injected for testing.
func (e *Engine) Sync(ctx context.Context, now time.Time) ([]Notification, error) {
	agents, err := e.Store.ListAgents(ctx)
	if err != nil {
		return nil, fmt.Errorf("alerts: list agents: %w", err)
	}

	staleAgents, err := e.Store.AgentsStaleSince(ctx, now.Add(-e.AgentDownAfter))
	if err != nil {
		return nil, fmt.Errorf("alerts: list stale agents: %w", err)
	}
	staleSet := make(map[int64]bool, len(staleAgents))
	for _, a := range staleAgents {
		staleSet[a.ID] = true
	}

	desired := make(map[alertKey]desiredAlert)
	agentLabels := make(map[int64]string, len(agents))
	for _, a := range agents {
		label := agentLabel(a)
		agentLabels[a.ID] = label
		if err := e.collectAgentDesired(ctx, a, label, staleSet[a.ID], now, desired); err != nil {
			return nil, err
		}
	}

	orderedKeys := sortedDesiredKeys(desired)
	var notifications []Notification

	for _, k := range orderedKeys {
		n, due, err := e.reconcileDesired(ctx, desired[k], now)
		if err != nil {
			return nil, err
		}
		if due {
			notifications = append(notifications, n)
		}
	}

	recoveries, err := e.resolveCleared(ctx, desired, agentLabels, now)
	if err != nil {
		return nil, err
	}
	notifications = append(notifications, recoveries...)

	sortNotifications(notifications)
	return notifications, nil
}

func (e *Engine) collectAgentDesired(
	ctx context.Context,
	a store.Agent,
	label string,
	isStale bool,
	now time.Time,
	desired map[alertKey]desiredAlert,
) error {
	// Skip group/disk/PBS checks when the agent itself is dark to avoid an alert storm.
	if isStale {
		msg := fmt.Sprintf("agent %s has never reported", label)
		if a.LastReportAt.Valid && a.LastReportAt.String != "" {
			if lastReport, err := time.Parse(time.RFC3339, a.LastReportAt.String); err == nil {
				msg = fmt.Sprintf("agent %s has not reported in %s", label, now.Sub(lastReport).Round(time.Minute))
			}
		}
		d := desiredAlert{
			agentID:  a.ID,
			kind:     "agent_down",
			subject:  "",
			severity: string(rules.SeverityCritical),
			message:  msg,
		}
		desired[alertKey{agentID: d.agentID, kind: d.kind, subject: d.subject}] = d
		return nil
	}

	// Keep evaluating cached group/disk conditions alongside agent_unreadable
	// because stale-cached group state can still be informative.
	if a.PBSReachable.Valid && !a.PBSReachable.Bool {
		errText := "unknown"
		if a.PBSError.Valid && a.PBSError.String != "" {
			errText = a.PBSError.String
		}
		d := desiredAlert{
			agentID:  a.ID,
			kind:     "agent_unreadable",
			subject:  "",
			severity: string(rules.SeverityCritical),
			message:  fmt.Sprintf("agent %s cannot read PBS: %s", label, errText),
		}
		desired[alertKey{agentID: d.agentID, kind: d.kind, subject: d.subject}] = d
	}

	conds, err := e.Rules.Conditions(ctx, a.ID, now)
	if err != nil {
		return fmt.Errorf("alerts: rules conditions for agent %d: %w", a.ID, err)
	}
	for _, c := range conds {
		subj := conditionSubject(c)
		d := desiredAlert{
			agentID:  a.ID,
			kind:     c.Kind,
			subject:  subj,
			severity: string(c.Severity),
			message:  c.Message,
		}
		desired[alertKey{agentID: d.agentID, kind: d.kind, subject: d.subject}] = d
	}
	return nil
}

func (e *Engine) reconcileDesired(ctx context.Context, d desiredAlert, now time.Time) (Notification, bool, error) {
	existing, err := e.Store.GetAlert(ctx, d.agentID, d.kind, d.subject)
	nowStr := now.UTC().Format(time.RFC3339)
	msgVal := sql.NullString{String: d.message, Valid: d.message != ""}

	if errors.Is(err, store.ErrNotFound) || (err == nil && existing.State == "resolved") {
		// Note: store.UpsertAlert preserves first_seen on conflict across episodes;
		// passing nowStr sets it for new rows and resets all episode fields.
		if _, err := e.Store.UpsertAlert(ctx, store.Alert{
			AgentID:       d.agentID,
			Kind:          d.kind,
			Subject:       d.subject,
			State:         "firing",
			Severity:      d.severity,
			Message:       msgVal,
			FirstSeen:     nowStr,
			LastSeen:      nowStr,
			LastNotified:  sql.NullString{String: nowStr, Valid: true},
			NotifiedCount: 1,
		}); err != nil {
			return Notification{}, false, fmt.Errorf("alerts: upsert firing alert: %w", err)
		}
		return Notification{
			AgentID:  d.agentID,
			Kind:     d.kind,
			Subject:  d.subject,
			Severity: d.severity,
			Message:  d.message,
			Reason:   "firing",
			At:       now,
		}, true, nil
	}
	if err != nil {
		return Notification{}, false, fmt.Errorf("alerts: get alert: %w", err)
	}

	due, err := e.reminderDue(existing, now)
	if err != nil {
		return Notification{}, false, err
	}

	lastNotified := existing.LastNotified
	notifiedCount := existing.NotifiedCount
	if due {
		lastNotified = sql.NullString{String: nowStr, Valid: true}
		notifiedCount++
	}

	if _, err := e.Store.UpsertAlert(ctx, store.Alert{
		AgentID:       d.agentID,
		Kind:          d.kind,
		Subject:       d.subject,
		State:         "firing",
		Severity:      d.severity,
		Message:       msgVal,
		FirstSeen:     existing.FirstSeen,
		LastSeen:      nowStr,
		LastNotified:  lastNotified,
		NotifiedCount: notifiedCount,
	}); err != nil {
		return Notification{}, false, fmt.Errorf("alerts: update firing alert: %w", err)
	}

	if !due {
		return Notification{}, false, nil
	}
	return Notification{
		AgentID:  d.agentID,
		Kind:     d.kind,
		Subject:  d.subject,
		Severity: d.severity,
		Message:  d.message,
		Reason:   "reminder",
		At:       now,
	}, true, nil
}

func (e *Engine) reminderDue(existing store.Alert, now time.Time) (bool, error) {
	if !existing.LastNotified.Valid || existing.LastNotified.String == "" {
		return true, nil
	}
	lastNotified, err := time.Parse(time.RFC3339, existing.LastNotified.String)
	if err != nil {
		return false, fmt.Errorf("alerts: parse last_notified %q: %w", existing.LastNotified.String, err)
	}
	return now.Sub(lastNotified) >= e.ReminderInterval, nil
}

func (e *Engine) resolveCleared(
	ctx context.Context,
	desired map[alertKey]desiredAlert,
	agentLabels map[int64]string,
	now time.Time,
) ([]Notification, error) {
	firing, err := e.Store.ListFiringAlerts(ctx)
	if err != nil {
		return nil, fmt.Errorf("alerts: list firing alerts: %w", err)
	}

	var recoveries []Notification
	for _, a := range firing {
		k := alertKey{agentID: a.AgentID, kind: a.Kind, subject: a.Subject}
		if _, ok := desired[k]; ok {
			continue
		}
		if err := e.Store.ResolveAlert(ctx, a.ID, now); err != nil {
			return nil, fmt.Errorf("alerts: resolve alert %d: %w", a.ID, err)
		}
		recoveries = append(recoveries, Notification{
			AgentID:  a.AgentID,
			Kind:     a.Kind,
			Subject:  a.Subject,
			Severity: a.Severity,
			Message:  recoveryMessage(a, agentLabels),
			Reason:   "recovery",
			At:       now,
		})
	}
	return recoveries, nil
}

func recoveryMessage(a store.Alert, agentLabels map[int64]string) string {
	if a.Subject != "" {
		return fmt.Sprintf("%s (%s) recovered", a.Subject, a.Kind)
	}
	label, ok := agentLabels[a.AgentID]
	if !ok || label == "" {
		label = fmt.Sprintf("agent-%d", a.AgentID)
	}
	return fmt.Sprintf("agent %s (%s) recovered", label, a.Kind)
}

func agentLabel(a store.Agent) string {
	if a.Name.Valid && a.Name.String != "" {
		return a.Name.String
	}
	return fmt.Sprintf("agent-%d", a.ID)
}

func conditionSubject(c rules.Condition) string {
	switch {
	case c.GroupID != 0:
		return "group:" + strconv.FormatInt(c.GroupID, 10)
	case c.Datastore != "":
		return "datastore:" + c.Datastore
	default:
		return ""
	}
}

func sortedDesiredKeys(desired map[alertKey]desiredAlert) []alertKey {
	keys := make([]alertKey, 0, len(desired))
	for k := range desired {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].agentID != keys[j].agentID {
			return keys[i].agentID < keys[j].agentID
		}
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return keys[i].subject < keys[j].subject
	})
	return keys
}

func sortNotifications(notifs []Notification) {
	sort.Slice(notifs, func(i, j int) bool {
		if notifs[i].AgentID != notifs[j].AgentID {
			return notifs[i].AgentID < notifs[j].AgentID
		}
		if notifs[i].Kind != notifs[j].Kind {
			return notifs[i].Kind < notifs[j].Kind
		}
		if notifs[i].Subject != notifs[j].Subject {
			return notifs[i].Subject < notifs[j].Subject
		}
		return notifs[i].Reason < notifs[j].Reason
	})
}
