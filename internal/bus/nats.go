package bus

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/nats-io/nats.go"
)

// NatsBus is the NATS-backed implementation of Bus, used in cluster
// deployments. For tests and single-binary demos, use MemBus instead.
type NatsBus struct {
	nc *nats.Conn
}

// NewNatsBus connects to a NATS server. The caller owns the lifecycle.
func NewNatsBus(url string) (*NatsBus, error) {
	if url == "" {
		return nil, errors.New("nats: empty url")
	}
	nc, err := nats.Connect(url,
		nats.ReconnectWait(nats.DefaultReconnectWait),
		nats.MaxReconnects(-1),
	)
	if err != nil {
		return nil, err
	}
	return &NatsBus{nc: nc}, nil
}

func (b *NatsBus) Publish(_ context.Context, subject string, v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.nc.Publish(subject, payload)
}

func (b *NatsBus) Subscribe(subject string, h Handler) (Unsubscribe, error) {
	sub, err := b.nc.Subscribe(subject, func(msg *nats.Msg) {
		ctx, cancel := context.WithTimeout(context.Background(), natsHandleTimeout)
		defer cancel()
		_ = h(ctx, msg.Data)
	})
	if err != nil {
		return nil, err
	}
	return func() error { return sub.Unsubscribe() }, nil
}

func (b *NatsBus) Close() error {
	b.nc.Close()
	return nil
}
