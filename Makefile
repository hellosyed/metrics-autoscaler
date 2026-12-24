SHELL := /bin/bash
CLUSTER := metrics-autoscaler
CONTEXT := kind-$(CLUSTER)
# The cluster targets use this file only. Your own kubeconfig is never read or changed.
KUBECONFIG := $(CURDIR)/.local/kubeconfig
export CONTEXT KUBECONFIG

NODE_IMAGE := kindest/node:v1.36.4@sha256:099e049362a1526b2db71494e1947aae99bd16290d7c895f2b7ea312e3cbfaed
KUBECTL := kubectl --context $(CONTEXT)

.DEFAULT_GOAL := help
.PHONY: help lint fmt test simulate vuln up e2e logs down

help: ## Show this list
	@awk -F ':.*## ' '/^[a-z0-9-]+:.*## / {printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

lint: ## Check formatting, vet and lint
	golangci-lint fmt --diff
	go vet ./...
	golangci-lint run

fmt: ## Format the code
	golangci-lint fmt

test: ## Run the unit tests with the race detector
	go test -race ./...

simulate: ## Run the simulation, and write its results to docs/
	go run ./cmd/simulate

vuln: ## Look for known vulnerabilities in the code and the Go release
	go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...

up: ## Start a kind cluster with the autoscaler, Prometheus and a made-up load
	@mkdir -p .local
	kind get clusters 2>/dev/null | grep -qx $(CLUSTER) || \
	  kind create cluster --name $(CLUSTER) --kubeconfig "$(KUBECONFIG)" --image $(NODE_IMAGE) --wait 2m
	docker build --tag metrics-autoscaler:dev .
	docker build --tag loadsource:dev --build-arg PACKAGE=./test/loadsource .
	kind load docker-image --name $(CLUSTER) metrics-autoscaler:dev loadsource:dev
	$(KUBECTL) apply -k test/e2e
	$(KUBECTL) --namespace demo rollout status --timeout 3m deployment

e2e: ## Run the end-to-end test on a fresh cluster from `make up`
	@test/e2e/e2e.sh

logs: ## Show what the autoscaler decides
	$(KUBECTL) --namespace demo logs deployment/metrics-autoscaler --follow

down: ## Delete the kind cluster
	kind delete cluster --name $(CLUSTER) --kubeconfig "$(KUBECONFIG)"
