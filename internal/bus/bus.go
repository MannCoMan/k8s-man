// Package bus defines the message bus the agents use to talk to each other.
//
// In production the NATS implementation is used; the in-memory implementation
// exists for unit tests and for single-process demos where NATS is overkill.
package bus

import (
	"context"
	"encoding/json"
	"sync"
)

// Subjects used across the system. Keeping them centralised prevents typos.
const (
	SubjectObservations = "mas.observations"
	SubjectIncidents    = "mas.incidents"
	SubjectDiagnoses    = "mas.diagnoses"
	SubjectDecisions    = "mas.decisions"
	SubjectActions      = "mas.actions"
)

// Handler processes one incoming message payload. Returning an error causes
// the bus to requeue or log depending on the implementation.
type Handler func(ctx context.Context, payload []byte) error

// Bus is the minimal interface every message transport must satisfy.
type Bus interface {
	Publish(ctx context.Context, subject string, v any) error
	Subscribe(subject string, h Handler) (Unsubscribe, error)
	Close() error
}

// Unsubscribe removes a handler previously added with Subscribe.
type Unsubscribe func() error

// ---------------------------------------------------------------------------
// In-memory implementation (used in tests and single-process mode).
// ---------------------------------------------------------------------------

type memSub struct {
	ch      chan []byte
	handler Handler
	cancel  context.CancelFunc
}

// MemBus is a thread-safe, process-local implementation of Bus.
// Messages are dispatched synchronously per subscriber in a dedicated goroutine.
type MemBus struct {
	mu   sync.RWMutex
	subs map[string][]*memSub
}

func NewMemBus() *MemBus {
	return &MemBus{subs: make(map[string][]*memSub)}
}

func (m *MemBus) Publish(ctx context.Context, subject string, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	m.mu.RLock()
	subs := append([]*memSub(nil), m.subs[subject]...)
	m.mu.RUnlock()
	for _, s := range subs {
		select {
		case s.ch <- payload:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (m *MemBus) Subscribe(subject string, h Handler) (Unsubscribe, error) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &memSub{
		ch:      make(chan []byte, 64),
		handler: h,
		cancel:  cancel,
	}
	m.mu.Lock()
	m.subs[subject] = append(m.subs[subject], s)
	m.mu.Unlock()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case payload := <-s.ch:
				_ = h(ctx, payload) // errors are the handler's problem in mem mode
			}
		}
	}()
	return func() error {
		cancel()
		m.mu.Lock()
		defer m.mu.Unlock()
		slice := m.subs[subject]
		for i, x := range slice {
			if x == s {
				m.subs[subject] = append(slice[:i], slice[i+1:]...)
				break
			}
		}
		return nil
	}, nil
}

func (m *MemBus) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, slice := range m.subs {
		for _, s := range slice {
			s.cancel()
		}
	}
	m.subs = map[string][]*memSub{}
	return nil
}
