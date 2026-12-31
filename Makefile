.PHONY: build test test-race test-integration test-artifact image-user-check \
	fmt fmt-check vet tidy-check golangci lint check docker-build docker-build-chaincode \
	api-check shared release-guard

.DEFAULT_GOAL := help

IMAGE           ?= metacensus/service-api-chain
CHAINCODE       ?= metacensus/service-api-chain-chaincode
IMAGE_TAG       ?= dev

# Read out of go.mod so no copy can drift from what CI's setup-go uses.
GOTOOLCHAIN_PIN ?= $(shell awk '/^toolchain /{t=$$2} /^go /{if (g == "") g = "go" $$2} END{print (t != "" ? t : g)}' go.mod)
ifeq ($(GOTOOLCHAIN_PIN),)
$(error could not read the Go toolchain from go.mod; refusing to run unpinned)
endif
# A go.work above the checkout would lift the pins; ignore it.
export GOTOOLCHAIN := $(GOTOOLCHAIN_PIN)
export GOWORK := off

# Tools run at a pinned version rather than whatever is installed: a linter
# built with an older Go refuses a newer module, and CI must agree with a laptop.
GOLANGCI_LINT := github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0

# help, latest and release come from metacensus/skills' make/release.mk
# at this commit; make fetches it into the gitignored .shared/ when it is missing.
SHARED_REF      := 7e91843ab5a55d55c1b59f9fd2898996aa083c40
SHARED          := .shared/$(SHARED_REF)
HOOKS_DIR       :=
RELEASE_CONFIRM := About to tag and push $$TAG, which publishes both images.
# No default: a release names its TYPE or VERSION.
TYPE            ?=
-include $(SHARED)/release.mk

## shared — fetch the shared make fragment at SHARED_REF
shared: $(SHARED)/release.mk

$(SHARED)/release.mk:
	mkdir -p $(@D) && curl -fsSL https://raw.githubusercontent.com/metacensus/skills/$(SHARED_REF)/make/release.mk -o $@.tmp && mv $@.tmp $@

## build — compile both binaries into bin/
build:
	go build -trimpath -o bin/service ./cmd/service
	go build -trimpath -o bin/chaincode ./cmd/chaincode

## test — unit tests
test:
	go test ./...

## test-race — unit tests alone under the race detector; `test-integration` runs them too
test-race:
	go test -race -count=1 ./...

## test-integration — every unit test, the gateway and the store.Store conformance suite against Microfab (needs Docker)
test-integration:
	go test -tags=integration -race -count=1 -timeout 15m ./...

## test-artifact — the built images against Microfab (needs Docker; SERVICE_IMAGE and CHAINCODE_IMAGE, full refs, skip the build)
test-artifact: $(if $(SERVICE_IMAGE),,docker-build docker-build-chaincode)
	SERVICE_IMAGE=$(or $(SERVICE_IMAGE),$(IMAGE):$(IMAGE_TAG)) CHAINCODE_IMAGE=$(or $(CHAINCODE_IMAGE),$(CHAINCODE):$(IMAGE_TAG)) \
		go test -tags=artifact -count=1 -timeout 15m ./integration/...

## image-user-check — fail unless each image runs as a user other than root (needs Docker; SERVICE_IMAGE and CHAINCODE_IMAGE, full refs, skip the build)
image-user-check: $(if $(SERVICE_IMAGE),,docker-build docker-build-chaincode)
	@set -e; failed=0; \
	for image in $(or $(SERVICE_IMAGE),$(IMAGE):$(IMAGE_TAG)) $(or $(CHAINCODE_IMAGE),$(CHAINCODE):$(IMAGE_TAG)); do \
		user=$$(docker image inspect --format '{{.Config.User}}' "$$image"); \
		case $$user in \
			'' | root | 0 | 0:* | root:*) echo "FAIL $$image: runs as root (Config.User is '$$user')" >&2; failed=1 ;; \
			*) echo "ok   $$image: runs as $$user" ;; \
		esac; \
	done; \
	exit $$failed

## api-check — what an api change can break here: build, unit tests, storetest (needs Docker)
#
# metacensus/library-api runs this against each api pull request, with this module's
# api requirement replaced by the commit under test. Nothing that reflects only
# this service's own state (lint, format, vuln scan, images, artifact suite) runs.
api-check:
	go build ./...
	go test -count=1 ./...
	go test -tags=integration -count=1 -timeout 15m -run '^TestStore_Conformance$$' ./internal/gateway/

## fmt — rewrite with gofmt
fmt:
	gofmt -w .

## fmt-check — fail if gofmt would rewrite anything
fmt-check:
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt would rewrite:"; echo "$$unformatted"; exit 1; \
	fi

## vet — go vet, integration- and artifact-tagged code included
vet:
	go vet ./...
	go vet -tags=integration ./...
	go vet -tags=artifact ./...

## tidy-check — fail if go mod tidy would change go.mod or go.sum
tidy-check:
	go mod tidy -diff

## golangci — golangci-lint, from .golangci.yml
golangci:
	go run $(GOLANGCI_LINT) run ./...

## lint — formatting, vet, module freshness and golangci-lint
lint: fmt-check vet tidy-check golangci

## check — lint, race tests, the integration suites, the artifact suite and the image user check
check: shared lint test-integration test-artifact image-user-check

## docker-build — build the API image for this machine's arch
docker-build:
	docker build --target service -t $(IMAGE):$(IMAGE_TAG) .

## docker-build-chaincode — build the chaincode image for this machine's arch
docker-build-chaincode:
	docker build --target chaincode -t $(CHAINCODE):$(IMAGE_TAG) .

## release-guard — refuse a release while go.mod requires an unreleased metacensus/library-api, the tree is dirty, or HEAD is off origin/main
release-guard:
	@set -e; \
	API=$$(GOWORK=off go list -m -f '{{.Version}}{{with .Replace}} => {{.Path}} {{.Version}}{{end}}' github.com/metacensus/library-api); \
	if printf '%s' "$$API" | grep -Eq '[0-9]{14}-[0-9a-f]{12}|=>'; then \
		echo "Error: go.mod requires github.com/metacensus/library-api $$API, not a release; refusing to tag"; \
		exit 1; \
	fi; \
	if [ -n "$$(git status --porcelain)" ]; then \
		echo "Error: working tree is dirty; commit or clean it before releasing"; \
		exit 1; \
	fi; \
	git fetch -q origin main; \
	if ! git merge-base --is-ancestor HEAD origin/main; then \
		echo "Error: HEAD is not on origin/main; refusing to tag"; \
		exit 1; \
	fi
