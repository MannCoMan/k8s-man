// Package ui holds the in-memory store that backs the supervisor's web
// dashboard. It subscribes to every pipeline subject and keeps a bounded
// history of each event kind so the UI can render them without having to
// replay the bus.
package ui

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/mirea/k8s-mas/internal/agent"
	"github.com/mirea/k8s-mas/internal/bus"
	"github.com/mirea/k8s-mas/internal/model"
)

// Capacity is how many of each object kind we retain in memory.
const Capacity = 500

// Store keeps recent pipeline events for the UI.
type Store struct {
	mu sync.RWMutex

	observations []model.Observation
	incidents    []model.Incident
	diagnoses    []model.Diagnosis
	decisions    []model.Decision
	actions      []model.ActionResult

	pendingManual map[string]PendingDecision // keyed by incident id
}

// PendingDecision wraps a manual-mode Decision that is waiting for human approval.
type PendingDecision struct {
	Decision model.Decision
	QueuedAt time.Time
}

// NewStore returns an empty store.
func NewStore() *Store {
	return &Store{pendingManual: map[string]PendingDecision{}}
}

// Wire subscribes the store to every pipeline subject. Call once.
func (s *Store) Wire(a *agent.Agent) error {
	if err := agent.SubscribeTyped(a, bus.SubjectObservations, s.onObservation); err != nil {
		return err
	}
	if err := agent.SubscribeTyped(a, bus.SubjectIncidents, s.onIncident); err != nil {
		return err
	}
	if err := agent.SubscribeTyped(a, bus.SubjectDiagnoses, s.onDiagnosis); err != nil {
		return err
	}
	if err := agent.SubscribeTyped(a, bus.SubjectDecisions, s.onDecision); err != nil {
		return err
	}
	if err := agent.SubscribeTyped(a, bus.SubjectActions, s.onAction); err != nil {
		return err
	}
	return nil
}

func (s *Store) onObservation(_ context.Context, o model.Observation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.observations = append(s.observations, o)
	s.observations = trim(s.observations)
	return nil
}

func (s *Store) onIncident(_ context.Context, i model.Incident) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.incidents = append(s.incidents, i)
	s.incidents = trim(s.incidents)
	return nil
}

func (s *Store) onDiagnosis(_ context.Context, d model.Diagnosis) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.diagnoses = append(s.diagnoses, d)
	s.diagnoses = trim(s.diagnoses)
	return nil
}

func (s *Store) onDecision(_ context.Context, d model.Decision) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.decisions = append(s.decisions, d)
	s.decisions = trim(s.decisions)
	if d.Mode == model.DecisionManual && d.ApproverID == "" {
		s.pendingManual[d.IncidentID] = PendingDecision{Decision: d, QueuedAt: time.Now().UTC()}
	}
	return nil
}

func (s *Store) onAction(_ context.Context, a model.ActionResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.actions = append(s.actions, a)
	s.actions = trim(s.actions)
	delete(s.pendingManual, a.IncidentID)
	return nil
}

// Snapshot returns a copy of the latest state for rendering.
type Snapshot struct {
	Observations []model.Observation  `json:"observations"`
	Incidents    []model.Incident     `json:"incidents"`
	Diagnoses    []model.Diagnosis    `json:"diagnoses"`
	Decisions    []model.Decision     `json:"decisions"`
	Actions      []model.ActionResult `json:"actions"`
	Pending      []PendingDecision    `json:"pending"`
}

// Snapshot returns the current state. Slices are newest-first.
func (s *Store) Snapshot() Snapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pending := make([]PendingDecision, 0, len(s.pendingManual))
	for _, p := range s.pendingManual {
		pending = append(pending, p)
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].QueuedAt.After(pending[j].QueuedAt) })
	return Snapshot{
		Observations: reverse(s.observations),
		Incidents:    reverse(s.incidents),
		Diagnoses:    reverse(s.diagnoses),
		Decisions:    reverse(s.decisions),
		Actions:      reverse(s.actions),
		Pending:      pending,
	}
}

// Pending returns the list of decisions waiting for human approval.
func (s *Store) Pending() []PendingDecision {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PendingDecision, 0, len(s.pendingManual))
	for _, p := range s.pendingManual {
		out = append(out, p)
	}
	return out
}

// TakePending atomically removes and returns a pending decision so the
// supervisor can re-publish it with ApproverID set.
func (s *Store) TakePending(incidentID string) (PendingDecision, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pendingManual[incidentID]
	if ok {
		delete(s.pendingManual, incidentID)
	}
	return p, ok
}

func trim[T any](s []T) []T {
	if len(s) <= Capacity {
		return s
	}
	return s[len(s)-Capacity:]
}

func reverse[T any](s []T) []T {
	out := make([]T, len(s))
	for i, v := range s {
		out[len(s)-1-i] = v
	}
	return out
}
