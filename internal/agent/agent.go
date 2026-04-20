// Package agent provides the common lifecycle and helpers all agents share:
// start/stop, structured logging, metrics registration, and a consistent way
// to subscribe to a bus subject with typed payloads.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"

	"github.com/mirea/k8s-mas/internal/bus"
)

// Agent is the base for every concrete agent in the system.
// Concrete agents embed *Agent and override Run.
type Agent struct {
	Name   string
	Log    *slog.Logger
	Bus    bus.Bus
	unsubs []bus.Unsubscribe
}

// New builds a new Agent with a named JSON logger.
func New(name string, b bus.Bus) *Agent {
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})
	return &Agent{
		Name: name,
		Log:  slog.New(h).With("agent", name),
		Bus:  b,
	}
}

// SubscribeTyped subscribes to a bus subject and decodes each message into T
// before calling the typed handler. Decoding errors are logged and the message
// is dropped — no point retrying malformed data.
func SubscribeTyped[T any](a *Agent, subject string, h func(context.Context, T) error) error {
	unsub, err := a.Bus.Subscribe(subject, func(ctx context.Context, payload []byte) error {
		var v T
		if err := json.Unmarshal(payload, &v); err != nil {
			a.Log.Warn("bad payload", "subject", subject, "err", err)
			return nil
		}
		if err := h(ctx, v); err != nil {
			a.Log.Error("handler failed", "subject", subject, "err", err)
			return err
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("subscribe %s: %w", subject, err)
	}
	a.unsubs = append(a.unsubs, unsub)
	return nil
}

// Stop unsubscribes every handler the agent registered.
func (a *Agent) Stop() {
	for _, u := range a.unsubs {
		_ = u()
	}
	a.unsubs = nil
}
