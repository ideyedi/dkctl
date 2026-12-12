# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 ideyedi

include hack/versions.env
export

GO        ?= go
GOEXE     := $(shell $(GO) env GOEXE)
BIN       := bin/dkctl$(GOEXE)
BUILDDATE := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
COMMIT    := $(shell git rev-parse --verify -q HEAD 2>/dev/null || echo unknown)
K8S_MINOR := $(word 2,$(subst ., ,$(KUBECTL_VERSION)))
PKG       := github.com/ideyedi/dkctl

# buildinfo.Version is intentionally not injected: local builds report "dev".
LDFLAGS := -s -w \
  -X $(PKG)/internal/buildinfo.Commit=$(COMMIT) \
  -X $(PKG)/internal/buildinfo.Date=$(BUILDDATE) \
  -X $(PKG)/internal/buildinfo.KubectlVersion=$(KUBECTL_VERSION) \
  -X $(PKG)/internal/buildinfo.K9sVersion=$(K9S_FORK_VERSION) \
  -X github.com/derailed/k9s/cmd.version=$(K9S_FORK_VERSION) \
  -X github.com/derailed/k9s/cmd.commit=$(K9S_FORK_COMMIT) \
  -X github.com/derailed/k9s/cmd.date=$(BUILDDATE) \
  -X k8s.io/component-base/version.gitVersion=$(KUBECTL_VERSION) \
  -X k8s.io/component-base/version.gitMajor=1 \
  -X k8s.io/component-base/version.gitMinor=$(K8S_MINOR) \
  -X k8s.io/component-base/version.gitTreeState=clean \
  -X k8s.io/component-base/version.buildDate=$(BUILDDATE) \
  -X k8s.io/client-go/pkg/version.gitVersion=$(KUBECTL_VERSION) \
  -X k8s.io/client-go/pkg/version.gitMajor=1 \
  -X k8s.io/client-go/pkg/version.gitMinor=$(K8S_MINOR) \
  -X k8s.io/client-go/pkg/version.gitTreeState=clean \
  -X k8s.io/client-go/pkg/version.buildDate=$(BUILDDATE)

.PHONY: build build-test test integration e2e lint licenses snapshot check-k8s tidy-check clean

build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/dkctl

# Test binary: enables DKCTL_TEST_ALLOWED_SIGNERS (build tag dkctltest).
build-test:
	CGO_ENABLED=0 $(GO) build -tags dkctltest -trimpath -ldflags '$(LDFLAGS)' -o bin/dkctl-test$(GOEXE) ./cmd/dkctl

test:
	$(GO) test ./...

integration:
	$(GO) test -tags 'integration dkctltest' ./test/integration/...

e2e:
	$(GO) test -tags e2e -timeout 30m ./test/e2e/...

lint:
	golangci-lint run ./...

licenses:
	./hack/licenses.sh

snapshot:
	goreleaser release --snapshot --clean

check-k8s:
	CHECK_K8S_REQUIRED=1 ./hack/check-k8s-versions.sh

tidy-check:
	$(GO) mod tidy && git diff --exit-code go.mod go.sum

clean:
	rm -rf bin dist THIRD_PARTY_LICENSES
