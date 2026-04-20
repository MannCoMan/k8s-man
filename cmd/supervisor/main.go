// Command supervisor runs the orchestrator process: it owns the UI store,
// the HTTP API, and (in single-binary demo mode) spawns every other agent
// in-process using a MemBus.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/mirea/k8s-mas/internal/agent"
	"github.com/mirea/k8s-mas/internal/bus"
	"github.com/mirea/k8s-mas/internal/config"
	"github.com/mirea/k8s-mas/internal/correlator"
	"github.com/mirea/k8s-mas/internal/diagnostician"
	"github.com/mirea/k8s-mas/internal/k8s"
	"github.com/mirea/k8s-mas/internal/policy"
	"github.com/mirea/k8s-mas/internal/remediation"
	"github.com/mirea/k8s-mas/internal/safety"
	"github.com/mirea/k8s-mas/internal/telemetry"
	"github.com/mirea/k8s-mas/internal/ui"
)

func main() {
	cfgPath := flag.String("config", "", "path to config file")
	embedded := flag.Bool("embedded", false, "run every agent in-process with MemBus")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Trap SIGINT/SIGTERM so kubectl delete and Ctrl-C do the right thing.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Println("supervisor: shutdown signal received")
		cancel()
	}()

	var b bus.Bus
	if *embedded {
		b = bus.NewMemBus()
	} else {
		nb, err := bus.NewNatsBus(cfg.NatsURL)
		if err != nil {
			log.Fatalf("connect nats: %v", err)
		}
		b = nb
	}
	defer b.Close()

	store := ui.NewStore()
	wiring := agent.New("supervisor-wiring", b)
	if err := store.Wire(wiring); err != nil {
		log.Fatalf("wire store: %v", err)
	}

	// HTTP server (UI + API)
	srv := ui.NewServer(cfg.SupervisorAddr, store, b)
	go func() {
		if err := srv.Run(ctx); err != nil {
			log.Printf("supervisor http: %v", err)
		}
	}()

	// In embedded mode, also spin up every other agent inside this process.
	if *embedded {
		pb, err := policy.LoadPlaybook(cfg.PlaybookPath)
		if err != nil {
			log.Fatalf("load playbook: %v", err)
		}
		kclient, _, kerr := k8s.NewClient(cfg.InCluster, cfg.KubeConfigPath)
		if kerr != nil {
			log.Printf("k8s client not available, running telemetry in idle mode: %v", kerr)
			kclient = nil
		}

		go telemetry.NewObserver(b, kclient).Run(ctx)
		go telemetry.NewRuntimeSink(b, cfg.RuntimeSinkAddr).Run(ctx)
		go correlator.New(b, cfg.CorrelationWindow).Run(ctx)
		go diagnostician.New(b).Run(ctx)
		go policy.New(b, pb, safety.NewGuard()).Run(ctx)
		go remediation.New(b, kclient, cfg.DryRun || kclient == nil).Run(ctx)
	}

	log.Printf("supervisor listening on %s (embedded=%v, nats=%s)",
		cfg.SupervisorAddr, *embedded, cfg.NatsURL)
	<-ctx.Done()
	log.Println("supervisor exited")
}
