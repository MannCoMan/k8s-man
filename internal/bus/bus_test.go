package bus

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestMemBus_RoundTrip(t *testing.T) {
	b := NewMemBus()
	defer b.Close()

	var got string
	var wg sync.WaitGroup
	wg.Add(1)

	_, err := b.Subscribe("test", func(_ context.Context, payload []byte) error {
		got = string(payload)
		wg.Done()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := b.Publish(context.Background(), "test", "hello"); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler did not receive message")
	}

	// JSON-encoded "hello" is 7 bytes including quotes.
	if got != `"hello"` {
		t.Fatalf("unexpected payload %q", got)
	}
}

func TestMemBus_Unsubscribe(t *testing.T) {
	b := NewMemBus()
	defer b.Close()

	hit := 0
	unsub, err := b.Subscribe("t", func(_ context.Context, _ []byte) error {
		hit++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := b.Publish(context.Background(), "t", 1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	if err := unsub(); err != nil {
		t.Fatal(err)
	}
	if err := b.Publish(context.Background(), "t", 2); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)

	if hit != 1 {
		t.Fatalf("handler called %d times, expected 1", hit)
	}
}
