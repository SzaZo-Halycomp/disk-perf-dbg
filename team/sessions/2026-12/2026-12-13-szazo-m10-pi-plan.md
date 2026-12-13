# m10-pi-plan: 2026-12-13

- **Who:** szazo on k3s-1
- **Branch:** wip/szazo/m10-pi-plan
- **Status file:** team/status/szazo.md

## Goal

Network watch (M10, ADR 007) for a friend's flaky home Wi-Fi/internet: built and merged; plan the Raspberry Pi acceptance test.

## Done

- PR #12 ADR 007 accepted; M10 steps merged: #13 Network page and discovery, #14 `net_outage` + incident trigger, #15 R14 "Network path", #16 net-path module (link, DNS, connect, traceroute), #17 network-watch examples, arm64 cross-build, network lab.
- Network lab (`make netlab-up`, `deploy/netlab/`): `make scenario S=routerdown|ispdown|dnsdown|lanbox` all give R14 naming the part; no MAC in report ZIPs. Lab stopped.
- Test fbmon (`make test-up`): all 18 modules enabled again (14 were off); net-path on.
- Deleted 15 merged `wip/szazo/*` branches. Kept `wip/szazo/bootstrap`: 2 early drafts, unrelated history, superseded by main (not needed; delete only if szazo says so).
- k3s-1: new SSH key `~/.ssh/id_ed25519` (comment "k3s-1 netwatch", no passphrase) for the Pi.

## Decisions

- Pi image is built on the Pi itself (`make image`), no qemu on k3s-1.
- Debian packages are fine: `docker.io docker-buildx docker-compose make` (buildx needed: the Dockerfile uses BuildKit platform args).
- Claude sets up and checks the Pi over SSH from k3s-1; szazo flashes the card and pulls the cable.
- Cable test on the Pi, not k3s-1 (k3s-1 runs the backuppool copy and other work).

## Open questions

- The Pi's IP address (k3s-1 cannot resolve `.local`; no network scanning): szazo reads it from the router's DHCP list.

## Next steps

1. szazo: Raspberry Pi Imager → Raspberry Pi OS Lite (64-bit); OS customisation: hostname `netwatch`, user `pi`, SSH with public-key only, paste `cat ~/.ssh/id_ed25519.pub` from k3s-1, **no Wi-Fi**. Wired boot; note its IP from the router.
2. Claude (via `ssh pi@<ip>`): `uname -m` = aarch64; `sudo apt install -y docker.io docker-buildx docker-compose make` (check names with apt); `sudo usermod -aG docker pi`.
3. Copy code: `git archive main | ssh pi@<ip> 'mkdir -p fbmon && tar -x -C fbmon'`; on the Pi `cd fbmon && make image` (native arm64); `docker image ls fbmon`.
4. `mkdir -p ~/netwatch/{config,data}`; copy `deploy/examples/network-watch.yml` → `~/netwatch/docker-compose.yml`, `network-watch.fbmon.yaml` → `config/fbmon.yaml`, set `raw_retention_days: 3`; `docker compose up -d`; UI on `http://<ip>:8080`.
5. Check: `/api/network` lists router, ISP gateway, 1.1.1.1, 8.8.8.8 (discovery) answering; add k3s-1 (192.168.201.81) as layer `lan` (it tells router-down from link-down); `/api/modules`: host, ping, net-path running.
6. Cable test (szazo): unplug the Pi 60–90 s, replug. Expect an incident (`net_outage`), Events "Network path changes" link up→down→up, report R14 "This machine's own network link was down" (90 %).
7. Optional: unplug a switch behind a `lan` target → "<device> in the local network"; router restart → "restart or power loss likely" (cuts internet for everyone).
8. After 30+ min: `docker stats --no-stream fbmon` (< 50 MB, < 2 % CPU), `du -sh ~/netwatch/data`. Then record M10 acceptance in SPEC/CHANGELOG/status.
9. Later: `zpool clear backuppool` + scrub after the copy, check R12; M8 TrueNAS acceptance.

## Files touched

- `team/sessions/2026-12/2026-12-13-szazo-m10-pi-plan.md`, `team/status/szazo.md`
