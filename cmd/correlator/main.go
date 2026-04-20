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
	"github.com/mirea/k8s-mas/internal/correlator"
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

	c := correlator.New(b, cfg.CorrelationWindow)
	log.Printf("correlator started, window=%s", cfg.CorrelationWindow)
	if err := c.Run(ctx); err != nil {
		log.Fatalf("correlator: %v", err)
	}
}
