# Copyright 2026 horusdb
# SPDX-License-Identifier: Apache-2.0

CONTROLLER_GEN ?= go run sigs.k8s.io/controller-tools/cmd/controller-gen@v0.17.3
ENVTEST ?= go run sigs.k8s.io/controller-runtime/tools/setup-envtest@release-0.20
ENVTEST_K8S_VERSION ?= 1.32.x
IMG ?= ghcr.io/horusdb/horus-operator:latest

.PHONY: generate manifests test build docker-build

generate: ## deepcopy code
	$(CONTROLLER_GEN) object:headerFile=hack/boilerplate.go.txt paths=./api/...

manifests: ## CRDs and RBAC
	$(CONTROLLER_GEN) crd:headerFile=hack/boilerplate.yaml.txt rbac:roleName=horus-operator,headerFile=hack/boilerplate.yaml.txt paths="{./api/...,./internal/...}" output:crd:artifacts:config=config/crd/bases output:rbac:artifacts:config=config/rbac
	cp config/crd/bases/*.yaml charts/horus-operator/crds/

test: ## unit and envtest tests
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_K8S_VERSION) -p path)" go test -race ./...

build:
	go build -o bin/horus-operator ./cmd/horus-operator

docker-build:
	docker build -t $(IMG) .
