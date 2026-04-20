// Package correlator groups raw Observations into Incidents.
//
// The strategy is time-windowed grouping keyed by (namespace, pod): everything
// that lands on the same target inside a sliding window becomes part of the
// same Incident. When the window closes without new data, the Incident is
// sealed and forwarded to the diagnostician.
package correlator

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/mirea/k8s-mas/internal/agent"
	"github.com/mirea/k8s-mas/internal/bus"
	"github.com/mirea/k8s-mas/internal/model"
)

// Correlator is the agent that performs the grouping.
type Correlator struct {
	*agent.Agent

	// Window is how long we wait for additional observations before sealing
	// an incident. 30s is a pragmatic default — long enough to collect
	// related events, short enough to react quickly.
	Window time.Duration

	mu        sync.Mutex
	incidents map[string]*model.Incident // key: "ns/kind/name"
}

// New builds a new correlator. If window is zero, the default of 30s is used.
func New(b bus.Bus, window time.Duration) *Correlator {
	if window == 0 {
		window = 30 * time.Second
	}
	c := &Correlator{
		Agent:     agent.New("correlator", b),
		Window:    window,
		incidents: map[string]*model.Incident{},
	}
	return c
}

func (c *Correlator) key(t model.Target) string {
	return fmt.Sprintf("%s/%s/%s", t.Namespace, t.Kind, t.Name)
}

// Run subscribes to observations and starts the seal loop.
func (c *Correlator) Run(ctx context.Context) error {
	if err := agent.SubscribeTyped(c.Agent, bus.SubjectObservations, c.onObservation); err != nil {
		return err
	}
	ticker := time.NewTicker(c.Window / 3)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			c.sealExpired(ctx)
		}
	}
}

func (c *Correlator) onObservation(_ context.Context, obs model.Observation) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	k := c.key(obs.Target)
	inc, ok := c.incidents[k]
	if !ok {
		inc = &model.Incident{
			ID:       uuid.NewString(),
			OpenedAt: time.Now().UTC(),
			Target:   obs.Target,
			Title:    fmt.Sprintf("Incident on %s", k),
			Status:   "open",
		}
		c.incidents[k] = inc
	}
	inc.Observations = append(inc.Observations, obs)
	inc.LastSeen = time.Now().UTC()
	return nil
}

func (c *Correlator) sealExpired(ctx context.Context) {
	now := time.Now().UTC()

	c.mu.Lock()
	toSeal := []*model.Incident{}
	for k, inc := range c.incidents {
		if now.Sub(inc.LastSeen) >= c.Window {
			toSeal = append(toSeal, inc)
			delete(c.incidents, k)
		}
	}
	c.mu.Unlock()

	for _, inc := range toSeal {
		inc.Status = "diagnosing"
		if err := c.Bus.Publish(ctx, bus.SubjectIncidents, inc); err != nil {
			c.Log.Error("publish incident", "err", err)
			continue
		}
		c.Log.Info("incident sealed",
			"incident_id", inc.ID,
			"target", c.key(inc.Target),
			"observations", len(inc.Observations))
	}
}
