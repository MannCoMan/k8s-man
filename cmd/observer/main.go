// Command observer runs the K8s-events and runtime-alert observers.
// In production this is deployed as a separate Deployment; in demo mode
// supervisor --embedded runs the same code in-process.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/mirea/k8s-mas/internal/bus"
	"github.com/mirea/k8s-mas/internal/config"
	"github.com/mirea/k8s-mas/internal/k8s"
	"github.com/mirea/k8s-mas/internal/telemetry"
)

func main() {
	cfgPath := flag.String("config", "", "path to config file")
	flag.Parse()
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() { <-sigCh; cancel() }()

	b, err := bus.NewNatsBus(cfg.NatsURL)
	if err != nil {
		log.Fatalf("nats: %v", err)
	}
	defer b.Close()

	kclient, _, err := k8s.NewClient(cfg.InCluster, cfg.KubeConfigPath)
	if err != nil {
		log.Fatalf("k8s client: %v", err)
	}

	go telemetry.NewRuntimeSink(b, cfg.RuntimeSinkAddr).Run(ctx)
	obs := telemetry.NewObserver(b, kclient)
	log.Printf("observer started; runtime sink on %s", cfg.RuntimeSinkAddr)
	if err := obs.Run(ctx); err != nil {
		log.Fatalf("observer: %v", err)
	}
}
