# fbmon build and test targets. See docs/CLAUDE.md ("Testing commands").
# Without a local Go toolchain, Go runs in the golang Docker image.

GO_IMAGE   ?= golang:1.27-alpine
GO_CACHE   ?= $(HOME)/.cache/fbmon-go
VERSION    ?= $(shell git describe --always --dirty 2>/dev/null || echo dev)
IMAGE      ?= fbmon:latest
DEV_COMPOSE = docker compose -f deploy/docker-compose.dev.yml
# loadgen joins once tools/loadgen exists (later milestone).
DEV_SERVICES ?= firebird fbmon
STATICCHECK ?= honnef.co/go/tools/cmd/staticcheck@v0.8.2

ifeq ($(shell command -v go 2>/dev/null),)
GO = docker run --rm -u $(shell id -u):$(shell id -g) \
	-v $(CURDIR):/src -w /src -v $(GO_CACHE):/cache \
	-e HOME=/tmp -e GOCACHE=/cache/build -e GOMODCACHE=/cache/mod -e GOPATH=/cache/gopath \
	-e CGO_ENABLED=0 $(GO_IMAGE) go
else
GO = CGO_ENABLED=0 go
endif

.PHONY: build test lint fmt tidy run image dev-up dev-down compose-check scenario

$(GO_CACHE):
	@mkdir -p $@

build: | $(GO_CACHE)
	$(GO) build -trimpath -ldflags "-X main.version=$(VERSION)" -o bin/fbmon ./cmd/fbmon

test: | $(GO_CACHE)
	$(GO) test ./...

lint: | $(GO_CACHE)
	$(GO) vet ./...
	$(GO) run $(STATICCHECK) ./...

fmt: | $(GO_CACHE)
	$(GO) fmt ./...

tidy: | $(GO_CACHE)
	$(GO) mod tidy

# Run locally on :8080 with the data in ./deploy/dev/data.
run: build
	FBMON_DB_PATH=deploy/dev/data/fbmon.db FBMON_LISTEN=127.0.0.1:8080 \
	  ./bin/fbmon -config deploy/dev/config/fbmon.yaml

image:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) -f deploy/Dockerfile .

dev-up:
	$(DEV_COMPOSE) up -d --build $(DEV_SERVICES)

dev-down:
	$(DEV_COMPOSE) down

# Every compose file must stay valid (M0 acceptance check).
compose-check:
	@for f in deploy/examples/*.yml deploy/docker-compose.dev.yml; do \
	  FB_PASSWORD=x docker compose -f $$f config -q && echo "ok  $$f" || exit 1; \
	done

scenario:
	@echo "make scenario S=$(S): fault scenarios arrive with the incident and report milestones (M6, M7)." >&2
	@exit 1
