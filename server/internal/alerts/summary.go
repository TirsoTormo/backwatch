package alerts

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/store"
)

// Digest is a weekly snapshot of backup health, composed from stored state and
// rendered into a plain-text summary. It carries metadata only — no secrets.
type Digest struct {
	GeneratedAt time.Time
	Groups      int
	OK          int
	Late        int
	Failed      int
	Learning    int
	Firing      []FiringItem
	Datastores  []DatastoreItem
	Agents      []AgentItem
}

// FiringItem is one currently-firing alert in the digest.
type FiringItem struct {
	Kind     string
	Subject  string
	Severity string
	Message  string
	Age      time.Duration
}

// DatastoreItem is one datastore's usage line in the digest.
type DatastoreItem struct {
	Name            string
	UsedPct         int
	HasUsage        bool
	EstimatedFullAt string
}

// AgentItem is a noteworthy agent (stale or unable to read PBS).
type AgentItem struct {
	Name         string
	Stale        bool
	Unreachable  bool
	LastReportAt string
}

// Compose reads a snapshot of stored state and builds the weekly Digest. now is
// injected for tests; staleAfter mirrors the alert engine's AgentDownAfter.
func Compose(ctx context.Context, st *store.Store, now time.Time, staleAfter time.Duration) (Digest, error) {
	d := Digest{GeneratedAt: now}

	groups, err := st.ListGroups(ctx)
	if err != nil {
		return Digest{}, fmt.Errorf("alerts: summary groups: %w", err)
	}
	d.Groups = len(groups)
	for _, g := range groups {
		switch strings.ToLower(nullString(g.State)) {
		case "ok":
			d.OK++
		case "late":
			d.Late++
		case "failed":
			d.Failed++
		default:
			d.Learning++
		}
	}

	firing, err := st.ListFiringAlerts(ctx)
	if err != nil {
		return Digest{}, fmt.Errorf("alerts: summary firing: %w", err)
	}
	for _, a := range firing {
		item := FiringItem{
			Kind:     a.Kind,
			Subject:  a.Subject,
			Severity: a.Severity,
			Message:  nullString(a.Message),
		}
		if t, err := time.Parse(time.RFC3339, a.FirstSeen); err == nil {
			item.Age = now.Sub(t)
		}
		d.Firing = append(d.Firing, item)
	}
	sort.SliceStable(d.Firing, func(i, j int) bool {
		ri, rj := severityRank(d.Firing[i].Severity), severityRank(d.Firing[j].Severity)
		if ri != rj {
			return ri < rj
		}
		return d.Firing[i].Age > d.Firing[j].Age
	})

	datastores, err := st.ListDatastores(ctx)
	if err != nil {
		return Digest{}, fmt.Errorf("alerts: summary datastores: %w", err)
	}
	for _, ds := range datastores {
		item := DatastoreItem{Name: ds.Name, EstimatedFullAt: "—"}
		if ds.EstimatedFullAt.Valid && ds.EstimatedFullAt.String != "" {
			item.EstimatedFullAt = ds.EstimatedFullAt.String
		}
		if ds.UsedBytes.Valid && ds.TotalBytes.Valid && ds.TotalBytes.Int64 > 0 {
			item.HasUsage = true
			item.UsedPct = int(float64(ds.UsedBytes.Int64) / float64(ds.TotalBytes.Int64) * 100)
		}
		d.Datastores = append(d.Datastores, item)
	}

	agents, err := st.ListAgents(ctx)
	if err != nil {
		return Digest{}, fmt.Errorf("alerts: summary agents: %w", err)
	}
	cutoff := now.Add(-staleAfter)
	for _, a := range agents {
		stale := agentStale(a, cutoff)
		unreachable := a.PBSReachable.Valid && !a.PBSReachable.Bool
		if !stale && !unreachable {
			continue
		}
		name := nullString(a.Name)
		if name == "" {
			name = fmt.Sprintf("agent-%d", a.ID)
		}
		d.Agents = append(d.Agents, AgentItem{
			Name:         name,
			Stale:        stale,
			Unreachable:  unreachable,
			LastReportAt: nullString(a.LastReportAt),
		})
	}

	return d, nil
}

// Render returns a short subject line and a plain-text body for the digest.
// Metadata only; safe for an email or a Telegram message.
func (d Digest) Render() (title, body string) {
	title = "Backwatch weekly summary — " + d.GeneratedAt.UTC().Format("2006-01-02")

	var b strings.Builder
	fmt.Fprintf(&b, "Backup health for the week ending %s\n\n", d.GeneratedAt.UTC().Format("2006-01-02 15:04 UTC"))
	fmt.Fprintf(&b, "Groups: %d total — %d ok, %d late, %d failed, %d learning\n\n",
		d.Groups, d.OK, d.Late, d.Failed, d.Learning)

	b.WriteString("Still firing:\n")
	if len(d.Firing) == 0 {
		b.WriteString("  none — all clear\n")
	} else {
		for _, f := range d.Firing {
			msg := f.Message
			if msg == "" {
				msg = f.Kind
			}
			fmt.Fprintf(&b, "  [%s] %s (firing %s)\n", strings.ToUpper(f.Severity), msg, humanAge(f.Age))
		}
	}
	b.WriteString("\n")

	b.WriteString("Datastores:\n")
	if len(d.Datastores) == 0 {
		b.WriteString("  none reported\n")
	} else {
		for _, ds := range d.Datastores {
			if ds.HasUsage {
				fmt.Fprintf(&b, "  %s: %d%% used (full: %s)\n", ds.Name, ds.UsedPct, ds.EstimatedFullAt)
			} else {
				fmt.Fprintf(&b, "  %s: usage unknown (full: %s)\n", ds.Name, ds.EstimatedFullAt)
			}
		}
	}
	b.WriteString("\n")

	b.WriteString("Agents needing attention:\n")
	if len(d.Agents) == 0 {
		b.WriteString("  all agents healthy\n")
	} else {
		for _, a := range d.Agents {
			var why []string
			if a.Stale {
				why = append(why, "not reporting")
			}
			if a.Unreachable {
				why = append(why, "cannot read PBS")
			}
			last := a.LastReportAt
			if last == "" {
				last = "never"
			}
			fmt.Fprintf(&b, "  %s: %s (last report: %s)\n", a.Name, strings.Join(why, ", "), last)
		}
	}

	return title, b.String()
}

// NextWeekly returns the next time strictly after now whose local weekday and
// clock time match the target. It operates in now's Location so the stdlib
// handles DST.
func NextWeekly(now time.Time, weekday time.Weekday, hour, min int) time.Time {
	loc := now.Location()
	target := time.Date(now.Year(), now.Month(), now.Day(), hour, min, 0, 0, loc)
	dayDiff := (int(weekday) - int(now.Weekday()) + 7) % 7
	target = target.AddDate(0, 0, dayDiff)
	if !target.After(now) {
		target = target.AddDate(0, 0, 7)
	}
	return target
}

func severityRank(sev string) int {
	switch strings.ToLower(sev) {
	case "critical":
		return 0
	case "warning":
		return 1
	case "info":
		return 2
	default:
		return 3
	}
}

func agentStale(a store.Agent, cutoff time.Time) bool {
	if !a.LastReportAt.Valid || a.LastReportAt.String == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, a.LastReportAt.String)
	if err != nil {
		return true
	}
	return t.Before(cutoff)
}

func humanAge(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func nullString(s sql.NullString) string {
	if s.Valid {
		return s.String
	}
	return ""
}
