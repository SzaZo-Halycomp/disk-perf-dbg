# 005: Disks by stable ID, chosen on a Disks page

- **Status:** Accepted
- **Date:** 2026-12-13
- **Author:** szazo

## Context

fbmon named disks by their kernel name (sda, sdb …) and the container got one
`devices:` entry per disk. On k3s-1 a disk was unplugged and another missed the boot:
Docker refused to start the container (`no such file or directory` for `/dev/sdc`),
and after a reboot the remaining disks moved up a letter. Charts, SMART history and
the load-cycle rate then mixed up disks. The user wants fbmon to follow disks by
identity and to save which ones to watch.

## Decision

- A disk's ID is its preferred `/dev/disk/by-id` name: `ata-<model>_<serial>` and
  `nvme-<model>_<serial>` first, then `scsi-`, `wwn-` (some SSDs report a generic
  WWN), `usb-` (the bridge's serial), `nvme-eui.`. Without udev links: sysfs serial
  or wwid, else `dev-<sdX>` (not stable).
- `disks.watch` in `fbmon.yaml` lists `{id, name}`. The first start saves every disk
  found with a default name (model + last 4 serial characters). Later disks show on
  the Disks page as "not watched" until ticked; a watched disk that is gone shows as
  "missing" and is not an error.
- The disks and smart modules read only watched disks; their metrics are labelled
  `disk=<name>`, and a disk's counters and SMART rate follow its ID across sdX
  changes. `disk_info`, `smart_snapshot` and `zfs_vdev` store the ID and name.
- The container mounts the host's `/dev` read-only at `/host/dev` and gets the device
  cgroup rule `b *:* r` (read any block device), with SYS_RAWIO for smartctl. No
  per-disk `devices:` entries, so a missing disk cannot stop the container. smartctl
  gets `-d sat|scsi|nvme`, as it guesses the type only from `/dev/sdX` paths.
- Full IDs contain serial numbers: they stay in the local store and config and are
  dropped from report exports (`disk_id` column).

## Consequences

- Read access covers every block device, as the per-disk `:r` list did for the disks
  listed. Writes stay impossible (no `w` in the rule, `/dev` mounted read-only).
- Old data keeps `dev=` labels; reports and rules read `disk`, else `dev`.
- A disk swapped for a new one (new serial) is a new disk: tick it on the Disks page.
