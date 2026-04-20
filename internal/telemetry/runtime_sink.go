package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/mirea/k8s-mas/internal/bus"
	"github.com/mirea/k8s-mas/internal/model"
)

// FalcoAlert is the subset of Falco's JSON payload we consume.
// The official schema has many more fields; we only need what helps identify
// a target and decide severity.
type FalcoAlert struct {
	Time         time.Time      `json:"time"`
	Rule         string         `json:"rule"`
	Priority     string         `json:"priority"` // Emergency, Alert, Critical, Error, Warning, Notice, Informational, Debug
	Output       string         `json:"output"`
	OutputFields map[string]any `json:"output_fields"`
}

// RuntimeSink exposes an HTTP endpoint Falco and Tetragon can POST to.
// It turns each alert into an Observation and publishes it on the bus.
type RuntimeSink struct {
	Bus    bus.Bus
	Server *http.Server
}

// NewRuntimeSink wires up an HTTP handler on addr.
func NewRuntimeSink(b bus.Bus, addr string) *RuntimeSink {
	mux := http.NewServeMux()
	rs := &RuntimeSink{Bus: b}
	mux.HandleFunc("/falco", rs.handleFalco)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintln(w, "ok")
	})
	rs.Server = &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	return rs
}

// Run starts the HTTP server and blocks until it exits.
func (r *RuntimeSink) Run(ctx context.Context) error {
	errCh := make(chan error, 1)
	go func() { errCh <- r.Server.ListenAndServe() }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return r.Server.Shutdown(shutdownCtx)
	case err := <-errCh:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	}
}

func (r *RuntimeSink) handleFalco(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var alert FalcoAlert
	if err := json.NewDecoder(req.Body).Decode(&alert); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	obs := model.Observation{
		ID:        uuid.NewString(),
		Timestamp: alert.Time,
		Source:    model.SourceRuntime,
		Kind:      alert.Rule,
		Message:   alert.Output,
		Labels:    map[string]string{"priority": alert.Priority},
		Score:     priorityToScore(alert.Priority),
		Raw:       alert.OutputFields,
	}
	obs.Target = targetFromFalcoFields(alert.OutputFields)
	if err := r.Bus.Publish(req.Context(), bus.SubjectObservations, obs); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// priorityToScore maps Falco's priority strings to a 0..1 anomaly score.
// The numbers are deliberately conservative: the policy agent will apply
// its own thresholds.
func priorityToScore(p string) float64 {
	switch p {
	case "Emergency", "Alert", "Critical":
		return 0.95
	case "Error":
		return 0.8
	case "Warning":
		return 0.6
	case "Notice":
		return 0.4
	default:
		return 0.2
	}
}

func targetFromFalcoFields(f map[string]any) model.Target {
	t := model.Target{}
	if v, ok := f["k8s.ns.name"].(string); ok {
		t.Namespace = v
	}
	if v, ok := f["k8s.pod.name"].(string); ok {
		t.Kind = "Pod"
		t.Name = v
	}
	if v, ok := f["container.name"].(string); ok {
		t.Container = v
	}
	return t
}
