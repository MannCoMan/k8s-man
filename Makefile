# K8s-MAS — Makefile
#
# Targets you will actually use:
#   make build          compile every binary into ./bin/
#   make test           run go test ./...
#   make lint           run go vet ./...
#   make images         build Docker images for every agent
#   make kind-up        create a local kind cluster
#   make kind-down      destroy it
#   make helm-install   deploy the chart into the current kube-context
#   make demo           kind-up + helm-install + run scenario 1
#   make scenario-1     deploy the suspicious-outbound scenario workload
#   make scenario-2     deploy the vulnerable-image scenario workload
#   make scenario-3     deploy the privilege-escalation scenario workload

SHELL := /usr/bin/env bash
GO ?= go
REGISTRY ?= k8s-mas
TAG ?= dev
BINS := supervisor observer correlator diagnostician policy-agent executor
NAMESPACE ?= mas-system
CHART := deploy/helm/k8s-mas

.PHONY: build
build:
	mkdir -p bin
	@for b in $(BINS); do \
	  echo ">> building $$b"; \
	  CGO_ENABLED=0 $(GO) build -trimpath -ldflags="-s -w" -o bin/$$b ./cmd/$$b || exit 1; \
	done

.PHONY: test
test:
	$(GO) test ./... -race -count=1

.PHONY: lint
lint:
	$(GO) vet ./...

.PHONY: tidy
tidy:
	$(GO) mod tidy

.PHONY: images
images:
	@for b in $(BINS); do \
	  echo ">> docker build $$b"; \
	  docker build --build-arg BIN=$$b -t $(REGISTRY)/$$b:$(TAG) . || exit 1; \
	done

.PHONY: kind-up
kind-up:
	kind create cluster --config deploy/kind/kind-config.yaml --name k8s-mas || true
	@echo "kind is up; context: kind-k8s-mas"

.PHONY: kind-load
kind-load: images
	@for b in $(BINS); do \
	  kind load docker-image $(REGISTRY)/$$b:$(TAG) --name k8s-mas || exit 1; \
	done

.PHONY: kind-down
kind-down:
	kind delete cluster --name k8s-mas

.PHONY: helm-install
helm-install:
	kubectl create ns $(NAMESPACE) --dry-run=client -o yaml | kubectl apply -f -
	helm upgrade --install k8s-mas $(CHART) -n $(NAMESPACE) \
	  --set image.registry=$(REGISTRY) --set image.tag=$(TAG)

.PHONY: helm-uninstall
helm-uninstall:
	helm uninstall k8s-mas -n $(NAMESPACE) || true

.PHONY: demo
demo: kind-up kind-load helm-install scenario-1
	@echo "demo ready; forward the supervisor:"
	@echo "  kubectl -n $(NAMESPACE) port-forward svc/supervisor 8080:8080"

.PHONY: scenario-1
scenario-1:
	kubectl apply -f deploy/scenarios/01-suspicious-outbound.yaml

.PHONY: scenario-2
scenario-2:
	kubectl apply -f deploy/scenarios/02-vulnerable-image.yaml

.PHONY: scenario-3
scenario-3:
	kubectl apply -f deploy/scenarios/03-privilege-escalation.yaml

.PHONY: clean
clean:
	rm -rf bin/ dist/
