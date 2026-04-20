package ui

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"time"

	"github.com/mirea/k8s-mas/internal/bus"
	"github.com/mirea/k8s-mas/internal/model"
)

//go:embed assets
var assetsFS embed.FS

// Server exposes the supervisor HTTP API and the embedded dashboard.
type Server struct {
	Store *Store
	Bus   bus.Bus
	srv   *http.Server
}

// NewServer builds the HTTP layer.
func NewServer(addr string, store *Store, b bus.Bus) *Server {
	s := &Server{Store: store, Bus: b}
	mux := http.NewServeMux()

	mux.HandleFunc("/api/snapshot", s.handleSnapshot)
	mux.HandleFunc("/api/pending", s.handlePending)
	mux.HandleFunc("/api/approve", s.handleApprove)
	mux.HandleFunc("/api/reject", s.handleReject)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "ok")
	})

	sub, err := fs.Sub(assetsFS, "assets")
	if err == nil {
		mux.Handle("/", http.FileServer(http.FS(sub)))
	}

	s.srv = &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	return s
}

// Run starts the server; blocks until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	errCh := make(chan error, 1)
	go func() { errCh <- s.srv.ListenAndServe() }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return s.srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	}
}

func (s *Server) handleSnapshot(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, s.Store.Snapshot())
}
func (s *Server) handlePending(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, s.Store.Pending())
}

func (s *Server) handleApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		IncidentID string `json:"incident_id"`
		Approver   string `json:"approver"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if body.Approver == "" {
		body.Approver = "unknown"
	}
	p, ok := s.Store.TakePending(body.IncidentID)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	p.Decision.ApproverID = body.Approver
	p.Decision.At = time.Now().UTC()
	if err := s.Bus.Publish(r.Context(), bus.SubjectDecisions, p.Decision); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]string{"status": "approved"})
}

func (s *Server) handleReject(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		IncidentID string `json:"incident_id"`
		Approver   string `json:"approver"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	p, ok := s.Store.TakePending(body.IncidentID)
	if !ok {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	rejected := model.Decision{
		IncidentID: body.IncidentID,
		At:         time.Now().UTC(),
		Mode:       model.DecisionIgnore,
		Policy:     p.Decision.Policy,
		Reason:     "rejected by " + body.Approver,
		ApproverID: body.Approver,
	}
	_ = s.Bus.Publish(r.Context(), bus.SubjectDecisions, rejected)
	writeJSON(w, map[string]string{"status": "rejected"})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
