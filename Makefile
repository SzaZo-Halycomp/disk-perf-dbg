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

.PHONY: build test lint fmt tidy run image test-up test-down dev-up dev-down compose-check scenario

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

# Run the binary locally with the data in ./deploy/dev/data.
RUN_LISTEN ?= 0.0.0.0:8080
run: build
	FBMON_DB_PATH=deploy/dev/data/fbmon.db FBMON_LISTEN=$(RUN_LISTEN) \
	  ./bin/fbmon -config deploy/dev/config/fbmon.yaml

# Test environment: the image with the host's /proc and /sys, a probe dir and
# deploy/test.fbmon.yaml, reachable from the LAN on port TEST_PORT (no login:
# use it on a trusted network only). Data stays in deploy/dev/test/ across runs.
TEST_BIND ?= 0.0.0.0
TEST_PORT ?= 18080
TEST_DIR   = $(CURDIR)/deploy/dev/test
test-up: image
	@mkdir -p $(TEST_DIR)/config $(TEST_DIR)/data $(TEST_DIR)/probe
	@chmod 777 $(TEST_DIR)/config  # the container (root) saves module switches here
	@[ -f $(TEST_DIR)/config/fbmon.yaml ] || cp deploy/test.fbmon.yaml $(TEST_DIR)/config/fbmon.yaml
	-@docker rm -f fbmon-test >/dev/null 2>&1
	docker run -d --name fbmon-test --restart unless-stopped \
	  -p $(TEST_BIND):$(TEST_PORT):8080 \
	  -v $(TEST_DIR)/config:/config -v $(TEST_DIR)/data:/data \
	  -v /proc:/host/proc:ro -v /sys:/host/sys:ro -v $(TEST_DIR)/probe:/probe \
	  $(IMAGE)
	@echo "fbmon test environment: http://$$(hostname -I | awk '{print $$1}'):$(TEST_PORT)/"

test-down:
	-docker rm -f fbmon-test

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
