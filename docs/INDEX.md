# Docs index: Disk debug tool

Every doc in this repo is listed here. When you add a file under `docs/`, add a line here. CI checks this.

| File | What's in it | Read it when |
| --- | --- | --- |
| [SPEC.md](SPEC.md) | fbmon specification: purpose, modules, data model, reports, deployment | Before designing or changing anything |
| [decisions/TEMPLATE.md](decisions/TEMPLATE.md) | Empty ADR to copy | Writing a new decision |
| [decisions/001-adopt-team-workflow.md](decisions/001-adopt-team-workflow.md) | We use the team workflow | Wondering why the rules exist |
| [decisions/002-trace-over-services-api.md](decisions/002-trace-over-services-api.md) | fb-trace uses the Services API instead of docker exec fbtracemgr | Changing how the trace session is run |
| [decisions/003-central-report-rules.md](decisions/003-central-report-rules.md) | Report rules and sections live in `internal/report`, not in modules | Adding a verdict rule or a report section |
