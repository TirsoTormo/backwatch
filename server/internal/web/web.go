// Package web implements the password-gated htmx dashboard for Backwatch.
//
// It serves server-rendered html/template views and embedded static assets over
// stdlib net/http, authenticated via HTTP Basic auth with constant-time
// credential comparison and fixed username "admin".
package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"embed"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/rules"
	"github.com/TirsoTormo/backwatch/server/internal/store"
)

//go:embed static
var staticFS embed.FS

//go:embed templates/*.html
var templatesFS embed.FS

const (
	authUsername    = "admin"
	authRealm       = `Basic realm="backwatch"`
	agentStaleAfter = 15 * time.Minute
)

var dashboardTemplates = template.Must(template.ParseFS(templatesFS, "templates/*.html"))

// Handler returns the HTTP handler for the Backwatch dashboard.
// If adminPassword is empty, every request fails closed with 500.
func Handler(st *store.Store, eng *rules.Engine, adminPassword string) http.Handler {
	if adminPassword == "" {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "dashboard password not configured", http.StatusInternalServerError)
		})
	}

	s := &server{
		store:  st,
		engine: eng,
		logger: slog.Default(),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.HandleFunc("GET /partials/groups", s.handleGroupsPartial)
	mux.Handle("GET /static/", http.FileServerFS(staticFS))

	return basicAuthMiddleware(adminPassword, mux)
}

type server struct {
	store  *store.Store
	engine *rules.Engine
	logger *slog.Logger
}

func basicAuthMiddleware(adminPassword string, next http.Handler) http.Handler {
	wantUserHash := sha256.Sum256([]byte(authUsername))
	wantPassHash := sha256.Sum256([]byte(adminPassword))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		gotUserHash := sha256.Sum256([]byte(user))
		gotPassHash := sha256.Sum256([]byte(pass))

		// Compare both user and password in constant time without short-circuiting.
		userMatch := subtle.ConstantTimeCompare(gotUserHash[:], wantUserHash[:])
		passMatch := subtle.ConstantTimeCompare(gotPassHash[:], wantPassHash[:])

		if !ok || (userMatch&passMatch) != 1 {
			w.Header().Set("WWW-Authenticate", authRealm)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) handleIndex(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	data, err := s.buildOverview(r.Context(), now)
	if err != nil {
		s.logger.Error("dashboard overview query failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	s.renderTemplate(w, "index.html", data)
}

func (s *server) handleGroupsPartial(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	counts, groups, err := s.buildGroups(r.Context(), now)
	if err != nil {
		s.logger.Error("dashboard groups partial query failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	data := OverviewData{
		Counts: counts,
		Groups: groups,
	}
	s.renderTemplate(w, "groups_table", data)
}

func (s *server) renderTemplate(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := dashboardTemplates.ExecuteTemplate(&buf, name, data); err != nil {
		s.logger.Error("dashboard template render failed", "template", name, "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(buf.Bytes())
}

// OverviewData holds precomputed view models for the overview template.
type OverviewData struct {
	Counts      StateCounts
	Groups      []GroupRow
	Datastores  []DatastoreRow
	FailedTasks []FailedTaskRow
	Agents      []AgentRow
	Conditions  []ConditionRow
	GeneratedAt string
}

// StateCounts summarizes group counts across the four rule states.
type StateCounts struct {
	OK       int
	Late     int
	Failed   int
	Learning int
}

// GroupRow is a pre-formatted row for the backup groups table.
type GroupRow struct {
	Label          string
	State          string
	Age            string
	LastSnapshotAt string
	SnapshotCount  string
	VerifyState    string
}

// DatastoreRow is a pre-formatted row for the datastores table.
type DatastoreRow struct {
	Name            string
	UsageText       string
	UsagePercent    int
	HasUsage        bool
	HighUsage       bool
	EstimatedFullAt string
}

// FailedTaskRow is a pre-formatted row for the failed tasks table.
type FailedTaskRow struct {
	UPID    string
	Type    string
	Status  string
	EndTime string
}

// AgentRow is a pre-formatted row for the agents table.
type AgentRow struct {
	Name         string
	LastReportAt string
	Stale        bool
}

// ConditionRow is a pre-formatted rule condition entry.
type ConditionRow struct {
	Kind     string
	Severity string
	Message  string
}

func (s *server) buildOverview(ctx context.Context, now time.Time) (OverviewData, error) {
	counts, groups, err := s.buildGroups(ctx, now)
	if err != nil {
		return OverviewData{}, err
	}
	datastores, err := s.buildDatastores(ctx)
	if err != nil {
		return OverviewData{}, err
	}
	failedTasks, err := s.buildFailedTasks(ctx)
	if err != nil {
		return OverviewData{}, err
	}
	agents, conditions, err := s.buildAgentsAndConditions(ctx, now)
	if err != nil {
		return OverviewData{}, err
	}

	return OverviewData{
		Counts:      counts,
		Groups:      groups,
		Datastores:  datastores,
		FailedTasks: failedTasks,
		Agents:      agents,
		Conditions:  conditions,
		GeneratedAt: now.UTC().Format("2006-01-02 15:04:05 UTC"),
	}, nil
}

func (s *server) buildGroups(ctx context.Context, now time.Time) (StateCounts, []GroupRow, error) {
	groups, err := s.store.ListGroups(ctx)
	if err != nil {
		return StateCounts{}, nil, err
	}

	var counts StateCounts
	rows := make([]GroupRow, 0, len(groups))
	for _, g := range groups {
		state := normalizeState(g.State)
		switch state {
		case "ok":
			counts.OK++
		case "late":
			counts.Late++
		case "failed":
			counts.Failed++
		default:
			counts.Learning++
		}

		age := "—"
		lastSnap := "—"
		if g.LastSnapshotAt.Valid && g.LastSnapshotAt.String != "" {
			if t, err := parseTimestamp(g.LastSnapshotAt.String); err == nil {
				age = humanizeDuration(now.Sub(t))
				lastSnap = t.UTC().Format("2006-01-02 15:04:05 UTC")
			} else {
				lastSnap = g.LastSnapshotAt.String
			}
		}

		snapCount := "—"
		if g.SnapshotCount.Valid {
			snapCount = strconv.FormatInt(g.SnapshotCount.Int64, 10)
		}

		rows = append(rows, GroupRow{
			Label:          groupLabel(g),
			State:          state,
			Age:            age,
			LastSnapshotAt: lastSnap,
			SnapshotCount:  snapCount,
			VerifyState:    nullStringOrDash(g.LastVerifyState),
		})
	}
	return counts, rows, nil
}

func (s *server) buildDatastores(ctx context.Context) ([]DatastoreRow, error) {
	datastores, err := s.store.ListDatastores(ctx)
	if err != nil {
		return nil, err
	}

	rows := make([]DatastoreRow, 0, len(datastores))
	for _, d := range datastores {
		row := DatastoreRow{
			Name:            d.Name,
			EstimatedFullAt: formatTimestampOrDash(d.EstimatedFullAt),
		}
		if d.UsedBytes.Valid && d.TotalBytes.Valid && d.TotalBytes.Int64 > 0 {
			pct := int(math.Round(float64(d.UsedBytes.Int64) / float64(d.TotalBytes.Int64) * 100))
			if pct < 0 {
				pct = 0
			} else if pct > 100 {
				pct = 100
			}
			row.HasUsage = true
			row.UsagePercent = pct
			row.HighUsage = pct >= 90
			row.UsageText = fmt.Sprintf("%s / %s (%d%%)",
				humanizeBytes(d.UsedBytes.Int64),
				humanizeBytes(d.TotalBytes.Int64),
				pct,
			)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (s *server) buildFailedTasks(ctx context.Context) ([]FailedTaskRow, error) {
	tasks, err := s.store.ListFailedTasks(ctx)
	if err != nil {
		return nil, err
	}

	rows := make([]FailedTaskRow, 0, len(tasks))
	for _, ft := range tasks {
		rows = append(rows, FailedTaskRow{
			UPID:    ft.UPID,
			Type:    nullStringOrDash(ft.Type),
			Status:  nullStringOrDash(ft.Status),
			EndTime: formatTimestampOrDash(ft.EndTime),
		})
	}
	return rows, nil
}

func (s *server) buildAgentsAndConditions(ctx context.Context, now time.Time) ([]AgentRow, []ConditionRow, error) {
	agents, err := s.store.ListAgents(ctx)
	if err != nil {
		return nil, nil, err
	}

	agentRows := make([]AgentRow, 0, len(agents))
	var condRows []ConditionRow

	for _, a := range agents {
		name := fmt.Sprintf("agent-%d", a.ID)
		if a.Name.Valid && a.Name.String != "" {
			name = a.Name.String
		}

		agentRows = append(agentRows, AgentRow{
			Name:         name,
			LastReportAt: formatTimestampOrDash(a.LastReportAt),
			Stale:        isAgentStale(a.LastReportAt, now),
		})

		if s.engine != nil {
			conds, err := s.engine.Conditions(ctx, a.ID, now)
			if err != nil {
				return nil, nil, err
			}
			for _, c := range conds {
				condRows = append(condRows, ConditionRow{
					Kind:     c.Kind,
					Severity: string(c.Severity),
					Message:  c.Message,
				})
			}
		}
	}

	sort.SliceStable(condRows, func(i, j int) bool {
		return severityRank(condRows[i].Severity) < severityRank(condRows[j].Severity)
	})

	return agentRows, condRows, nil
}

func severityRank(sev string) int {
	switch sev {
	case string(rules.SeverityCritical):
		return 0
	case string(rules.SeverityWarning):
		return 1
	case string(rules.SeverityInfo):
		return 2
	default:
		return 3
	}
}

func normalizeState(s sql.NullString) string {
	if !s.Valid || s.String == "" {
		return "learning"
	}
	switch strings.ToLower(s.String) {
	case "ok":
		return "ok"
	case "late":
		return "late"
	case "failed":
		return "failed"
	case "learning":
		return "learning"
	default:
		return "learning"
	}
}

func groupLabel(g store.Group) string {
	if g.Namespace != "" {
		return fmt.Sprintf("%s [%s] %s/%s", g.Datastore, g.Namespace, g.BackupType, g.BackupID)
	}
	return fmt.Sprintf("%s %s/%s", g.Datastore, g.BackupType, g.BackupID)
}

func isAgentStale(lastReportAt sql.NullString, now time.Time) bool {
	if !lastReportAt.Valid || lastReportAt.String == "" {
		return true
	}
	t, err := parseTimestamp(lastReportAt.String)
	if err != nil {
		return true
	}
	return now.Sub(t) > agentStaleAfter
}

func parseTimestamp(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339Nano, raw)
}

func formatTimestampOrDash(v sql.NullString) string {
	if !v.Valid || v.String == "" {
		return "—"
	}
	t, err := parseTimestamp(v.String)
	if err != nil {
		return v.String
	}
	return t.UTC().Format("2006-01-02 15:04:05 UTC")
}

func nullStringOrDash(v sql.NullString) string {
	if !v.Valid || v.String == "" {
		return "—"
	}
	return v.String
}

func humanizeDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	totalSec := int64(d.Seconds())
	if totalSec < 60 {
		return fmt.Sprintf("%ds", totalSec)
	}
	totalMin := totalSec / 60
	if totalMin < 60 {
		return fmt.Sprintf("%dm", totalMin)
	}
	totalHours := totalMin / 60
	remMin := totalMin % 60
	if totalHours < 24 {
		if remMin == 0 {
			return fmt.Sprintf("%dh", totalHours)
		}
		return fmt.Sprintf("%dh%dm", totalHours, remMin)
	}
	days := totalHours / 24
	remHours := totalHours % 24
	if remHours == 0 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd%dh", days, remHours)
}

func humanizeBytes(b int64) string {
	if b < 0 {
		return "0 B"
	}
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit && exp < 4; n /= unit {
		div *= unit
		exp++
	}
	suffixes := []string{"KiB", "MiB", "GiB", "TiB", "PiB"}
	return fmt.Sprintf("%.1f %s", float64(b)/float64(div), suffixes[exp])
}
