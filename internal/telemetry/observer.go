// Package telemetry contains the observer agents that produce Observation
// objects from different data sources: the Kubernetes events API, the metrics
// endpoint, the audit log, and runtime security tools (Falco, Tetragon).
package telemetry

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"

	"github.com/mirea/k8s-mas/internal/agent"
	"github.com/mirea/k8s-mas/internal/bus"
	"github.com/mirea/k8s-mas/internal/model"
)

// Observer watches K8s events and turns them into Observation messages.
type Observer struct {
	*agent.Agent
	client kubernetes.Interface
	stop   chan struct{}
}

// NewObserver constructs an event observer. Passing a nil client is valid for
// tests and for the in-memory demo; in that case Run becomes a no-op.
func NewObserver(b bus.Bus, client kubernetes.Interface) *Observer {
	return &Observer{
		Agent:  agent.New("observer-events", b),
		client: client,
		stop:   make(chan struct{}),
	}
}

// interesting decides whether a K8s event is worth publishing.
// We deliberately filter out normal Pulled/Created/Started noise so the
// correlator does not have to deal with it.
func interesting(ev *corev1.Event) bool {
	if ev.Type == corev1.EventTypeWarning {
		return true
	}
	suspicious := []string{
		"FailedMount", "FailedScheduling", "BackOff", "Unhealthy",
		"NodeNotReady", "NetworkNotReady", "FailedCreate",
		"PolicyViolation", "PolicyAdmitted",
	}
	for _, s := range suspicious {
		if strings.Contains(ev.Reason, s) {
			return true
		}
	}
	return false
}

// Run starts the informer and blocks until ctx is done or Stop is called.
func (o *Observer) Run(ctx context.Context) error {
	if o.client == nil {
		o.Log.Info("no client, observer idle (test mode)")
		<-ctx.Done()
		return nil
	}

	lw := cache.NewListWatchFromClient(
		o.client.CoreV1().RESTClient(),
		"events",
		metav1.NamespaceAll,
		fields.Everything(),
	)

	handler := cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) {
			ev, ok := obj.(*corev1.Event)
			if !ok || !interesting(ev) {
				return
			}
			o.publish(ctx, ev)
		},
		UpdateFunc: func(_, new any) {
			ev, ok := new.(*corev1.Event)
			if !ok || !interesting(ev) {
				return
			}
			o.publish(ctx, ev)
		},
	}
	_, informer := cache.NewInformer(lw, &corev1.Event{}, 0, handler)
	go informer.Run(o.stop)

	<-ctx.Done()
	close(o.stop)
	return nil
}

func (o *Observer) publish(ctx context.Context, ev *corev1.Event) {
	obs := model.Observation{
		ID:        uuid.NewString(),
		Timestamp: time.Now().UTC(),
		Source:    model.SourceK8sEvents,
		Kind:      ev.Reason,
		Target: model.Target{
			Namespace: ev.InvolvedObject.Namespace,
			Kind:      ev.InvolvedObject.Kind,
			Name:      ev.InvolvedObject.Name,
			UID:       string(ev.InvolvedObject.UID),
		},
		Message: ev.Message,
		Labels: map[string]string{
			"source-component": ev.Source.Component,
			"event-type":       ev.Type,
		},
	}
	if err := o.Bus.Publish(ctx, bus.SubjectObservations, obs); err != nil {
		o.Log.Error("publish", "err", err)
	}
}
