# Firebird fixtures

All files are real output of `firebirdsql/firebird:5` (5.0.4) in the dev stack, captured on
2026-12-07 with an isql workload against the dev `test.fdb`. Nothing was edited.

- `trace_fb5.txt`: `fbtracemgr -start` stdout with `time_threshold = 0` and every `log_*`
  switch on. It contains attach/detach, start/commit/rollback, statement finish with plans and
  per-table counters, `FAILED EXECUTE_STATEMENT_FINISH` (a unique-key violation and a lock
  conflict that waited 3329 ms), `ERROR AT`, a procedure with a parameter, triggers, and
  fbmon's own MON$ polling (process `/usr/local/bin/fbmon`), which the parser must drop.
- `lock_print_idle.txt`: `fb_lock_print -d <db> -o` with no waiters.
- `lock_print_pending.txt`: the same during a row-lock conflict: one owner has `Pending (1)`.
- `firebird.log`: guardian start lines and a manual sweep (start and finish).
- `proc_net_tcp.txt`, `proc_net_tcp6.txt`: `/proc/<pid>/net/tcp` and `tcp6` of the Firebird
  container (its network namespace) with two client connections on 3050 from the bridge
  gateway, a listener on 3050 and Docker's DNS listener.
