# Docs index: Disk debug tool

Every doc in this repo is listed here. When you add a file under `docs/`, add a line here. CI checks this.

| File | What's in it | Read it when |
| --- | --- | --- |
| [SPEC.md](SPEC.md) | fbmon specification: purpose, modules, data model, reports, deployment | Before designing or changing anything |
| [lessons.md](lessons.md) | Lessons learned, by area: non-obvious problems and their fixes (ADR 026) | Before working on an area; when a problem looks familiar |
| [decisions/TEMPLATE.md](decisions/TEMPLATE.md) | Empty ADR to copy | Writing a new decision |
| [decisions/001-adopt-team-workflow.md](decisions/001-adopt-team-workflow.md) | We use the team workflow | Wondering why the rules exist |
| [decisions/002-trace-over-services-api.md](decisions/002-trace-over-services-api.md) | fb-trace uses the Services API instead of docker exec fbtracemgr | Changing how the trace session is run |
| [decisions/003-central-report-rules.md](decisions/003-central-report-rules.md) | Report rules and sections live in `internal/report`, not in modules | Adding a verdict rule or a report section |
| [decisions/004-zpool-status-for-pool-health.md](decisions/004-zpool-status-for-pool-health.md) | The image ships `zpool`; the zfs module reads pool health from `zpool status -j` via `/dev/zfs` | Changing how ZFS health is read, or the image's tools |
| [decisions/005-disks-by-stable-id.md](decisions/005-disks-by-stable-id.md) | Disks are watched by `/dev/disk/by-id` ID with a saved list and names; the container reads the host's `/dev` read-only | Changing how disks are found, named or mapped into the container |
| [decisions/007-network-watch.md](decisions/007-network-watch.md) | Network watch: fbmon's second use, finding where a home/office network breaks (layered targets, outages, R14, net-path) | Working on network watch, ping targets or the Network page |
| [decisions/008-versions-and-releases.md](decisions/008-versions-and-releases.md) | SemVer `vX.Y.Z` tags on `main`, versioned images, release = CHANGELOG PR + tag + GitHub Release | Making a release or changing how versions are set |
