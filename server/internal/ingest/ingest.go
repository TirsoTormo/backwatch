// Package ingest implements the HTTP report ingest endpoint and agent Bearer
// token helpers for the Backwatch server.
//
// Agents POST metadata-only reports to POST /api/v1/reports authenticated with
// a Bearer token. Presented tokens and their SHA-256 hashes are never logged or
// echoed in responses.
package ingest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/TirsoTormo/backwatch/server/internal/store"
	"github.com/TirsoTormo/backwatch/shared/report"
)

const (
	tokenRandomBytes = 32
	maxBodyBytes     = 16 << 20 // 16 MiB

	// diskSampleRetention bounds how far back the datastore usage time series is
	// kept; older samples are pruned on each ingest.
	diskSampleRetention = 30 * 24 * time.Hour
)

// HashToken returns the hex-encoded SHA-256 digest of a raw agent token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// GenerateToken generates a cryptographically random URL-safe agent token
// backed by at least 32 random bytes.
func GenerateToken() (string, error) {
	buf := make([]byte, tokenRandomBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("ingest: generate token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// Evaluator runs rule evaluation for an agent after a report has been stored.
type Evaluator interface {
	Evaluate(ctx context.Context, agentID int64, now time.Time) error
}

// Handler returns an http.Handler for POST /api/v1/reports.
func Handler(st *store.Store, eval Evaluator, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}

		ctx := r.Context()

		token, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}

		agent, err := st.AgentByTokenHash(ctx, HashToken(token))
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if err != nil {
			logger.Error("agent lookup failed", "error", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		var rep report.Report
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "malformed JSON"})
			return
		}

		if rep.ReportVersion != report.Version {
			logger.Warn("unsupported report version",
				"agent_id", agent.ID,
				"report_version", rep.ReportVersion,
				"expected_version", report.Version,
			)
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": fmt.Sprintf("unsupported report_version %d: expected %d", rep.ReportVersion, report.Version),
			})
			return
		}

		now := time.Now().UTC()
		if err := persistReport(ctx, st, agent.ID, rep, now); err != nil {
			logger.Error("persist report failed", "agent_id", agent.ID, "error", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			return
		}

		if eval != nil {
			if err := eval.Evaluate(ctx, agent.ID, now); err != nil {
				logger.Error("evaluate report failed", "agent_id", agent.ID, "error", err)
			}
		}

		writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
	})
}

func bearerToken(header string) (string, bool) {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || token == "" {
		return "", false
	}
	return token, true
}

func persistReport(ctx context.Context, st *store.Store, agentID int64, rep report.Report, now time.Time) error {
	for _, rg := range rep.Groups {
		g, err := mapGroup(agentID, rg)
		if err != nil {
			return err
		}
		groupID, err := st.UpsertGroup(ctx, g)
		if err != nil {
			return err
		}
		if rg.LastSnapshotAt != "" {
			if err := st.AppendSizeHistory(ctx, groupID, rg.LastSnapshotAt, rg.LastSnapshotSizeBytes); err != nil {
				return err
			}
		}
	}

	for _, rd := range rep.Datastores {
		err := st.UpsertDatastore(ctx, store.Datastore{
			AgentID:         agentID,
			Name:            rd.Name,
			UsedBytes:       sql.NullInt64{Int64: rd.UsedBytes, Valid: true},
			TotalBytes:      sql.NullInt64{Int64: rd.TotalBytes, Valid: true},
			EstimatedFullAt: nullStr(rd.EstimatedFullAt),
		})
		if err != nil {
			return err
		}
		// Record a usage point for server-side fill-date projection. A zero
		// total means PBS reported no capacity, so there is nothing to project.
		if rd.TotalBytes > 0 {
			if err := st.AppendDiskSample(ctx, store.DiskSample{
				AgentID:       agentID,
				DatastoreName: rd.Name,
				UsedBytes:     rd.UsedBytes,
				TotalBytes:    rd.TotalBytes,
				SampledAt:     now.UTC().Format(time.RFC3339),
			}); err != nil {
				return err
			}
		}
	}
	if _, err := st.PruneDiskSamples(ctx, now.Add(-diskSampleRetention)); err != nil {
		return err
	}

	for _, ft := range rep.FailedTasks {
		err := st.RecordFailedTask(ctx, store.FailedTask{
			AgentID: agentID,
			UPID:    ft.UPID,
			Type:    nullStr(ft.Type),
			Status:  nullStr(ft.Status),
			EndTime: nullStr(ft.EndTime),
		})
		if err != nil {
			return err
		}
	}

	if err := st.UpsertAgentPBS(ctx, agentID, rep.PBS.Reachable, rep.PBS.Error, now); err != nil {
		return err
	}

	return st.TouchAgentReport(ctx, agentID, now)
}

func mapGroup(agentID int64, rg report.Group) (store.Group, error) {
	var lastSnapSize sql.NullInt64
	if rg.LastSnapshotAt != "" {
		lastSnapSize = sql.NullInt64{Int64: rg.LastSnapshotSizeBytes, Valid: true}
	}

	var intervalsJSON sql.NullString
	if len(rg.RecentIntervalsSec) > 0 {
		raw, err := json.Marshal(rg.RecentIntervalsSec)
		if err != nil {
			return store.Group{}, fmt.Errorf("marshal recent intervals: %w", err)
		}
		intervalsJSON = sql.NullString{String: string(raw), Valid: true}
	}

	return store.Group{
		AgentID:             agentID,
		Datastore:           rg.Datastore,
		Namespace:           rg.Namespace,
		BackupType:          rg.BackupType,
		BackupID:            rg.BackupID,
		LastSnapshotAt:      nullStr(rg.LastSnapshotAt),
		LastSnapshotSize:    lastSnapSize,
		LastVerifyState:     nullStr(rg.LastVerifyState),
		LastVerifyAt:        nullStr(rg.LastVerifyAt),
		RecentIntervalsJSON: intervalsJSON,
		SnapshotCount:       sql.NullInt64{Int64: int64(rg.SnapshotCount), Valid: true},
	}, nil
}

func nullStr(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
