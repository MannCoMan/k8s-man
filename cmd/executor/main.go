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
	"github.com/mirea/k8s-mas/internal/remediation"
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

	kc, _, err := k8s.NewClient(cfg.InCluster, cfg.KubeConfigPath)
	if err != nil {
		log.Fatalf("k8s: %v", err)
	}

	ex := remediation.New(b, kc, cfg.DryRun)
	log.Printf("executor started, dry_run=%v", cfg.DryRun)
	if err := ex.Run(ctx); err != nil {
		log.Fatalf("executor: %v", err)
	}
}
