# 002: fb-trace uses the Firebird Services API, not docker exec

- **Status:** Accepted
- **Date:** 2026-12-07
- **Author:** szazo

## Context

SPEC §5.4 named `docker exec <fb-container> fbtracemgr -start -config <file>` as the
primary trace transport. fbtracemgr reads its configuration only from a file inside the
Firebird container: `-config /dev/stdin` fails on Firebird 5.0.4 with
`I/O error during "fread" operation for file "/dev/stdin"`. SPEC §10.5 allows docker exec
only of `fbtracemgr`, `fb_lock_print`, `tail` and `cat firebird.conf`, so fbmon cannot
write that file without breaking §10.5 or depending on a volume both containers share.

The Go driver (`nakagami/firebirdsql` v0.9.24) has a `TraceManager` that starts a named
session over the Services API with the configuration as a string and streams its output.
A spike against `firebirdsql/firebird:5` produced the same text format as fbtracemgr.

## Decision

fb-trace starts, lists, streams and stops its session through the Services API on the
configured `firebird.host:port`, with the configured user. It does not need docker.sock.
fb-locks and fb-log keep using docker exec (`fb_lock_print`, `tail`, `cat firebird.conf`).
§10.5 no longer lists `fbtracemgr`.

## Consequences

- fb-trace works wherever Firebird is reachable, including servers that are not containers.
- The trace user needs trace rights (SYSDBA, or a user with the `TRACE_ANY_ATTACHMENT`
  privilege) on the Services API. That is the same requirement as with fbtracemgr.
- The trace output format is unchanged, so the parser and its fixtures (real fbtracemgr
  output in `testdata/firebird/`) cover both transports.
- If the Services API is ever blocked while docker.sock is available, a docker exec
  fallback can be added behind the same parser. It is not built now.
