# fbmon build and test targets. See docs/CLAUDE.md ("Testing commands").
# Without a local Go toolchain, Go runs in the golang Docker image.

GO_IMAGE   ?= golang:1.27-alpine
GO_CACHE   ?= $(HOME)/.cache/fbmon-go
# VERSION: vX.Y.Z on a release tag, vX.Y.Z-N-gHASH after it (ADR 008); set it for a
# copy without .git (make image VERSION=v0.1.0).
VERSION    ?= $(shell git describe --match 'v[0-9]*' --always --dirty 2>/dev/null || echo dev)
# PLATFORM: build for another platform (make image PLATFORM=linux/arm64 for a
# Raspberry Pi, ADR 007); its image is tagged fbmon:<arch>, latest stays native.
PLATFORM   ?=
ARCH        = $(lastword $(subst /, ,$(PLATFORM)))
IMAGE      ?= fbmon:$(if $(PLATFORM),$(ARCH),latest)
# the same image also tagged with its version, to go back to it later (ADR 008)
IMAGE_VER  ?= fbmon:$(VERSION)$(if $(PLATFORM),-$(ARCH))
DEV_COMPOSE = docker compose -f deploy/docker-compose.dev.yml
# loadgen joins once tools/loadgen exists (later milestone).
DEV_SERVICES ?= firebird fbmon
STATICCHECK ?= honnef.co/go/tools/cmd/staticcheck@v0.8.2

ifeq ($(shell command -v go 2>/dev/null),)
GO = docker run --rm -u $(shell id -u):$(shell id -g) \
	-v $(CURDIR):/src -w /src -v $(GO_CACHE):/cache \
	-e HOME=/tmp -e GOCACHE=/cache/build -e GOMODCACHE=/cache/mod -e GOPATH=/cache/gopath \
	-e CGO_ENABLED=0 $(GO_EXTRA) $(GO_IMAGE) go
# The dev Firebird as seen from the Go container.
FB_TEST_HOST ?= host.docker.internal
FB_TEST_ENV = --add-host host.docker.internal:host-gateway \
	-e FBMON_TEST_FB_HOST=$(FB_TEST_HOST) -e FB_PASSWORD=$(FB_TEST_PASSWORD) \
	-v /var/run/docker.sock:/var/run/docker.sock --group-add $(shell stat -c %g /var/run/docker.sock) \
	-e FBMON_TEST_DOCKER_CONTAINER=fb-dev
else
GO = CGO_ENABLED=0 $(GO_EXTRA) go
FB_TEST_HOST ?= 127.0.0.1
FB_TEST_ENV = FBMON_TEST_FB_HOST=$(FB_TEST_HOST) FB_PASSWORD=$(FB_TEST_PASSWORD) FBMON_TEST_DOCKER_CONTAINER=fb-dev
endif

.PHONY: build test lint fmt tidy run image test-fb fb-tests test-net test-up test-down dev-up dev-down compose-check scenario netlab-up netlab-down release-notes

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
# test-fb runs the tests against the dev Firebird 5 (live tests included).
FB_TEST_PASSWORD ?= masterkey
test-fb: | $(GO_CACHE)
	docker compose -f deploy/docker-compose.dev.yml up -d --wait firebird
	docker exec fb-dev rm -f /var/lib/firebird/data/fbmon_probe_test.fdb
	$(MAKE) --no-print-directory GO_EXTRA='$(FB_TEST_ENV)' fb-tests

fb-tests: | $(GO_CACHE)
	$(GO) test -count=1 ./internal/firebird/ ./internal/docker/ ./internal/modules/fb...

# test-net runs the network modules' live tests against the dev Firebird.
# They need what the modules need in production (SPEC §11.0): host network,
# host pid namespace, CAP_NET_RAW/NET_ADMIN/SYS_ADMIN, docker.sock. The test
# binaries are built as you; only the binaries run as root, in a container.
NET_TEST_PKGS = netlatency tcpstats ping netpath
NET_TEST_BIN  = $(CURDIR)/build/nettest
test-net: | $(GO_CACHE)
	docker compose -f deploy/docker-compose.dev.yml up -d --wait firebird
	@mkdir -p $(NET_TEST_BIN)
	@for p in $(NET_TEST_PKGS); do $(GO) test -c -o build/nettest/$$p.test ./internal/modules/$$p/ || exit 1; done
	@net=$$(docker inspect fb-dev -f '{{range .NetworkSettings.Networks}}{{.NetworkID}}{{end}}' | cut -c1-12); \
	 ip=$$(docker inspect fb-dev -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}'); \
	 echo "capture on br-$$net, Firebird at $$ip"; \
	 for p in $(NET_TEST_PKGS); do \
	  docker run --rm --network host --pid host --cap-add NET_RAW --cap-add NET_ADMIN --cap-add SYS_ADMIN \
	   -v /var/run/docker.sock:/var/run/docker.sock -v $(NET_TEST_BIN):/t:ro \
	   -v $(CURDIR):/src:ro -w /src/internal/modules/$$p \
	   -e FBMON_TEST_NET_IFACE=br-$$net -e FBMON_TEST_FB_HOST=$$ip -e FB_PASSWORD=$(FB_TEST_PASSWORD) \
	   -e FBMON_TEST_DOCKER_CONTAINER=fb-dev -e FBMON_TEST_PING_TARGET=$$ip \
	   $(GO_IMAGE) /t/$$p.test -test.count=1 -test.v $(NET_TEST_ARGS) || exit 1; \
	 done

# Disks smart reads in the test environment (read-only device access).

test-up: image
	@mkdir -p $(TEST_DIR)/config $(TEST_DIR)/data $(TEST_DIR)/probe
	@chmod 777 $(TEST_DIR)/config  # the container (root) saves module switches here
	@[ -f $(TEST_DIR)/config/fbmon.yaml ] || cp deploy/test.fbmon.yaml $(TEST_DIR)/config/fbmon.yaml
	$(DEV_COMPOSE) up -d firebird
	-@docker rm -f fbmon-test >/dev/null 2>&1
	docker run -d --name fbmon-test --restart unless-stopped \
	  --network host --pid host --cap-add NET_RAW --cap-add NET_ADMIN --cap-add SYS_ADMIN \
	  --cap-add SYS_RAWIO -v /dev:/host/dev:ro --device-cgroup-rule 'b *:* r' \
	  $(if $(wildcard /dev/zfs),--device /dev/zfs) \
	  $(if $(wildcard deploy/dev/truenas.env),--env-file deploy/dev/truenas.env) \
	  -e FBMON_LISTEN=$(TEST_BIND):$(TEST_PORT) -e FB_PASSWORD=$(FB_TEST_PASSWORD) \
	  -v /var/run/docker.sock:/var/run/docker.sock:ro \
	  -v $(TEST_DIR)/config:/config -v $(TEST_DIR)/data:/data \
	  -v /proc:/host/proc:ro -v /sys:/host/sys:ro -v $(TEST_DIR)/probe:/probe \
	  $(IMAGE)
	@echo "fbmon test environment: http://$$(hostname -I | awk '{print $$1}'):$(TEST_PORT)/"

test-down:
	-docker rm -f fbmon-test

image:
ifneq ($(PLATFORM),)
	@docker run --rm --platform $(PLATFORM) alpine:3 true >/dev/null 2>&1 || { \
	  echo "This host cannot run $(PLATFORM) containers: install qemu-user-static (binfmt) first," >&2; \
	  echo "e.g. sudo apt install qemu-user-static, or build on the target machine." >&2; exit 1; }
endif
	docker build $(if $(PLATFORM),--platform $(PLATFORM)) --build-arg VERSION=$(VERSION) -t $(IMAGE) -t $(IMAGE_VER) -f deploy/Dockerfile .

# release-notes V=X.Y.Z prints that version's CHANGELOG section (ADR 008)
release-notes:
	@test -n "$(V)" || { echo "usage: make release-notes V=X.Y.Z" >&2; exit 1; }
	@awk -v v="$(V)" '/^## \[/ { on = index($$0, "## [" v "]") == 1; next } on' CHANGELOG.md | sed '/./,$$!d'

dev-up:
	$(DEV_COMPOSE) up -d --build $(DEV_SERVICES)

dev-down:
	$(DEV_COMPOSE) down

# Every compose file must stay valid (M0 acceptance check).
compose-check:
	@for f in deploy/examples/*.yml deploy/docker-compose.dev.yml deploy/netlab/compose.yml; do \
	  FB_PASSWORD=x docker compose -f $$f config -q && echo "ok  $$f" || exit 1; \
	done

# Network lab (SPEC §12, ADR 007): router, isp, internet and lanbox containers and an
# fbmon behind them (UI on 127.0.0.1:18090), for S=routerdown|ispdown|dnsdown|lanbox.
NETLAB = docker compose -f deploy/netlab/compose.yml
netlab-up: image
	docker build -q -t fbmon-netlab:latest -f deploy/netlab/Dockerfile .
	@mkdir -p deploy/netlab/run/config deploy/netlab/run/data
	@[ -f deploy/netlab/run/config/fbmon.yaml ] || cp deploy/netlab/fbmon.yaml deploy/netlab/run/config/fbmon.yaml
	$(NETLAB) up -d --force-recreate
	@echo "network lab: fbmon on http://127.0.0.1:18090/"

netlab-down:
	$(NETLAB) down

# Fault scenarios (SPEC §12) against make test-up: S=slowdisk|netdelay|lockwait|noindex|longtx|zfsstall;
# against make netlab-up: S=routerdown|ispdown|dnsdown|lanbox.
# Each injects its fault, asks fbmon for a range report and fails when the top
# verdict is not the expected one. slowdisk and netdelay use sudo.
scenario:
	@[ -x deploy/scenarios/$(S).sh ] || { echo "make scenario S=slowdisk|netdelay|lockwait|noindex|longtx|zfsstall|routerdown|ispdown|dnsdown|lanbox" >&2; exit 2; }
	deploy/scenarios/$(S).sh
