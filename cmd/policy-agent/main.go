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
	"github.com/mirea/k8s-mas/internal/policy"
	"github.com/mirea/k8s-mas/internal/safety"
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

	pb, err := policy.LoadPlaybook(cfg.PlaybookPath)
	if err != nil {
		log.Fatalf("playbook: %v", err)
	}
	p := policy.New(b, pb, safety.NewGuard())
	log.Printf("policy agent started, %d rules", len(pb.Rules))
	if err := p.Run(ctx); err != nil {
		log.Fatalf("policy: %v", err)
	}
}
