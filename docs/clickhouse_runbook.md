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

What the finished-games job has waiting (Postgres), and the rows it wrote:

```bash
bin/proddb -c "SELECT count(*), min(queued_at), max(attempts) FROM finished_games"
bin/proddb -c "SELECT game_uuid, attempts, last_error FROM finished_games WHERE attempts > 0 LIMIT 20"
ssh woogles-clickhouse 'clickhouse-client -q "SELECT count() FROM woogles.player_games"'
```

The API logs `finished-games-run` (with counts) and `ratings-exported` for
each run that did something, and `finished-game-step-failed` for a step that
failed. A failing run is a `job.run` trace with `job.outcome` other than
`done`.

Grow it when:
- memory errors appear in `system.query_log`: t4g.large;
- `CPUCreditBalance` in CloudWatch trends to 0: m7g.large.

Either is stop, change type, start; the data disk stays.

Grow the data disk online: `aws ec2 modify-volume --volume-id vol-0bc6daf75a2dd9850 --size <GB>`,
then `sudo xfs_growfs /var/lib/clickhouse`.

## Querying from the API (rules for StatsService)

The box has 3.8 GB of RAM and the server stops at 2.68 GB
(`max_server_memory_usage_to_ram_ratio` 0.75). There is no per-query limit, so
one bad query can take all of it, and the live export's inserts with it. These
queries ran out of memory during the backfill checks; the service must never
send their like:

- a window or `GROUP BY` over a high-cardinality key across all users
  (`count() OVER (PARTITION BY game_uuid)` on all of `player_games`);
- an anti-join between two sets of millions of string ids (hash them:
  `cityHash64(game_uuid)`);
- `turns FINAL WHERE game_uuid IN (...)` with no `user_id`: it merges all 300M
  rows.

The rules:

1. **Every request filters on `user_id`.** `player_games`, `turns` and
   `rating_history` are all sorted by `user_id` first, so one player's rows are
   one range. Measured 2026-12-21 for profile queries: 10-500 ms, even for a
   bot with 1.7M games.
2. **Never look anything up by `game_uuid` alone.** Pass the player (and
   `ended_at`, which Postgres has) or add a projection or skip index keyed by
   `game_uuid` first.
3. **`FINAL` only with a `user_id` filter.** It keeps a row rewritten but not
   yet merged from counting twice, at 3-4x the cost; on a whole table it merges
   everything.
4. **Anything across all players is precomputed** (leaderboards, records,
   site-wide rarest bingos): materialized views updated as games arrive, not a
   query per request.
5. **The API's user has hard limits:** a settings profile on `liwords_reader`
   with `max_memory_usage` (~500 MB), `max_execution_time` (~10 s) and
   `readonly`. A bad query fails fast instead of starving the box.

## The backfill

`cmd/backfill-stats` writes the stats of every game that finished before the
finished-games outbox, from the `history` column, and the v1 rating history
from quickdata. Run it after the outbox is deployed, outside the database
backup's window (18:00-22:00 UTC), while `history` still exists:

1. Resize the box for the run: stop it, change it to a t4g.large, start it.
2. Measure, writing nothing: `scripts/fargate/run-backfill-stats.sh -every 100 -dry-run`.
   Its last log line, `backfill-finished`, gives the counts and the time a
   1% sample took; times 100 is the full run.
3. A 1% sample, written: `scripts/fargate/run-backfill-stats.sh -every 100`.
   Check bytes per row on the box:
   `SELECT table, sum(rows), formatReadableSize(sum(bytes_on_disk)) FROM system.parts WHERE active AND database = 'woogles' GROUP BY table`.
4. Everything: `scripts/fargate/run-backfill-stats.sh`. It logs
   `backfill-progress` every 30 s with `through` (the games.id done up to)
   and an ETA. If it stops, run it again with `-from-id <through>`. Games it
   couldn't read are logged as `backfill-game-failed` and skipped.
5. Check it, per year: rated finished games in Postgres against
   `SELECT toYear(ended_at), uniqExact(game_uuid) FROM player_games GROUP BY 1`,
   and v1 rows against games with quickdata ratings ended before 2026-11-30.
6. Resize the box back to a t4g.medium.

`-mode stats` or `-mode ratings-v1` runs just one part. The task runs from a
revision of `liwords-backfill-stats`, a copy of the API's task definition with
2 vCPU and 4 GB (`CPU` and `MEMORY` change them).

## Restoring

The stats tables can be rebuilt from game histories. Rating history v1 can't:
ClickHouse holds the only correct copy (see "Data repairs" below), so it was
exported to S3 once, on 2026-12-21, after the repairs:

- `s3://woogles-gamehistories/exports/rating_history_v1/rating_history_v1_20261221.parquet`
  (a bucket with no expiry; `woogles-backups` deletes everything after 7 days)
- 525,232,888 bytes, zstd Parquet, every column of `rating_history`
- 20,683,836 rows, 10,341,918 games, `system_version = 1`, ts 2020-11-01 to 2026-11-30
- SHA-256 `fdea13a74565b3537f0f555f7ac2dd529e54ac6fef1cf5d2c6290e96686511c1`
  (also in the object's metadata, with the row count)

To load it back, download it to the box and:

```bash
clickhouse-client -q "INSERT INTO woogles.rating_history FORMAT Parquet" < rating_history_v1_20261221.parquet
```

Rows written again replace themselves, so loading it over existing rows is safe.

From a snapshot: create a volume from it in us-east-2a, stop ClickHouse,
detach the old data volume, attach the new one as `/dev/sdf`, and start. The
fstab entry is by UUID, which a snapshot keeps.

## Data repairs (2026-12-21)

The backfill copied three faults from Postgres; ClickHouse was repaired. The
changed rows were backed up in `woogles.*_20261221` tables, dropped the same
day once the repair was checked:

- **v1 ratings reversed in about one game in eight** (2020-10-31 to
  2026-10-23): `Rate` built its player order by ranging over a Go map, and
  wrote quickdata's `OriginalRatings`/`NewRatings` in that order while
  quickdata's players were in the history's (fixed by `9716a6eb6`). Each
  player's ratings must chain from game to game; votes from those chains, and
  "same"/"opposite" relations from rematch series, decided 1,264,093 games
  reversed. Chained links went from 75-79% to 99.6-99.9% a year. 28,801 games
  (0.28%) couldn't be decided and are as quickdata recorded them. Profiles'
  ratings were never wrong, nor was the v2 rerate (it doesn't read those
  arrays). Quickdata itself is still wrong.
- **Ids 1-4344**: a migration set `updated_at` to 2020-10-07 05:28 for every
  game. Re-dated to the last move (three no-move timeouts: created + 11 min).
- **Ids 9,451,874-9,736,636 (2025-09-12 to 2025-10-16)**: `updated_at` was the
  creation time (`97b1cf5e3`, fixed by `2e40c415c`). Re-dated to the last move,
  or for a realtime game lost on time, the last move plus the loser's clock
  left plus their overtime.

`cmd/fix-ended-at` copies those end times into Postgres's `games.updated_at`
and `game_players.updated_at`, so the databases agree.

## Upgrades

Take a snapshot (`aws ec2 create-snapshot --volume-id vol-0bc6daf75a2dd9850`),
then on the box:

```bash
sudo dnf versionlock delete 'clickhouse-*'
sudo nice -n 19 ionice -c3 dnf install -y clickhouse-server-<V> clickhouse-client-<V> clickhouse-common-static-<V>
sudo dnf versionlock add 'clickhouse-*'
sudo systemctl restart clickhouse-server
```

Finished games wait in the `finished_games` outbox while ClickHouse is down,
so a restart loses nothing.

## Not done yet

- **CloudWatch:** the agent for memory and disk, an alarm at 80% disk, and
  one on `CPUCreditBalance`.

The API users were made 2026-12-16 with `scripts/clickhouse/create-users.sh`.
The API's task definition (`aws/cfn/fargate/liwords-api.yaml`) has
`CLICKHOUSE_ADDR=clickhouse.woogles.io:9000` and both passwords from SSM; it
applies the migrations when it starts, and logs `clickhouse-migrated` or
`clickhouse-migrate-failed`.
