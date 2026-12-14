package report

import (
	"strings"
	"testing"

	"fbmon/internal/store"
)

var (
	port3050 = map[string]string{"port": "3050"}
	resIO    = map[string]string{"resource": "io"}
	resCPU   = map[string]string{"resource": "cpu"}
	resMem   = map[string]string{"resource": "memory"}
	sda      = map[string]string{"dev": "sda"}
)

// baseline writes quiet values of every module for 10 minutes, so each
// rule has data and the modules count as available.
func (f *fx) baseline() {
	n, step := 61, 10.0
	f.flat("net-latency", "net.resp_max_ms", "ms", port3050, 40, n, step)
	f.flat("fb-probe", "fbprobe.commit_ms", "ms", nil, 3, n, step)
	f.flat("fsync-probe", "fsync.p95_ms", "ms", nil, 2, n, step)
	f.flat("disks", "disk.w_await_ms", "ms", sda, 1, n, step)
	f.flat("host", "psi.full_pct", "%", resIO, 0, n, step)
	f.flat("host", "psi.some_pct", "%", resCPU, 3, n, step)
	f.flat("host", "psi.full_pct", "%", resMem, 0, n, step)
	f.flat("host", "cpu.steal_pct", "%", nil, 0, n, step)
	f.flat("host", "swap.used_mb", "MiB", nil, 100, n, step)
	f.flat("fb-trace", "fbtrace.max_commit_ms", "ms", nil, 5, n, step)
	f.flat("fb-trace", "fbtrace.lock_conflicts", "", nil, 0, n, step)
	f.flat("fb-locks", "fblock.pending_owners", "", nil, 0, n, step)
	f.flat("fb-mon", "fb.oldest_tx_age_s", "s", nil, 20, n, step)
	f.flat("fb-header", "fb.gap", "", nil, 50, n, step)
	f.flat("ping", "ping.rtt_ms", "ms", map[string]string{"ip": "10.0.0.5"}, 0.4, n, step)
	f.flat("ping", "ping.loss_pct", "%", map[string]string{"ip": "10.0.0.5"}, 0, n, step)
	f.flat("tcp-stats", "tcp.client_rtt_ms", "ms", map[string]string{"ip": "10.0.0.5"}, 0.5, n, step)
	f.flat("tcp-stats", "tcp.client_retrans", "", map[string]string{"ip": "10.0.0.5"}, 0, n, step)
	f.flat("cgroup", "cg.throttled_pct", "%", fbdev, 0, n, step)
	f.flat("cgroup", "cg.mem_limit_pct", "%", fbdev, 40, n, step)
	f.flat("zfs", "zfs.txg_sync_max_ms", "ms", tank, 120, n, step)
	f.flat("disks", "disk.w_s", "/s", sdb, 30, n, step)
	f.flat("truenas-jobs", "truenas.heavy_jobs_running", "", nil, 0, n, step)
	f.exec(`INSERT INTO zfs_txg(ts, pool, txg, ndirty, stime_ms) VALUES (?, 'tank', 100, 1048576, 150)`, f.at(300))
	f.exec(`INSERT INTO smart_snapshot(ts, dev, state, model, smr, load_cycles_h) VALUES (?, 'sdb', 'ok', 'WDC WD40EFRX-68N32N0', 0, 2)`, f.at(1))
	f.flat("zfs", "zfs.pool_errors", "", tank, 0, 11, 60)
	for _, d := range []string{"sdb", "sdc"} {
		f.exec(`INSERT INTO zfs_vdev(ts, pool, vdev, state, read_errors, write_errors, checksum_errors, slow_ios, leaf)
			VALUES (?, 'tank', ?, 'ONLINE', 0, 0, 0, 0, 1)`, f.at(-3600), d)
	}
	f.flat("host", "nic.util_pct", "%", eno1, 20, n, step)
}

var (
	fbdev = map[string]string{"container": "fb-dev"}
	tank  = map[string]string{"pool": "tank"}
	sdb   = map[string]string{"dev": "sdb"}
	eno1  = map[string]string{"iface": "eno1"}
)

func TestQuietRangeHasNoTopVerdict(t *testing.T) {
	f := newFx(t)
	f.baseline()
	res := f.eval(600)
	if res.Top != nil {
		t.Errorf("top verdict on quiet data: %+v", *res.Top)
	}
	for _, v := range res.Verdicts {
		if v.Fired() {
			t.Errorf("%s fired: %s %+v", v.Rule, v.Summary, v.Evidence)
		}
	}
	for _, id := range []string{"R6", "R8", "R9", "R11", "R12", "R13"} {
		if v := verdict(res, id); v.Status != StatusNotFired {
			t.Errorf("%s %+v", id, v)
		}
	}
}

func TestPlatformRulesWithoutTheirModules(t *testing.T) {
	f := newFx(t)
	f.flat("host", "psi.full_pct", "%", resIO, 0, 61, 10)
	res := f.eval(600)
	for id, mod := range map[string]string{"R8": "zfs", "R9": "truenas-jobs"} {
		if v := verdict(res, id); v.Status != StatusNotEvaluated || !strings.Contains(v.Summary, mod) {
			t.Errorf("%s %+v", id, v)
		}
	}
}

func TestR1DiskSync(t *testing.T) {
	f := newFx(t)
	f.baseline()
	// 60 s of slow syncs from 300 s: the probe's commit and the app's
	// requests wait, fsync is slow.
	f.series("fb-probe", "fbprobe.commit_ms", "ms", nil, 305, 10, 4200, 8100, 6000, 3900, 2500)
	f.series("fsync-probe", "fsync.p95_ms", "ms", nil, 305, 10, 400, 820, 610, 300)
	f.series("net-latency", "net.resp_max_ms", "ms", port3050, 305, 10, 2000, 9000, 22000, 4000)
	f.exec(`INSERT INTO net_stall(ts, client_ip, client_port, server_port, kind, duration_ms) VALUES (?, '10.0.0.5', 50000, 3050, 'server', 22012)`, f.at(310))
	res := f.eval(600)
	v := verdict(res, "R1")
	if !v.Fired() || v.Confidence < 0.7 || topID(res) != "R1" {
		t.Fatalf("R1 %+v top %s", v, topID(res))
	}
	if !strings.Contains(v.Summary, "fb-probe's own commit took 8.1 s") {
		t.Errorf("summary %q", v.Summary)
	}
	if r2 := verdict(res, "R2"); r2.Fired() {
		t.Errorf("R2 fired: %+v", r2)
	}
}

func TestR1NeedsASymptom(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("fsync-probe", "fsync.p95_ms", "ms", nil, 305, 10, 400, 820) // slow disk, nobody waited
	v := verdict(f.eval(600), "R1")
	if v.Fired() || !strings.Contains(v.Summary, "nobody") && !strings.Contains(v.Summary, "no request") {
		t.Errorf("R1 %+v", v)
	}
}

func TestR2LockWait(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("fb-locks", "fblock.pending_owners", "", nil, 305, 10, 1, 1, 1)
	f.series("net-latency", "net.resp_max_ms", "ms", port3050, 305, 10, 4000, 14000)
	f.exec(`INSERT INTO fb_trace_event(ts, event, failed, duration_ms, fetches, sql, error) VALUES (?, 'statement', 1, 14854, 12, 'UPDATE TRC SET QTY = 9 WHERE ID = 12', 'deadlock ; update conflicts with concurrent update ; concurrent transaction number is 11621')`, f.at(330))
	f.exec(`INSERT INTO fb_transaction(ts, tra_id, ip, age_s) VALUES (?, 11621, '10.0.0.9', 40)`, f.at(320))
	// an older, idle client transaction: not the one that held the lock
	f.exec(`INSERT INTO fb_transaction(ts, tra_id, ip, isolation, age_s) VALUES (?, 9000, '10.0.0.3', 'snapshot', 900)`, f.at(320))
	res := f.eval(600)
	v := verdict(res, "R2")
	if !v.Fired() || v.Confidence < 0.8 || topID(res) != "R2" {
		t.Fatalf("R2 %+v top %s", v, topID(res))
	}
	if !strings.Contains(v.Summary, "held by transaction 11621 (client 10.0.0.9") {
		t.Errorf("summary %q", v.Summary)
	}
	// The waiting UPDATE is slow but did no work: R3 calls it a victim.
	if r3 := verdict(res, "R3"); r3.Confidence >= MinTopConfidence {
		t.Errorf("R3 %+v", r3)
	}
}

func TestR3SlowQuery(t *testing.T) {
	f := newFx(t)
	f.baseline()
	for i := range 4 {
		f.exec(`INSERT INTO fb_trace_event(ts, event, failed, duration_ms, reads, fetches, sql, plan) VALUES (?, 'statement', 0, ?, 0, 41000000, ?, 'PLAN (BIG NATURAL)')`,
			f.at(float64(300+i*20)), 2400+i*100, "SELECT * FROM BIG WHERE NOTE = 'x"+strings.Repeat("y", i)+"'")
	}
	res := f.eval(600)
	v := verdict(res, "R3")
	if !v.Fired() || v.Confidence != 0.85 || topID(res) != "R3" {
		t.Fatalf("R3 %+v top %s", v, topID(res))
	}
	if !strings.Contains(v.Summary, "SELECT [") || strings.Contains(v.Summary, "BIG") || strings.Contains(v.Summary, "NOTE") {
		t.Errorf("summary leaks or misses: %q", v.Summary)
	}
	if !strings.Contains(v.Evidence[0].Text, "4× slow") {
		t.Errorf("one fingerprint for the four: %+v", v.Evidence)
	}
}

func TestR4ClientDelay(t *testing.T) {
	f := newFx(t)
	f.baseline()
	if _, err := f.st.AddMark(f.ctx, store.Mark{TS: f.at(320), Note: "hang", Source: "ui"}); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO net_stall(ts, client_ip, client_port, server_port, kind, duration_ms) VALUES (?, '10.0.0.5', 50000, 3050, 'client', 12000)`, f.at(305))
	res := f.eval(600)
	v := verdict(res, "R4")
	if !v.Fired() || v.Confidence != 0.7 || topID(res) != "R4" {
		t.Fatalf("R4 %+v top %s", v, topID(res))
	}
	// Without a mark or an incident the rule does not judge.
	f2 := newFx(t)
	f2.baseline()
	if v := verdict(f2.eval(600), "R4"); v.Status != StatusNotEvaluated {
		t.Errorf("R4 without mark %+v", v)
	}
}

// fbmon's own polling connection pauses for exactly its interval: that is
// not a slow client.
func TestR4IgnoresPollers(t *testing.T) {
	f := newFx(t)
	f.baseline()
	if _, err := f.st.AddMark(f.ctx, store.Mark{TS: f.at(320), Note: "hang", Source: "ui"}); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO net_stall(ts, client_ip, client_port, server_port, kind, duration_ms) VALUES
		(?, '192.168.0.1', 58594, 3050, 'client', 9987), (?, '192.168.0.1', 58594, 3050, 'client', 9997)`, f.at(310), f.at(320))
	v := verdict(f.eval(600), "R4")
	noted := false
	for _, ev := range v.Evidence {
		noted = noted || strings.Contains(ev.Text, "192.168.0.1:58594 every 10.0 s")
	}
	if v.Fired() || !noted {
		t.Fatalf("R4 %+v", v)
	}
	// a real client's long pause still counts next to the poller
	f.exec(`INSERT INTO net_stall(ts, client_ip, client_port, server_port, kind, duration_ms) VALUES (?, '10.0.0.5', 50000, 3050, 'client', 12000)`, f.at(305))
	if v := verdict(f.eval(600), "R4"); !v.Fired() || !strings.Contains(v.Summary, "12.0 s") {
		t.Errorf("R4 %+v", v)
	}
}

// A mark or an incident starts an extra fb-mon cycle, so the poller's last
// pause before it is cut short (recorded on k3s-1: 5 × 9.99 s, then 6.75 s).
// A poller never pauses longer than its period: it is still a poller.
func TestR4PollerCutShort(t *testing.T) {
	f := newFx(t)
	f.baseline()
	if _, err := f.st.AddMark(f.ctx, store.Mark{TS: f.at(320), Note: "hang", Source: "ui"}); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO net_stall(ts, client_ip, client_port, server_port, kind, duration_ms) VALUES
		(?, '172.30.0.1', 57780, 3050, 'client', 9991), (?, '172.30.0.1', 57780, 3050, 'client', 9992),
		(?, '172.30.0.1', 57780, 3050, 'client', 9995), (?, '172.30.0.1', 57780, 3050, 'client', 6746)`,
		f.at(280), f.at(290), f.at(300), f.at(310))
	if v := verdict(f.eval(600), "R4"); v.Fired() {
		t.Fatalf("poller cut short fired R4: %+v", v)
	}
	// one long pause next to shorter ones is a client, not a poller
	f.exec(`INSERT INTO net_stall(ts, client_ip, client_port, server_port, kind, duration_ms) VALUES
		(?, '10.0.0.5', 50000, 3050, 'client', 12000), (?, '10.0.0.5', 50000, 3050, 'client', 6000)`, f.at(300), f.at(305))
	if v := verdict(f.eval(600), "R4"); !v.Fired() || !strings.Contains(v.Summary, "12.0 s") {
		t.Errorf("R4 %+v", v)
	}
}

func TestR5Network(t *testing.T) {
	f := newFx(t)
	f.baseline()
	ip := map[string]string{"ip": "10.0.0.5"}
	f.series("ping", "ping.rtt_ms", "ms", ip, 302, 10, 501, 502, 500, 503, 501)
	f.series("ping", "ping.loss_pct", "%", ip, 302, 10, 0, 33.3, 0, 33.3)
	f.series("tcp-stats", "tcp.client_rtt_ms", "ms", ip, 302, 10, 480, 510, 505)
	f.series("tcp-stats", "tcp.client_retrans", "", ip, 302, 10, 2, 3, 1)
	res := f.eval(600)
	v := verdict(res, "R5")
	if !v.Fired() || v.Confidence < 0.9 || topID(res) != "R5" {
		t.Fatalf("R5 %+v top %s", v, topID(res))
	}
}

func TestR5IgnoresASingleSpike(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("ping", "ping.rtt_ms", "ms", map[string]string{"ip": "10.0.0.5"}, 302, 10, 957) // a container starting
	if v := verdict(f.eval(600), "R5"); v.Fired() {
		t.Errorf("R5 %+v", v)
	}
}

// A client that left answers no pings; that is not a network problem.
func TestR5IgnoresADepartedClient(t *testing.T) {
	f := newFx(t)
	f.baseline()
	gone, stays := map[string]string{"ip": "10.0.0.8"}, map[string]string{"ip": "10.0.0.9"}
	f.series("tcp-stats", "tcp.client_rtt_ms", "ms", gone, 300, 10, 1, 1)
	f.series("tcp-stats", "tcp.client_rtt_ms", "ms", stays, 300, 10, 1, 1, 1, 1, 1, 1, 1, 1)
	f.series("ping", "ping.loss_pct", "%", gone, 300, 10, 0, 0, 0, 100, 100, 100)
	f.series("tcp-stats", "tcp.client_retrans", "", gone, 300, 10, 1)
	if v := verdict(f.eval(600), "R5"); v.Fired() {
		t.Errorf("R5 %+v", v)
	}
}

// Ping loss with healthy TCP is not a network problem of the application.
func TestR5PingLossAloneDoesNotFire(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("ping", "ping.loss_pct", "%", map[string]string{"ip": "10.0.0.5"}, 300, 10, 100, 0, 100, 0, 33.3)
	if v := verdict(f.eval(600), "R5"); v.Fired() {
		t.Errorf("R5 %+v", v)
	}
}

func TestR6Pressure(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("host", "psi.some_pct", "%", resCPU, 0, 10, 80, 85, 90, 88, 92, 95, 90, 85, 87, 91)
	f.series("host", "swap.used_mb", "MiB", nil, 600, 10, 900)
	res := f.eval(610)
	v := verdict(res, "R6")
	if !v.Fired() || v.Confidence != 0.7 {
		t.Fatalf("R6 %+v", v)
	}
}

func TestR7LongTransaction(t *testing.T) {
	f := newFx(t)
	f.baseline()
	ages := make([]float64, 30)
	gaps := make([]float64, 30)
	for i := range ages {
		ages[i] = 3500 + float64(i)*10
		gaps[i] = 50 + float64(i)*200
	}
	f.series("fb-mon", "fb.oldest_tx_age_s", "s", nil, 305, 10, ages...)
	f.series("fb-header", "fb.gap", "", nil, 305, 10, gaps...)
	f.exec(`INSERT INTO fb_transaction(ts, tra_id, ip, age_s) VALUES (?, 4242, '10.0.0.7', 3790)`, f.at(595))
	// the engine's garbage collector: older, but it holds nothing back
	f.exec(`INSERT INTO fb_transaction(ts, tra_id, ip, user_name, read_only, isolation, age_s)
		VALUES (?, 18608, '', 'Garbage Collector', 1, 'read committed record version', 9000)`, f.at(595))
	res := f.eval(598) // the baseline's last point is at 600
	v := verdict(res, "R7")
	if !v.Fired() || v.Confidence != 0.85 || topID(res) != "R7" {
		t.Fatalf("R7 %+v top %s", v, topID(res))
	}
	if !strings.Contains(v.Summary, "Oldest transaction: 4242") {
		t.Errorf("summary %q", v.Summary)
	}
}

func TestR6ContainerThrottled(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("cgroup", "cg.throttled_pct", "%", fbdev, 300, 5, 30, 45, 50, 40, 35, 30, 45, 50)
	v := verdict(f.eval(600), "R6")
	if !v.Fired() || !strings.Contains(v.Summary, "cg.throttled_pct") {
		t.Errorf("R6 %+v", v)
	}
}

func TestR8ZFSStall(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("fb-probe", "fbprobe.commit_ms", "ms", nil, 305, 10, 4200, 8100)
	f.exec(`INSERT INTO zfs_txg(ts, pool, txg, ndirty, stime_ms) VALUES (?, 'tank', 101, 734003200, 7300)`, f.at(318))
	res := f.eval(600)
	v := verdict(res, "R8")
	if !v.Fired() || v.Confidence != 0.85 || topID(res) != "R8" || !strings.Contains(v.Summary, "7.3 s") {
		t.Fatalf("R8 %+v top %s", v, topID(res))
	}
	if !strings.Contains(v.Evidence[0].Text, "700 MiB dirty") {
		t.Errorf("evidence %q", v.Evidence[0].Text)
	}
}

// The long txg finished after the incident: its sync overlapped it.
func TestR8TxgEndingAfterTheWindow(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("fb-probe", "fbprobe.commit_ms", "ms", nil, 591, 5, 4200, 8100) // during the sync (587–650 s)
	f.exec(`INSERT INTO zfs_txg(ts, pool, txg, ndirty, stime_ms) VALUES (?, 'tank', 102, 34000000, 63000)`, f.at(650))
	v := verdict(f.eval(600), "R8")
	if !v.Fired() || v.Confidence != 0.85 || !strings.Contains(v.Summary, "63.0 s") {
		t.Fatalf("R8 %+v", v)
	}
}

func TestR8SlowTxgNobodyWaited(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.exec(`INSERT INTO zfs_txg(ts, pool, txg, ndirty, stime_ms) VALUES (?, 'tank', 101, 1048576, 9000)`, f.at(318))
	if v := verdict(f.eval(600), "R8"); v.Fired() || !strings.Contains(v.Summary, "no request") {
		t.Errorf("R8 %+v", v)
	}
}

func TestR9ScrubDuringStall(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("net-latency", "net.resp_max_ms", "ms", port3050, 305, 10, 4000, 14000)
	f.exec(`INSERT INTO truenas_job(ts_start, ts_end, job_id, method, description, state, heavy) VALUES
		(?, NULL, 'pool:tank:scrub:1', 'pool.scan.scrub', 'scrub of pool tank', 'SCANNING', 1),
		(?, ?, '77', 'disk.sync_all', '', 'SUCCESS', 0)`, f.at(-3600), f.at(100), f.at(101))
	res := f.eval(600)
	v := verdict(res, "R9")
	if !v.Fired() || v.Confidence != 0.6 || !strings.Contains(v.Summary, "scrub of pool tank") || strings.Contains(v.Summary, "sync_all") {
		t.Fatalf("R9 %+v", v)
	}
	if topID(res) != "R9" {
		t.Errorf("top %s", topID(res))
	}
}

// A scrub stalls ZFS on its pool: R8 fires, names the scrub, and R9 (the cause
// behind the stall) ranks first. Seen on TrueNAS during the M8 acceptance.
func TestR9ScrubBehindZFSStall(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("fb-probe", "fbprobe.commit_ms", "ms", nil, 305, 10, 4200, 8100)
	f.exec(`INSERT INTO zfs_txg(ts, pool, txg, ndirty, stime_ms) VALUES (?, 'tank', 101, 4000000, 6600)`, f.at(318))
	f.exec(`INSERT INTO truenas_job(ts_start, ts_end, job_id, method, description, state, heavy) VALUES
		(?, NULL, 'pool:tank:scrub:1', 'pool.scan.scrub', 'scrub of pool tank', 'SCANNING', 1),
		(?, NULL, 'pool:other:scrub:1', 'pool.scan.scrub', 'scrub of pool other', 'SCANNING', 1)`, f.at(-120), f.at(-120))
	res := f.eval(600)
	r8, r9 := verdict(res, "R8"), verdict(res, "R9")
	if !r8.Fired() || r8.Confidence != 0.85 || !strings.Contains(r8.Summary, "during scrub of pool tank (R9)") ||
		strings.Contains(r8.Summary, "pool other") {
		t.Errorf("R8 %+v", r8)
	}
	if !r9.Fired() || r9.Confidence != 0.9 || topID(res) != "R9" {
		t.Fatalf("R9 %+v top %s", r9, topID(res))
	}
	if last := r9.Evidence[len(r9.Evidence)-1]; !strings.Contains(last.Text, "pool tank took 6.6 s") {
		t.Errorf("R9 evidence %q", last.Text)
	}
}

// A scrub of another pool does not explain the stall: R8 stays on top.
func TestR8StallScrubOnOtherPool(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("fb-probe", "fbprobe.commit_ms", "ms", nil, 305, 10, 4200, 8100)
	f.exec(`INSERT INTO zfs_txg(ts, pool, txg, ndirty, stime_ms) VALUES (?, 'tank', 101, 4000000, 6600)`, f.at(318))
	f.exec(`INSERT INTO truenas_job(ts_start, ts_end, job_id, method, description, state, heavy) VALUES
		(?, NULL, 'pool:other:scrub:1', 'pool.scan.scrub', 'scrub of pool other', 'SCANNING', 1)`, f.at(-120))
	res := f.eval(600)
	if r8 := verdict(res, "R8"); topID(res) != "R8" || strings.Contains(r8.Summary, "during") {
		t.Errorf("top %s, R8 %+v", topID(res), r8)
	}
}

func TestR11SMRAndLoadCycles(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.exec(`INSERT INTO smart_snapshot(ts, dev, state, model, smr, smr_reason, load_cycles_h) VALUES
		(?, 'sdb', 'ok', 'WDC WD40EFAX-68JH4N0', 1, 'known SMR model: WD Red (EFAX)', 45)`, f.at(2))
	f.series("smart", "smart.load_cycles_per_h", "/h", sdb, 2, 3600, 45)
	res := f.eval(600)
	v := verdict(res, "R11")
	if !v.Fired() || v.Confidence != 0.65 || !strings.Contains(v.Summary, "SMR disk(s) sdb took writes") ||
		!strings.Contains(v.Summary, "load cycles") {
		t.Fatalf("R11 %+v", v)
	}
	if res.Top != nil {
		t.Errorf("a finding became the top verdict: %+v", *res.Top)
	}
}

func TestR10AndR11Findings(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.exec(`INSERT INTO tcp_conn(ts, client_ip, client_port, server_port, state) VALUES
		(?, '10.0.0.5', 50000, 3050, 'ESTABLISHED'), (?, '10.0.0.5', 50001, 8100, 'ESTABLISHED'),
		(?, '10.0.0.6', 50002, 3050, 'ESTABLISHED')`, f.at(10), f.at(10), f.at(10))
	f.exec(`INSERT INTO config_change(ts, module, key, old, new) VALUES (?, 'fb-header', 'forced_writes', NULL, 'off')`, f.at(5))
	res := f.eval(600)
	r10, r11 := verdict(res, "R10"), verdict(res, "R11")
	if !r10.Fired() || !strings.Contains(r10.Evidence[0].Text, "10.0.0.6") || strings.Contains(r10.Evidence[0].Text, "10.0.0.5") {
		t.Errorf("R10 %+v", r10)
	}
	if !r11.Fired() || r11.Kind != KindFinding {
		t.Errorf("R11 %+v", r11)
	}
	if res.Top != nil {
		t.Errorf("a finding became the top verdict: %+v", *res.Top)
	}
}

func TestIncidentWindow(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("fb-probe", "fbprobe.commit_ms", "ms", nil, 305, 10, 4200, 8100)
	f.series("fsync-probe", "fsync.p95_ms", "ms", nil, 305, 10, 400, 820)
	in, err := f.st.SaveIncident(f.ctx, store.Incident{OpenedAt: f.at(300), ClosedAt: f.at(330),
		Triggers: []store.Trigger{{Name: "probe_commit"}}, Summary: "probe commit"})
	if err != nil {
		t.Fatal(err)
	}
	res := f.eval(600)
	if len(res.Windows) != 2 || res.Windows[1].Incident.ID != in.ID || res.Windows[1].Top == nil || res.Windows[1].Top.Rule != "R1" {
		t.Fatalf("windows %+v", res.Windows)
	}
	if v := verdict(res, "R1"); v.Window != "incident 1" {
		t.Errorf("best R1 from %q", v.Window)
	}
}

func TestNotEvaluatedWithoutModules(t *testing.T) {
	f := newFx(t)
	res := f.eval(600) // no data at all
	for _, v := range res.Verdicts {
		if v.Status != StatusNotEvaluated {
			t.Errorf("%s: %s %q", v.Rule, v.Status, v.Summary)
		}
	}
}

// R8 names the write throttle: dirty data hit its maximum, writers stopped.
func TestR8WriteThrottle(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("fb-probe", "fbprobe.commit_ms", "ms", nil, 305, 10, 4200, 8100)
	f.exec(`INSERT INTO zfs_txg(ts, pool, txg, ndirty, stime_ms) VALUES (?, 'tank', 101, 734003200, 7300)`, f.at(318))
	f.flat("zfs", "zfs.tx_delayed_s", "/s", nil, 0, 61, 10)
	f.series("zfs", "zfs.tx_over_max_s", "/s", nil, 310, 10, 0, 40, 0)
	v := verdict(f.eval(600), "R8")
	var text string
	for _, ev := range v.Evidence {
		if strings.HasPrefix(ev.Metric, "zfs.tx_over_max_s") {
			text = ev.Text
		}
	}
	if !v.Fired() || !strings.Contains(text, "writes stopped") {
		t.Errorf("R8 %+v", v)
	}
}

// Recorded on k3s-1 (2026-12-13): a raidz2 whose last scrub repaired 176K,
// three disks with checksum errors; one more error during the range.
func TestR12PoolHealth(t *testing.T) {
	f := newFx(t)
	f.baseline()
	for d, n := range map[string]int{"sdd": 2, "sde": 1, "sdf": 1} {
		f.exec(`INSERT INTO zfs_vdev(ts, pool, vdev, state, read_errors, write_errors, checksum_errors, slow_ios, leaf)
			VALUES (?, 'tank', ?, 'ONLINE', 0, 0, ?, 0, 1)`, f.at(-600), d, n)
	}
	f.exec(`INSERT INTO zfs_vdev(ts, pool, vdev, state, read_errors, write_errors, checksum_errors, slow_ios, leaf)
		VALUES (?, 'tank', 'sdd', 'ONLINE', 0, 0, 3, 0, 1)`, f.at(200))
	f.exec(`INSERT INTO config_change(ts, module, key, old, new) VALUES (?, 'zfs', 'zfs pool tank scan', '',
		'scrub finished 2026-12-13 01:29 UTC: repaired 176 KiB, 0 errors')`, f.at(-600))
	res := f.eval(600)
	v := verdict(res, "R12")
	if !v.Fired() || v.Confidence != 0.8 || !strings.Contains(v.Summary, "tank/sdd +1") ||
		!strings.Contains(v.Summary, "tank/sde 1") {
		t.Fatalf("R12 %+v", v)
	}
	if len(v.Evidence) != 4 || !strings.Contains(v.Evidence[3].Text, "repaired 176 KiB") {
		t.Errorf("evidence %+v", v.Evidence)
	}
	if res.Top != nil {
		t.Errorf("a finding is not a top verdict: %+v", *res.Top)
	}
	// a faulted disk
	f.exec(`INSERT INTO zfs_vdev(ts, pool, vdev, state, read_errors, write_errors, checksum_errors, slow_ios, leaf)
		VALUES (?, 'tank', 'sdc', 'FAULTED', 12, 0, 0, 3, 1)`, f.at(400))
	if v := verdict(f.eval(600), "R12"); !v.Fired() || v.Confidence != 0.9 || !strings.Contains(v.Summary, "tank/sdc FAULTED") ||
		!strings.Contains(v.Summary, "slow I/Os") {
		t.Errorf("R12 faulted %+v", v)
	}
}

func TestR12WithoutZpool(t *testing.T) {
	f := newFx(t)
	f.flat("zfs", "zfs.txg_sync_max_ms", "ms", tank, 120, 61, 10)
	if v := verdict(f.eval(600), "R12"); v.Fired() || !strings.Contains(v.Summary, "zpool status") {
		t.Errorf("R12 %+v", v)
	}
}

// Recorded on k3s-1 (2026-12-13): a copy filled the 1 Gbit/s link.
func TestR13LinkSaturated(t *testing.T) {
	f := newFx(t)
	f.baseline()
	f.series("host", "nic.util_pct", "%", eno1, 300, 10, 99, 98.8, 99.1, 97, 99)
	f.series("host", "nic.rx_mbit_s", "Mbit/s", eno1, 300, 10, 988, 985, 990)
	f.series("host", "nic.tx_mbit_s", "Mbit/s", eno1, 300, 10, 2, 3, 2)
	v := verdict(f.eval(600), "R13")
	if !v.Fired() || !strings.Contains(v.Summary, "eno1 (receiving, 5 of") {
		t.Errorf("R13 %+v", v)
	}
	// one busy sample is no saturation
	g := newFx(t)
	g.baseline()
	g.series("host", "nic.util_pct", "%", eno1, 300, 10, 99)
	if v := verdict(g.eval(600), "R13"); v.Fired() {
		t.Errorf("R13 on one sample %+v", v)
	}
}
