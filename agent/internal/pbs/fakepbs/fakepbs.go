// Package fakepbs is a test double for a Proxmox Backup Server. It serves
// representative JSON on the routes the pbs package reads, wrapped in the PBS
// `{"data": ...}` envelope, over an httptest TLS server using a self-signed
// cert so tests can exercise fingerprint pinning.
//
// The response shapes here are NOT a confirmed PBS contract. They mirror the
// "Assumed shapes (unverified)" section of docs/pbs-api-notes.md so that the
// pbs package's parsing is at least internally consistent with this fake. Every
// field the real PBS must confirm is marked TODO(verify) in the pbs package.
package fakepbs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
)

// Server is a fake PBS wrapping an httptest TLS server.
type Server struct {
	ts *httptest.Server

	// LastAuthHeader records the Authorization header of the most recent
	// request, so tests can assert the exact token format sent.
	LastAuthHeader string
}

// New starts a fake PBS on a random localhost port with a self-signed cert.
// Call Close when done.
func New() *Server {
	s := &Server{}
	mux := http.NewServeMux()
	s.routes(mux)
	s.ts = httptest.NewTLSServer(s.record(mux))
	return s
}

// URL is the base URL of the fake server (scheme://host:port, no path).
func (s *Server) URL() string { return s.ts.URL }

// Close shuts the server down.
func (s *Server) Close() { s.ts.Close() }

// Fingerprint returns the SHA-256 of the server's TLS leaf certificate as
// colon-separated uppercase hex, the form a client pins against.
func (s *Server) Fingerprint() string {
	cert := s.ts.Certificate()
	sum := sha256.Sum256(cert.Raw)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = hex.EncodeToString([]byte{b})
	}
	return strings.ToUpper(strings.Join(parts, ":"))
}

// record wraps a handler to capture the Authorization header.
func (s *Server) record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.LastAuthHeader = r.Header.Get("Authorization")
		next.ServeHTTP(w, r)
	})
}

// writeData writes v inside the PBS {"data": ...} envelope.
func writeData(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": v})
}

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("/api2/json/admin/datastore", s.handleDatastores)
	mux.HandleFunc("/api2/json/status/datastore-usage", s.handleDatastoreUsage)
	mux.HandleFunc("/api2/json/nodes/localhost/tasks", s.handleTasks)

	// Per-store routes. We register a single prefix handler and dispatch on the
	// trailing segment so both namespaces share one store ("backups").
	mux.HandleFunc("/api2/json/admin/datastore/", s.handleStore)

	// A route that always errors, to exercise the non-2xx path in tests.
	mux.HandleFunc("/api2/json/boom", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "something went wrong on PBS", http.StatusInternalServerError)
	})
}

func (s *Server) handleDatastores(w http.ResponseWriter, r *http.Request) {
	// Assumed shape: array of objects with at least "store".
	writeData(w, []map[string]any{
		{"store": "backups", "comment": "primary datastore"},
	})
}

func (s *Server) handleDatastoreUsage(w http.ResponseWriter, r *http.Request) {
	// Assumed shape: array per-store with used/total bytes and an
	// estimated-full unix-seconds field.
	writeData(w, []map[string]any{
		{
			"store":               "backups",
			"used":                int64(500) << 30,  // 500 GiB
			"total":               int64(1000) << 30, // 1000 GiB
			"avail":               int64(500) << 30,
			"estimated-full-date": int64(1800000000),
		},
	})
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	// Assumed shape: array of task objects. One failed backup task, plus a
	// successful backup task and a non-backup failed task, so the pbs filter
	// has something to exclude.
	writeData(w, []map[string]any{
		{
			"upid":        "UPID:localhost:0000A1:backup-fail",
			"worker_type": "backup",
			"status":      "connection reset by peer",
			"endtime":     int64(1733700000),
		},
		{
			"upid":        "UPID:localhost:0000A2:backup-ok",
			"worker_type": "backup",
			"status":      "OK",
			"endtime":     int64(1733700100),
		},
		{
			"upid":        "UPID:localhost:0000A3:gc-fail",
			"worker_type": "garbage_collection",
			"status":      "ran out of disk",
			"endtime":     int64(1733700200),
		},
	})
}

// handleStore dispatches /admin/datastore/{store}/{sub}.
func (s *Server) handleStore(w http.ResponseWriter, r *http.Request) {
	const prefix = "/api2/json/admin/datastore/"
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	// rest is "{store}/{sub}"
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		http.NotFound(w, r)
		return
	}
	sub := rest[slash+1:]
	ns := r.URL.Query().Get("ns") // "" is the root namespace

	switch sub {
	case "namespace":
		s.handleNamespaces(w)
	case "groups":
		s.handleGroups(w, ns)
	case "snapshots":
		s.handleSnapshots(w, ns)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) handleNamespaces(w http.ResponseWriter) {
	// Assumed shape: array of objects with "ns". Root namespace is "".
	writeData(w, []map[string]any{
		{"ns": ""},
		{"ns": "prod"},
	})
}

func (s *Server) handleGroups(w http.ResponseWriter, ns string) {
	// Assumed shape: array of group objects with backup-type/backup-id and a
	// last-backup unix time plus a snapshot count.
	switch ns {
	case "":
		writeData(w, []map[string]any{
			{"backup-type": "vm", "backup-id": "100", "last-backup": int64(1733600000), "backup-count": 12},
			{"backup-type": "ct", "backup-id": "200", "last-backup": int64(1733500000), "backup-count": 7},
		})
	case "prod":
		writeData(w, []map[string]any{
			{"backup-type": "vm", "backup-id": "900", "last-backup": int64(1733610000), "backup-count": 30},
		})
	default:
		writeData(w, []map[string]any{})
	}
}

func (s *Server) handleSnapshots(w http.ResponseWriter, ns string) {
	// Assumed shape: array of snapshot objects with backup-type/backup-id,
	// backup-time (unix seconds), size (bytes), and verify state as a nested
	// object {"state": "...", "upid": "..."}.
	switch ns {
	case "":
		writeData(w, []map[string]any{
			{
				"backup-type": "vm", "backup-id": "100",
				"backup-time": int64(1733600000), "size": int64(10) << 30,
				"verification": map[string]any{"state": "ok", "upid": "UPID:localhost:verify1"},
			},
			{
				"backup-type": "vm", "backup-id": "100",
				"backup-time": int64(1733586000), "size": int64(9) << 30,
			},
			{
				"backup-type": "ct", "backup-id": "200",
				"backup-time": int64(1733500000), "size": int64(2) << 30,
				"verification": map[string]any{"state": "failed", "upid": "UPID:localhost:verify2"},
			},
		})
	case "prod":
		writeData(w, []map[string]any{
			{
				"backup-type": "vm", "backup-id": "900",
				"backup-time": int64(1733610000), "size": int64(40) << 30,
				"verification": map[string]any{"state": "ok", "upid": "UPID:localhost:verify3"},
			},
			{
				"backup-type": "vm", "backup-id": "900",
				"backup-time": int64(1733596800), "size": int64(39) << 30,
			},
		})
	default:
		writeData(w, []map[string]any{})
	}
}
