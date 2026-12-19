# ClickHouse runbook

The stats and rating-history database (`docs/stats_redesign_plan.md`). Built
2026-12-16 (UTC).

## What's there

| | |
|---|---|
| Instance | `clickhouse-prod`, `i-08da03db196c3d09a`, t4g.medium (2 vCPU, 4 GiB), us-east-2a, Amazon Linux 2023 arm64 |
| Address | 10.0.0.228, `clickhouse.woogles.io` (A, TTL 60, public zone, change `C08511202U0NCZ7GMQ857`); ssh alias `woogles-clickhouse` |
| CPU credits | standard: if credits run out it slows to its 20% baseline rather than billing extra |
| Termination protection | on |
| Auto-recovery | default (AWS restarts it on failed hardware) |
| Root disk | 20 GB gp3, deleted with the instance |
| Data disk | `vol-0bc6daf75a2dd9850`, 50 GB gp3, at `/var/lib/clickhouse` (XFS, mounted by UUID with `nofail`); **kept** if the instance is terminated; tag `Snapshot=clickhouse-data` |
| Snapshots | DLM policy `policy-06744e04cdcf0b7ed`: the data disk daily at 09:00 UTC, keep 14 (role `AWSDataLifecycleManagerDefaultRole`) |
| Security group | `clickhouse`, `sg-0ba49fa8414dd3a75`: 9000 (native) and 8123 (HTTP) from `liwords-fargate-tasks` and the tunnel (10.19.88.0/24); 22 from the tunnel. Nothing else. |
| ClickHouse | 26.8.66.20 LTS from `packages.clickhouse.com/rpm/lts`, held with `dnf versionlock`; `clickhouse-server` enabled at boot (checked by rebooting) |
| Database | `woogles`; tables from `pkg/stores/clickhouse/migrations/`, applied by the API (live since 2026-12-19) |
| Clock | UTC |

The instance has a public address only so it can reach package
repositories; the security group allows nothing from outside the VPC.

### Config

`/etc/clickhouse-server/config.d/woogles.xml`:
- listens on 0.0.0.0, native and HTTP only (the MySQL, Postgres and
  interserver ports are off);
- memory: at most 75% of RAM (about 2.6 GB), 256 MB mark cache, no
  uncompressed cache;
- 4 background merge threads, so the merge tree's free-entry thresholds are
  set to 2 (the server refuses to start if they're above the pool size);
- at most 20 concurrent queries;
- server logs at `warning`, five files of 100 MB;
- system tables expire: `query_log` and `error_log` 30 days, `part_log` and
  `metric_log` 14, the rest 7;
- `text_log` keeps warnings and worse, and `trace_log` (the sampling
  profiler) is off (2026-12-19). Before, the two wrote about 94 MB a day
  between them on an idle server. Turn the profiler back on, by removing its
  `remove="1"` line, when chasing a slow query.

`/etc/clickhouse-server/users.d/default.xml`: the `default` user, which has
no password, accepts connections from the box only. Use it for administration:
`ssh woogles-clickhouse`, then `clickhouse-client`.

### API users

`scripts/clickhouse/create-users.sh` makes them. Passwords are in SSM under
`/liwords/prod/secrets/clickhouse-{writer,reader}-password`; only their hashes
are on the box (`users.d/woogles.xml`). Rerunning it reuses the stored
passwords.

| User | Can | Settings |
|---|---|---|
| `liwords_writer` | SELECT, INSERT, CREATE TABLE, ALTER, DROP TABLE, TRUNCATE, OPTIMIZE on `woogles.*` | async inserts, waiting for each to be written; 1.5 GB per query |
| `liwords_reader` | SELECT on `woogles.*` | read-only; 2 s and 800 MB per query; at most 100k rows |

Both are accepted from 10.0.0.0/16 and the tunnel.

## Checking on it

How far the stats export has got, and the rows behind it:

```bash
ssh woogles-clickhouse 'clickhouse-client -q "SELECT name, watermark, updated_at FROM woogles.export_state FINAL"'
ssh woogles-clickhouse 'clickhouse-client -q "SELECT count() FROM woogles.player_games"'
```

The API logs `stats-exported` and `ratings-exported` for each run that moved
something; a failing run is a `job.run` trace with `job.outcome` other than
`done`.

```bash
ssh woogles-clickhouse 'systemctl is-active clickhouse-server; df -h /var/lib/clickhouse'
curl -s http://clickhouse.woogles.io:8123/ping        # "Ok." (over the tunnel)
ssh woogles-clickhouse 'clickhouse-client -q "SELECT event_time, query_duration_ms, exception FROM system.query_log WHERE exception != '"''"' ORDER BY event_time DESC LIMIT 10"'
```

Grow it when:
- memory errors appear in `system.query_log`: t4g.large;
- `CPUCreditBalance` in CloudWatch trends to 0: m7g.large.

Either is stop, change type, start; the data disk stays.

Grow the data disk online: `aws ec2 modify-volume --volume-id vol-0bc6daf75a2dd9850 --size <GB>`,
then `sudo xfs_growfs /var/lib/clickhouse`.

## Restoring

The stats tables can be rebuilt from game histories. Rating history v1 can't
once quickdata's ratings are dropped, so it is also exported to S3 once (see
the plan).

From a snapshot: create a volume from it in us-east-2a, stop ClickHouse,
detach the old data volume, attach the new one as `/dev/sdf`, and start. The
fstab entry is by UUID, which a snapshot keeps.

## Upgrades

Take a snapshot (`aws ec2 create-snapshot --volume-id vol-0bc6daf75a2dd9850`),
then on the box:

```bash
sudo dnf versionlock delete 'clickhouse-*'
sudo nice -n 19 ionice -c3 dnf install -y clickhouse-server-<V> clickhouse-client-<V> clickhouse-common-static-<V>
sudo dnf versionlock add 'clickhouse-*'
sudo systemctl restart clickhouse-server
```

The exporter's next run catches up from its watermark, so a restart loses
nothing.

## Not done yet

- **CloudWatch:** the agent for memory and disk, an alarm at 80% disk, and
  one on `CPUCreditBalance`.

The API users were made 2026-12-16 with `scripts/clickhouse/create-users.sh`.
The API's task definition (`aws/cfn/fargate/liwords-api.yaml`) has
`CLICKHOUSE_ADDR=clickhouse.woogles.io:9000` and both passwords from SSM; it
applies the migrations when it starts, and logs `clickhouse-migrated` or
`clickhouse-migrate-failed`.
