# fbmon

fbmon finds out why a Firebird application hangs. It is one Docker container with a web UI. It
watches the host, the disks, ZFS, the network and Firebird around the clock, catches a hang
when it happens, records extra detail around it, and writes a report that names the bottleneck
with its evidence.

It was built to debug PTS (Optopol) freezes on Firebird 5 in Docker on TrueNAS SCALE, where a
commit waited 28 s for an SMR disk's fsync. fbmon does the correlation that found that by hand:
the network shows a request with no answer, Firebird shows no running statement and no lock
wait, and the disk shows a slow flush.

It can also watch a home or small office network and say where it breaks (this machine's cable,
the router, the ISP line, DNS) when the people there can only say "no internet" (ADR 007).

fbmon is a LAN debug tool: it has **no login**. Run it only on a trusted network.

## What you get

- **Timeline**: charts of server response time, probe commit, fsync, disk latency, I/O pressure,
  transactions, locks and network, with marks and incidents drawn on them.
- **Incidents**: opened automatically when a threshold is crossed or someone sets a "hang"
  mark. fbmon takes extra snapshots then (all MON$ tables, the lock table, TCP state).
- **Reports**: HTML for people and a ZIP for AI analysis. The rule engine ranks the likely
  causes (slow disk flush, lock wait, long transaction, network, ZFS scrub, ...). No SQL text,
  values or plans are stored in a report.
- **Marks**: a bookmark on the users' PCs sets a mark with one click when the program freezes.
- **Runs**: named test sessions with a detailed profile that you can keep and compare.
- **Settings**: thresholds, retention, Firebird and Docker tests, database size and compacting.

fbmon never writes to the monitored database: it only reads the `MON$` and `RDB$` tables in
read-only transactions (SPEC §10). It writes only to its own probe database and probe file.

## Install on TrueNAS SCALE

These are the steps used on TrueNAS SCALE 25.10.8. You need SSH as root on the NAS and a
Linux machine with Docker and git to build the image.

1. **Build the image** on the build machine:

   ```bash
   git clone https://github.com/SzaZo-Halycomp/disk-perf-dbg.git && cd disk-perf-dbg
   git checkout v1.0.0          # or the newest tag
   make image                   # fbmon:latest and fbmon:v1.0.0
   ```

2. **Copy it to the NAS.** It takes a few seconds:

   ```bash
   docker save fbmon:latest fbmon:v1.0.0 | gzip | ssh root@<nas> docker load
   ```

3. **Make a dataset** `<pool>/fbmon` with the folders `config`, `data` and `probe`. Put the
   probe folder on the **same dataset as the Firebird database**, because fsync-probe has to
   measure the disk that Firebird writes to. On TrueNAS the Firebird app's data is under
   `/mnt/.ix-apps/app_mounts/<app>/data`, and that path is mounted as `/probe`.

4. **Write the config.** Copy `deploy/examples/truenas-full.fbmon.yaml` to
   `/mnt/<pool>/fbmon/config/fbmon.yaml` and set the `firebird` section: the container name,
   the database path and the user. Every key and its default is in
   `deploy/fbmon.example.yaml`.

5. **Keep the secrets out of the app YAML.** Write them to a root-only file and pass it with
   `env_file:`:

   ```bash
   install -m 600 /dev/null /mnt/<pool>/fbmon/config/fbmon.env
   echo 'FB_PASSWORD=...' >> /mnt/<pool>/fbmon/config/fbmon.env
   ```

   For the optional truenas-jobs module (scrubs, resilvers, replication), make an API key just
   for fbmon in the TrueNAS UI (API Keys) and add `TRUENAS_API_KEY=...` to the same file.

6. **Install the app**: Apps → Discover → Custom App → **Install via YAML**, with
   `deploy/examples/truenas-full.yml` after you replace `<pool>` and the probe path. Remove
   the `FB_PASSWORD` and `TRUENAS_API_KEY` lines and add
   `env_file: [/mnt/<pool>/fbmon/config/fbmon.env]`. From the shell,
   `midclt call -j app.create` with `custom_app: true` and `custom_compose_config_string`
   does the same.

7. **Open** `http://<nas>:8080/`. The **Modules** page shows each module, and when a module is
   unavailable it says why (a missing mount or capability). Go to **Settings** and press
   **Test connection** and **Test Docker**.

8. **Give the users a mark link.** Make a bookmark on each PC that runs the application:
   `http://<nas>:8080/mark?note=hang&auto=1`. When the program freezes, one click sets a mark
   with that PC's address, and the keyword `hang` opens an incident.

SPEC §11.0 lists each permission in the compose file, what needs it and what is lost without
it. The other setups are in `deploy/examples/` and SPEC §11:

| File | For |
| --- | --- |
| `truenas-full.yml` | TrueNAS SCALE with the Firebird app and ZFS (all modules) |
| `linux-firebird.yml` | A Linux host with Firebird in Docker, no ZFS |
| `linux-system-only.yml` | A Linux host without Firebird: system bottlenecks only |
| `minimal.yml` | No host network and no Docker socket (fewer modules) |
| `network-watch.yml` | Network watch on a small box, for example a Raspberry Pi |

For a Raspberry Pi (64-bit OS), build with `make image PLATFORM=linux/arm64`, or run
`make image` on the Pi itself (SPEC §11.6).

## Upgrade

```bash
git fetch --tags && git checkout v1.x.y && make image
docker save fbmon:v1.x.y | gzip | ssh root@<nas> docker load
```

Then point the app at the new tag. In the app YAML, set `image: fbmon:v1.x.y` (Apps → fbmon →
Edit), or from the shell, with the YAML kept in `/mnt/<pool>/fbmon/fbmon-app.yml`:

```bash
ssh root@<nas>
sed -i 's|image: fbmon:.*|image: fbmon:v1.x.y|' /mnt/<pool>/fbmon/fbmon-app.yml
midclt call -j app.update fbmon "$(python3 -c 'import json; print(json.dumps(
  {"custom_compose_config_string": open("/mnt/<pool>/fbmon/fbmon-app.yml").read()}))')"
```

`app.redeploy` alone does not change the version when the app names a version tag. It only
works if the app uses `fbmon:latest` and you loaded a new `fbmon:latest`.

Keep the previous `fbmon:vX.Y.Z` image on the NAS. To go back, set `image:` to it again and
update the app the same way. The database migrates itself forward. The footer and
`/api/health` show the running version.

## Using it during a hang

1. Ask the users to click their mark link when it freezes, or set a mark yourself with the
   **Mark** button.
2. For a planned test, press **Start run**. The detailed profile samples faster until you stop
   it.
3. Open the incident (top bar or **Incidents**). Its detail page shows everything from 2 minutes
   before to 2 minutes after, and the rule engine's verdict.
4. **Generate report** gives the HTML and the ZIP. Turn on "anonymize clients" before you send
   it outside.

## Data and resources

- Everything is in one SQLite file, `/data/fbmon.db`. Raw samples are kept for 14 days and
  1-minute rollups for 365 days. Runs marked keep stay forever, and the raw samples around
  incidents stay as long as the rollups. Incidents, marks, runs and reports are never
  deleted. The cleanup runs every night at 03:00. Change the days on the Settings page.
- A database made before 1.0 does not shrink by itself. Press **Compact database** once on
  the Settings page. It pauses collection and the UI until it ends: about 40 s for 1.2 GB.
- The target for the light profile is < 50 MB RAM and < 2 % of one CPU core. On the NAS,
  fbmon used 21 MB and 0.02 % CPU with the host, disks, cgroup, zfs, smart, fsync-probe and
  truenas-jobs modules. In a 24 h soak on the NAS, RSS went from 22.5 MB to
  23.8 MB (peak 24.3 MB), and open files stayed at 12.

## Development

You need Go 1.27 and `CGO_ENABLED=0`. Without a local Go, `make` runs Go in Docker.

```bash
make test        # unit tests
make lint        # go vet + staticcheck
make dev-up      # dev stack: firebird:5 + fbmon + load generator
make test-up     # this image on the host, port 18080, all modules
make scenario S=slowdisk   # fault injection, then checks the report's top verdict
```

Where to look next:

- `docs/SPEC.md`: the specification, the source of truth.
- `docs/CLAUDE.md`: the code layout, the milestones and how they were accepted.
- `docs/INDEX.md`: every document.
- `docs/decisions/`: the ADRs.
- `AGENTS.md`: the team rules.

Changes are in `CHANGELOG.md`. Versions and releases follow ADR 008.
