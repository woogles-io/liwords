# Game stats redesign: audit, ClickHouse, new stats surfaces

Status: plan (2026-11-24), updated 2026-12-19. Done: step 0 (#2380, #2381:
`liststats` is gone), the ClickHouse box (`docs/clickhouse_runbook.md`),
step 1 (schema and client, #2467, live 2026-12-19), step 2
(`pkg/gamestats`, #2482), step 3 (the exports and the ratings outbox, #2483),
step 5 (`StatsService`) and the profile page of step 6.
Tracks issue #2172 and the stats
nodes of `docs/mikado/remove-game-caches.dot` (`StatsAudit`,
`ClickHouseServer`, `StatsWriterToClickhouse`, `StatsBackfill`,
`StatsReadersOnClickhouse`). Rating history lives in this plan's
`rating_history` table, with one set of rows per rating system. The rating
rules and the replay that produces a new system's rows are in
`docs/ratings_plan.md`.

**Ownership:** the ratings work owns `docs/ratings_plan.md`, the rerate tool,
`pkg/glicko` and the rating code at game end (`pkg/gameplay/rate.go`). This
plan doesn't change any of them. It only reads the ratings they produce, and
gives the rerate tool a table to write into.

## Summary

- **Stats take about 30 GB of the ~100 GB database**, and most of that is never
  read:
  - `games.stats` is about 18 GB.
  - `liststats` is 12 GB, and nothing reads it.
  - `profiles.stats` is 0.4 GB, but it is rewritten on every rated game.
- **The profile shows 9 numbers.** The code computes about 26 stats per player
  and 11 "notable" stats per game.
- **Several stats are wrong**: see the audit below.
- **Don't migrate the stored stats; recompute them.** Three ClickHouse
  tables answer every question below:
  - one row per player per game;
  - one row per turn;
  - rating history, one row per rated game per player per rating system.
  The rows are recomputed from game histories, and the live writer and the
  backfill run the same code.
- **The ClickHouse box** (built 2026-12-16, `docs/clickhouse_runbook.md`): a
  t4g.medium (2 vCPU, 4 GiB) with a 50 GB gp3 data volume, about $35 a month.
  Query traffic is tiny. Resize it to a t4g.large for the backfill only, then
  back.
- **Ratings** reach ClickHouse through an outbox written in the same
  transaction as the new rating (decided 2026-12-15). Postgres keeps only each
  player's current rating.
- **Done:** `liststats` is no longer written and is dropped (#2380, #2381).

## What exists today (measured 2026-11-24)

### Where stats are written

`performEndgameDuties` (`pkg/gameplay/end.go`) calls `ComputeGameStats` with
both users locked. It does three things:

1. **`stats.AddGame`** (`pkg/stats/stats.go`) walks the history and fills an
   `entity.Stats`:
   - `d1`/`d2`: a map of 26 stat items per player;
   - `n`: 11 notable items for the game.
   Every "list" stat also does its own `INSERT INTO liststats`, outside any
   transaction (`AddListItem`). There were 9,969 of those inserts in the
   6 hours Jaeger kept.
2. **The game row:** the `entity.Stats` is saved as `games.stats`, JSON averaging
   4.3 KB (1.3 KB after TOAST compression), mostly zeros.
3. **The profile:** if the game is rated and not triple-challenge, the code
   reads `profiles.stats->'Data'->variant` for both players, merges this
   game's stats in Go (`AddStats`) and writes the result back with
   `jsonb_set`.
   - That is two reads and four updates per game. In 6 hours: 2,416 updates
     of `profiles`, p90 12.6 ms.
   - Issue #2074: this read-modify-write can lose updates.

### Sizes

| Where | Size | Rows | Read by |
|---|---|---|---|
| `games.stats` (jsonb) | ~18 GB (1% sample: 1,330 B/row × 13.5M) | 13.5M games | league standings (5 fields); `GetGameWithTurns` loads it with every game |
| `liststats` | 12 GB (9.7 heap + 2.8 index) | 77.3M | **nothing** (`Finalize` has no callers; `idx_scan` = 1 since the stats were reset) |
| `profiles.stats` (jsonb) | 373 MB, avg 1.6 KB, max 73 KB | 244k | `ProfileService.GetProfile`/`GetStats`, sent as one JSON string |

`liststats` by type:

| stat_type | Stat | Rows |
|---|---|---|
| 2 | Bingos (word, score) | 29.5M |
| 20 | Ratings (rating after each rated game, variant) | 26.8M |
| 5, 3 | Challenges Won, Challenged Phonies | 4.3M each |
| 27, 4 | Valid Plays That Were Challenged, Challenges Lost | 3.2M each |
| 26 | Unchallenged Phonies | 1.8M |
| 30, 33, 36, 23, 17, 32, 1, 37, 34, 35, 0, 16 | Notables and triple-triples | ~3.5M together |
| 18, 6 | Mistakes, Comments | **0** |

### What users see

`liwords-ui/src/profile/profile.tsx`:

- **A card per rating key**, lifetime: games, average game, average play, high
  game, best play, bingos.
- **One aggregate row** over all variants: games, wins, points, bingos, phonies
  (challenged + unchallenged), challenges won.

That is 9 of 26 player stats. The opponent half (`d2`) and the notables are
also stored in every profile, and nothing reads them.

### Traffic

From Jaeger, 2026-11-24 00:00–06:00 UTC:

- `GetProfile`: 705 calls, at most 250 in an hour (0.07/s).
- `GetRecentGames`: 1,188.
- `GetBroadcastGameStats`: 232.
- Games: about 300k a month, about 10k a day, ~27 turns each.

### Other stats implementations

- **Leagues:** `league_standings` keeps counters (score, bingos, turns, high
  turn, high game, tiles, blanks, timeouts, mistake index).
  - After each game: `UpdateGameStandingsWithGame` reads them from the
    in-memory `g.Stats`.
  - The admin "recalculate extended stats" RPC rebuilds them from
    `games.stats` (`GetDivisionGamesWithStats`).
- **Broadcasts:** `pkg/broadcasts/stats.go` computes a per-game summary from
  annotated `GameDocument`s: bingos, best play and word, move count,
  walk-off bingo.
- **Tournaments:** none.

## Audit of the current stats

### Wrong

- **"Games with no Bingos"** never counts. `addNoBingos` sets
  `atLeastOneBingo` on any event by the player; it never checks `IsBingo`.
  In a 0.1% sample it recorded 82 games, against 5,141 that actually had no
  bingo.
- **"Time Taken"** adds `initial_time - millis_remaining` for every one of the
  player's events, so it counts cumulative time again and again. In the sample
  it exceeds the game's maximum possible clock (initial plus overtime) in
  about half of games: 659 of 1,440 20-minute games.
- **"Mistakes" and "Comments"** read `#knowledge`-style hashtags from turn
  notes, which live games don't have. Both are 0 in every sampled game. Computer
  analysis (mistake index) replaced the idea.
- **English-only assumptions**, marked `XXX` in the code:
  - tiles-played subitems are A–Z;
  - the power-tile and "every E" notables look for `J Q X Z S` and `E`;
  - several counts treat a lowercase rune as a blank.
  These are wrong for multi-character tiles (Catalan, Spanish) and for
  non-English distributions.
- **`addTilesStuckWith`** exists but isn't registered.
- **`Turns`** counts the turn lost to an unsuccessful challenge, which pulls
  down "average play" a little.

### Never read

- every `liststats` row;
- the opponent half of each stats object (`d2`) in the profile;
- the 11 notables;
- the Games subitems (per challenge rule and rating mode);
- per-letter tile counts;
- vertical openings, firsts, turns with blank, triple-triples, exchanges, low
  game.

### Stats catalog

Every stat is a query over `player_games` and `turns` for whatever filter is
chosen: last N games, a period, lexicon, time control, one opponent, humans
only. Nothing is a stored aggregate. "With game link" means the query also
returns the game's id, so the page can link to it.

**New** marks a stat the old module didn't have. The new stats chosen on
2026-11-24 are marked **New (chosen)**; the rest of the new ones were already
part of this plan.

#### Results

| Stat | Computed from |
|---|---|
| Games, wins, losses, draws, win % | `result` |
| Win % going first vs. second (New) | `went_first` |
| Win % against humans vs. bots (New) | `opponent_is_bot` |
| **Close games** (New (chosen)): record in games decided by 10 points or less | `score`, `opp_score` |
| Longest and current win streak (New) | `result`, in `ended_at` order |
| Losses on time, resignations (New) | `end_reason` |

#### Comebacks and leads

`max_lead` and `max_deficit` are the largest gap either way after any event
of the game, from each event's `Cumulative` score.

| Stat | Computed from |
|---|---|
| **Biggest comeback** (New (chosen)): the largest deficit turned into a win, with game link | `max_deficit` where won |
| Comebacks (New): wins after trailing by 100 or more | `max_deficit >= 100` where won |
| **Blown leads** (New (chosen)): losses after leading by 100 or more, with game links | `max_lead >= 100` where lost |

#### Scoring

| Stat | Computed from |
|---|---|
| Average score, average against, average spread (New: against, spread) | `score`, `opp_score` |
| High game, low game, with game links | `score`, leaving out gibberish games (below) |
| Points per turn, counting only plays (New) | `turns` where `kind = 'play'` |
| High turn, with its word and game link | `turns` |
| **Best non-bingo play** (New (chosen)): the highest-scoring play that wasn't a bingo | `turns` where `kind = 'play'` and not `is_bingo` |
| **Share of points from bingos** (New (chosen)) | sum of bingo scores ÷ sum of play scores |
| Triple-triples | `turns`, computed in `pkg/gamestats` |

**Phonies don't make records.** A play with an invalid word never counts as
a high turn, best non-bingo play, rarest bingo, most-played word or word you
know; it counts only in the phony stats. Real players bluff, so that rule is
per play. A game can also be gibberish from start to finish (two players
goofing off on a challenge rule other than VOID, say 700 points of
ASDFDSA), which would still inflate high game and average score. So
`player_games.phony_points` holds the points each player scored with phonies
left on the board, and score stats leave out games where it is a large share
of the score (a quarter, to start). The cutoff is in the query, not the rows,
so it can change without recomputing; the result and the rating still count.
Games in a lexicon whose word list is gone have `phony = NULL`, and nothing
can be left out of them.

**Other ways to game the stats**, filtered at query time:

- **Quick resigns.** Wins, streaks, upsets and best win skip games with too
  few moves to mean anything (`game_events`, both players' moves; under 6 to
  start), such as a second account resigning at once. Forfeits and
  adjudications with no moves drop out the same way; aborted and cancelled
  games aren't exported.
- **League penalties.** `score` and `opp_score` are the board's, `result` is
  the official one, and `result_adjusted` marks games where they disagree, so
  board stats (comebacks, close games) and results don't contradict each other.
- **Bots** play about half of all games: `is_bot` keeps them out of site-wide
  leaderboards, and `opponent_id` lets streaks and win counts split humans from
  bots or leave out the weakest bots.
- **Cheaters and second accounts:** a small table of excluded players, kept in
  sync from moderator actions, when it's wanted. It doesn't come from game
  histories, so it can be added any time.

Columns computed from game histories go in before the backfill: adding one
later means rerunning it, from S3 once the history column is dropped.

#### Bingos

| Stat | Computed from |
|---|---|
| Bingos, bingos per game, average bingo score (New: per game, average) | `turns.is_bingo` |
| **Bingo lengths** (New (chosen)): 7s, 8s, 9s and longer | `turns.word_len` |
| Most-played bingos (New) | `turns.word` |
| **Rarest bingo** (New (chosen)), per length, with game link | `turns.combinations` |

**Rarest bingo, in detail:**
- `combinations` is the number of ways to draw the bingo's alphagram from a
  full bag, blanks included. It's the Zyzzyva calculation that
  word_db_server already has (`LexiconInfo.Combinations` in
  `dbmaker/lexicon_info.go`).
- It depends only on the letter distribution, not the lexicon. So it works
  for every alphabet, digraph tiles included, and never changes when a lexicon
  is updated.
- **Compare within one length.** Raw combinations aren't comparable across
  lengths: a typical 8 has *more* combinations than a typical 7, because it
  has one more letter to multiply in. So show the rarest 7, the rarest 8 and
  so on, or divide by the number of possible racks of that length (C(100, 7),
  C(100, 8), from the distribution's size) to get a probability.
- The word is the main word, so a through-bingo's alphagram includes the
  board tile. That's the word's probability as players know it.
- **The code:** move `Combinations` into word-golib's `tilemapping`, so
  word_db_server and liwords share one copy, or copy its ~80 lines into
  `pkg/gamestats`.
- A probability *rank* ("#1,234 of the CSW24 eights") needs the lexicon's
  ranked list from word_db_server. That's possible later; it isn't needed for
  "rarest".

#### Words

| Stat | Computed from |
|---|---|
| **Words you know** (New (chosen)): distinct valid words played | `turns.words_formed` minus `phony_words` |
| New words: valid words played for the first time in the period (New (chosen)) | the first time each word appears |
| Most-played words (New) | `turns.words_formed` |

#### Opening turn

For the player who went first, their first turn (`turn_idx = 0`).

| Stat | Computed from |
|---|---|
| **Average opening score** (New (chosen)) | `turns.score` |
| **First-turn bingo rate** (New (chosen)) | `turns.is_bingo` |
| Vertical openings (kept) | `turns.vertical` |

#### Phonies and challenges

| Stat | Computed from |
|---|---|
| Phonies played, and per 100 plays (New: per 100) | `turns.phony` |
| Phonies that stuck vs. challenged off (New: the split) | `turns.phony`, `kind = 'phony_returned'` |
| Valid plays challenged | `turns.challenged` and not `phony` |
| Challenges made, won and lost; challenge accuracy (New: accuracy) | `challenges_made`, `challenges_won` |

#### Tiles and endgame

| Stat | Computed from |
|---|---|
| Tiles played, blanks played | `tiles_played`, `blanks_played` |
| Exchanges, passes | `exchanges`, `passes` |
| Went out (New): share of games ended by playing out where you went out | `went_out`, `end_reason` |
| Rack points gained and given (New) | `end_rack_points`, both rows of the game |

#### Time

Realtime games only; correspondence games are left out.

| Stat | Computed from |
|---|---|
| Time used, seconds per move (fixed: the old stat double-counted) | `time_used_ms`, `turns.ms_used` |
| **Time trouble** (New (chosen)): share of games that ended with under 30 s on your clock or in overtime | `clock_left_ms` |
| **Speedy player** (New (chosen)): share of moves made in under 5 s | `turns.ms_used < 5000` |
| Overtime (New): how often you went into it | `clock_left_ms < 0` |

#### Opponents

| Stat | Computed from |
|---|---|
| **Head-to-head against anyone** (New (chosen)): record, spread, average scores, the games | `opponent_id` |
| **Nemesis** (New (chosen)): worst record against one opponent, at least 10 games | grouped by `opponent_id` |
| **Favorite opponent** (New (chosen)): best record against one opponent, at least 10 games | grouped by `opponent_id` |
| **Upsets** (New (chosen)): wins against opponents rated 200 or more above you | both players' `rating_history.rating_before` |
| **Best win** (New (chosen)): the highest-rated opponent beaten, with game link | the opponent's `rating_before` where won |
| Average opponent rating (New) | the opponent's `rating_before` |

The ratings are the ones shown at the time of the game: `rating_history`
rows of the system live when the game ended, joined on the game (see "Rating
history").

#### Habits

| Stat | Computed from |
|---|---|
| **Tilt check** (New (chosen)): win % in the game right after a loss vs. right after a win, counting only games started within 15 minutes of the previous one's end | `started_at`, plus the previous row's `ended_at` and `result` |

#### Ratings and analysis

| Stat | Computed from |
|---|---|
| Rating over time, peak rating (New: peak) | the ratings history (see "Rating history") |
| Performance rating per period (New) | results and opponents' ratings |
| Mistake index over time (New) | `game_analysis` |

### Dropped

- Mistakes and Comments (always 0);
- Games with no Bingos (it is `bingos = 0`);
- Turns With Blank (derivable from `rack` if ever wanted);
- per-letter tile subitems;
- Games subitems (they are dimensions now);
- all 11 notables as stored data. Each is a one-line query over `turns`, so a
  "notable games" feed can come later if wanted.

## Target design

### Principles

1. **Store facts, compute aggregates at query time.** Rows are one fact each
   (a player's game, a turn, a rating change). "Last 100 games", "by month"
   or "against player X" are just `WHERE` clauses. Adding a stat is adding a
   column or a query, not a migration of stored JSON.
2. **One pure function from history to rows.**
   - A new package, `pkg/gamestats`: `Rows(history, request, meta) →
     (playerGames [2]Row, turns []TurnRow)`.
   - It works on machine letters (`tilemapping`), so every alphabet works.
   - It has no database access and no side effects. The live exporter,
     the backfill and the league update at game end all call it.
3. **Stats are derived data.** Everything in ClickHouse can be rebuilt from game
   histories in S3. Rebuilding takes ~13.5M GETs, about $5.40 in request
   charges. So losing the box is an inconvenience, not data loss.
4. **Nothing on the game-end hot path waits for ClickHouse.** If ClickHouse is
   down, games still end and profiles show slightly stale numbers.

### ClickHouse tables

The schema is `pkg/stores/clickhouse/migrations/0001_stats.sql`:

| Table | One row per | Sorted (and deduplicated) by |
|---|---|---|
| `player_games` | player per finished game | `user_id, ended_at, game_uuid` |
| `turns` | event of a finished game, belonging to the player who made it | `user_id, ended_at, game_uuid, turn_idx` |
| `rating_history` | rated game per player per rating system | `user_id, system_version, rating_key, game_uuid` |
| `rating_systems` | rating system, with the date it went live | `system_version` |
| `game_analysis` | player per analyzed game | `user_id, ended_at, game_uuid` |

All are `ReplacingMergeTree`: writing a row again replaces it, so the exporter
and the backfill can overlap. `player_games` and `turns` keep the row with the
highest `stats_version`, so bumping it recomputes. Version 2 (2026-12-21):
a play challenged off the board no longer counts toward `max_lead` and
`max_deficit`.

What changed from the 2026-11-24 draft:

- **`ended_at` is the game's last move** (its timers' `lu`), which nothing
  rewrites. It's in the sorting keys, so every export has to compute the same
  value; `games.updated_at` changes when a league penalty is applied.
- **`player_games` has no rating columns.** Ratings come from one place,
  `rating_history`, joined on the game.
- **`rating_history`'s key has no time in it.** A game's row can come from
  more than one source (the rerate tool and the outbox, for games after the
  switch), whose end times may differ by a second; the copies must replace
  each other. A graph sorts a player's rows by `ts`, which is cheap.
- **`turns.kind`** names every macondo event type, including challenge bonuses
  and the end-rack penalty.
- Counts are `UInt16` and times `Int64`, so long or correspondence games can't
  overflow them.
- Added for filtering: `phony_points`, `game_events`, `result_adjusted` and
  `is_bot` on `player_games`, and `tiles_in_bag` on `turns` (for endgame
  stats).
- `rating_systems` starts with v1 (live from 2020-08-15) and v2 (live from
  2026-11-30 03:27:22 UTC, the switch).

**Migrations** run when the API starts (`clickhouse.MigrateInBackground`),
retried every minute until they succeed; nothing waits for them. ClickHouse
has no transactions, so every statement must be safe to run twice, and
changes must be additive while a deploy rolls; `TestMigrationsCanRunTwice`
enforces the first.

**Estimated size** (check with the 1% backfill, step 4):

| Table | Rows | Size |
|---|---|---|
| `player_games` | 27M | 1–2 GB |
| `turns` | 360M | 5–9 GB |
| `rating_history` | ~26M per system | under 1 GB per system |

That is about 10 GB in all, growing about 3 GB a year.

**Queries this shape makes cheap.** Each one reads only the player's own rows,
which the primary key reaches directly:

- profile summary for any period or last N games;
- monthly time series;
- head-to-head over the last N games;
- rating graph.

The queries that cross players:

- **Tournament and division:** a bloom-filter skip index over 27M narrow rows.
- **Global questions** ("who played QUIXOTRY this year", "bingos per month",
  "most-played bingos in CSW24"): one month of turns is ~9M rows. That is well
  under a second on 2 vCPU.

### Getting rows in: the finished-games outbox, and the backfill

Decided 2026-12-19: an outbox decides what happens to a finished game --
whether it is archived to S3, its stats exported to ClickHouse, its turn rows
deleted. Built in `pkg/finishedgames`.

**`finished_games`**, a row per finished game, is written in the transaction
that ends it (`GameStore.Set`, with its `ongoing_games` row deleted). A league
penalty queues a game again (`PenalizePlayerSeasonGames`), to re-export it
with its new result.

**The `finished_games` job**, every minute, takes each due row through the
steps its game needs:

1. **Archive** to S3 (`HistoryArchiver.ArchiveAndCleanup`: built from the
   turn rows, checked, uploaded, key recorded). Not for a cancelled game.
   This replaces archiving in the background at game end and the hourly
   `archive_sweep`; a finished game is in S3 within about a minute.
2. **Export** its stats to ClickHouse, for a rated game (decided 2026-12-19;
   casual games aren't exported) when ClickHouse is configured, read from its
   turn rows (not S3, decided 2026-12-19). `result_adjusted` is set when the
   official scores (`game_players`) differ from the board's, which only a
   league penalty does. Only a game requeued after its turn rows went is read
   from the history bytea, with its players matched by UUID.
3. **Done:** its row and its turn rows are deleted in one statement -- only
   the row as it was read, so a penalty that queued it again meanwhile keeps
   it for the next run.

A step that fails leaves the row, with the error, for a retry after a minute
doubling to six hours. Each step is safe to repeat: an archived game isn't
archived again, and stats rows written again replace themselves.

**Open:** once the history bytea is gone, a game penalized after its turn rows
were deleted can't be recomputed; the export will then rewrite only its result
columns from its rows already in ClickHouse.

**`rating_export`** moves the oldest ratings outbox rows (5,000 a run) to
`rating_history`, then deletes them. Cut off between the two, it sends them
again next run, and they replace themselves.

**The backfill** is the same function over every older game, run as
`cmd/backfill-stats` (in the API image; `docs/clickhouse_runbook.md` has the
steps). It walks `games` by id in batches of 1,000, four at a time, and writes
`player_games`, `turns`, and the v1 `rating_history` rows from the ratings
quickdata kept for games rated before the v2 switch. Rows written again replace
themselves, so overlapping the outbox, or a rerun, is harmless:

- **Order:** the outbox goes on first, so no game finishing during the
  backfill is missed. This keeps the mikado graph's order.
- **Source:** read `history` in id batches from the database, not S3, while the
  bytea exists. Stay out of the daily `pg_dump` window.
- **Cost:** CPU is about 50 µs a game, and inserts run at about 1M rows/s, so
  reading ~20 GB of TOAST dominates. Expect hours, not days.
- **Lexicons:** the unchallenged-phony flag needs each lexicon's KWG. The
  sample saw 23 lexicons, including NWL18, CSW19, RD28 and OSPS49. Where a KWG
  is gone, write `phony = NULL` rather than guess.

**Rating history v1** is ClickHouse's, repaired, with a copy in S3
(`docs/clickhouse_runbook.md`, "Restoring" and "Data repairs"): quickdata's
v1 ratings are reversed in about one game in eight and must not be used.

**When a game ended** is `games.updated_at`, one source for every game, old
and new. The save that ends a native game sets it; after that no save moves
it (`UpdateGame` keeps it once `game_end_reason` is set), and a league
penalty leaves it. `player_games` and `turns` are sorted and partitioned by
it, so it must never change for a game: a re-export with another value adds
rows instead of replacing them. Not the timers' last update: that is the last
move, and a game lost on time ends a median of 13 minutes later.

**When the games table is slimmed** (dump/restore): add `ended_at`, filled
from `updated_at` in the copy, switch the export to it, and let `updated_at`
mean "last saved" again. Filling it in place now would rewrite the 19 GB heap
for nothing. A slimmed row is still written when a game ends, and the export
reads it: `uuid`, the player ids, `type`, `game_request`, `game_end_reason`,
`winner_idx`/`loser_idx`, `updated_at` (or `ended_at`), `history_s3_key`, and
the tournament/league ids. Moves come from the turn rows, kept until the job
has exported and archived the game; official scores from `game_players`.

### Rating history

**Status (2026-12-15):** v2 went live 2026-11-30 at 03:27:22 UTC. ClickHouse
owns rating history; there is no history table in Postgres
(`docs/ratings_plan.md`).

**New ratings reach ClickHouse through an outbox** (decided 2026-12-15):

- At game end, `UpdateRatings` (`pkg/stores/user`) already writes both new
  ratings in one transaction that locks both profiles. It also inserts one
  outbox row per player there: game, user, pool, system, rating before and
  after, RD, volatility, end time. A rating can't change without its row.
- The `rating_export` job reads the oldest rows, inserts them into
  `rating_history`, waits for ClickHouse to confirm, and deletes them. If the
  job dies in between, the rows are sent again and replace themselves.
- The outbox holds only rows not yet sent; Postgres keeps each player's
  current rating in `profiles` and nothing else.
- Quickdata's `OriginalRatings`/`NewRatings` stop being written once the
  outbox is live and v1 and v2 are loaded.

**A game's rating change** on its page is a ClickHouse lookup by both players
and the game, the sort key's prefix: a few milliseconds, at under one page
load a second. If ClickHouse is slow or down, the page shows no rating line.
A reload in the minute before the outbox is drained shows none either; that's
accepted.

Ratings are **derived data, not facts**. The games are the source of truth,
and a rating system is a function of them. `system_version` lets several
systems sit side by side in `rating_history`, so changing the rules adds
rows and never rewrites old ones.

- **v1, the old ratings.** Loaded once from the ratings stored with each game:
  `games.quickdata` `OriginalRatings`/`NewRatings` (rating before and after,
  by player position, for every rated game). Quickdata has no RD, so `rd` is
  NULL. v1 is the ratings players actually saw. It is archived read-only and
  never rewritten.
  - **When:** after v2 goes live, when the old system has stopped rating
    games. **Quickdata's ratings can't be dropped until this load is done**
    (ratings plan step 4 waits on it). If the rating graph ships before v2,
    the exporter can write v1 rows for newly finished games from their game
    records in the meantime; the final load then fills everything, and
    `ReplacingMergeTree` absorbs the overlap.
  - Quickdata is the only source. There is no S3 copy.
- **v2, the rerate.** The rerate tool belongs to the ratings work
  (`docs/ratings_plan.md`, step 3). It is deterministic, so v2 rows from
  before the switch are derived data:
  - the tool writes them straight into `rating_history` whenever ClickHouse
    is ready, and can regenerate them (drop the v2 partition and rerun) until
    the switch;
  - after the switch, new rated games get v2 rows from their game records,
    through the normal `stats_export` exporter, the same way v1 rows come from
    game records before it. The exporter tags each row with the system live
    at the game's end time.
- **Any later change is v3,** and so on: replay, load, check, then set
  `live_from`.
- **`rating_key`** is stored per row because a system decides its own pools.
  Today `entity.ToVariantKey` groups lexicons into families, and a later
  system might group them differently. The exact lexicon, variant and time
  control are kept too, so a new grouping can be computed from the rows.

**The profile rating graph:**

- defaults to the newest live system: the highest `system_version` whose
  `live_from` is set and in the past;
- has a toggle that overlays the previous system's line;
- marks the date the shown system went live (`live_from`);
- peak rating, rating change over a period, average opponent rating and the
  other rating stats follow whichever system is shown.

**Game records keep the ratings they showed.** Game documents, histories and
quickdata are never rewritten by a rerate. Where a game list or game page
needs a historical rating, it uses the row from the system that was live when
the game ended (`ts < live_from` of the next system), so an old game still
shows the rating its players saw.

### Getting rows out: a typed `StatsService`

Built in `pkg/statsservice` (`api/proto/stats_service/stats_service.proto`).
Rated games only.

| RPC | Returns | Login |
|---|---|---|
| `GetPlayerSummary` | each rating's numbers, for the profile's cards, and the totals of all games | the cards' all time only |
| `GetPlayerStats` | one rating's stats: top games and plays, highlights, results, scoring, bingos, challenges, time | all time only |
| `GetRatingHistory` | the points of each rating system's line, the newest first, with its peak and when it went live | no |
| `GetPlayerStatsList` | more of the top games, top plays or latest long bingos, 25 at a time, up to 500 | all time only |
| `GetPlayerTrends` | a rating's numbers by month | yes |
| `GetHeadToHead` | the record between two players, by rating, and the latest games | yes |
| `GetOpponents` | the most played opponents, and the best and worst records | yes |
| `GetGameRatingChange` | what a finished game did to its players' ratings | yes |
| `SearchWord` | plays of a word, by one player or anyone, newest first | yes |
| `GetLeaderboard` | the top ratings, high games or high plays | no |

**Decisions (2026-12-22):**

- "Last 100" and "last 500" are per rating (`CSW24.classic.rapid`); last 100 is
  the default. All time needs a login, except for the totals at the top of the
  profile: they are always of all time, for everyone (2026-12-23).
- A moderator's stats reset is honored by leaving out the games before it.
  Suspended players aren't found, and aren't on leaderboards.
- `SearchWord` goes back a month at a time and stops when the page is full or
  about 1.5 s have passed; the cursor it returns continues from there. There
  are no totals: one query over all time takes too long for common words.
  With a player it searches all their games at once; the profile has a box for
  that.
- High-score boards leave out games whose opponent scored under
  `min_opponent_score`, by default 200, adjustable without a deploy:

  ```sql
  INSERT INTO config_settings (key, value) VALUES ('config:stats-min-opponent-score', '250')
  ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value;
  ```

- Players with too many games (the bots) get no play-by-play stats for all
  time, only for the last 100 or 500.

**Guarding the database:**

- The API's ClickHouse user is limited to 2 s and 300 MB per query, and 1 GB
  for all its queries at once.
- Each API server runs at most 3 stats queries at once; a request that waits
  over 3 s for its turn is refused.
- All-time answers are cached for 10 minutes, leaderboards for an hour. A
  person's `GetPlayerSummary` isn't: it reads all of a player's games in about
  20 ms, and most players need no second query for the last 100.
- Rate limits are in `pkg/ratelimit/rules.go`: one bucket for stats, and a
  smaller one for `SearchWord`.

`GetTournamentStats` is still to come.

### Tournaments, leagues, broadcasts: combine the data, not the mechanisms

All three read the same per-player-per-game facts. They differ in what they
do with them.

- **Tournaments:**
  - Use `GetTournamentStats`, one ClickHouse `GROUP BY` over `player_games`
    filtered by `tournament_id`.
  - Don't build a league-style counters table: tournament stats are read-only
    analytics, and tournament standings already come from the tournament
    module.
  - Show it at the end of a tournament, and live during it, since the exporter
    lags by about a minute.
  - Clubs get the same for free.
- **Leagues:** keep `league_standings` and its UI as they are. It is a
  ranking ledger (ranks, promotion, timeouts), it is small (3 MB), and it
  works. Only its two data sources change, because `games.stats` goes away:
  1. **At game end**, `UpdateGameStandingsWithGame` takes the in-memory row
     from `pkg/gamestats` instead of `g.Stats`. Same numbers, no storage.
  2. **The admin recalculation** (`RecalculateSeasonExtendedStats`) reads
     `player_games WHERE league_division_id = ?` from ClickHouse instead of
     `GetDivisionGamesWithStats`.
  Later, and optional: league pages could also link to the tournament-style
  stats view.
- **Broadcasts:** leave them alone. Their games are annotated feeds of
  outside events, not Woogles games, and their per-game summary is cached
  per feed. Annotated games could go into ClickHouse later with
  `game_type = annotated`, but nothing needs that now.

## Order of work

Each step is one PR unless noted, and each can ship on its own.

0. **Done (#2380, #2381). Quick win, no ClickHouse:**
   1. Remove the `AddListItem` calls and `ListStatStore`.
   2. After that deploys, a migration with `DROP TABLE liststats`:
      - no `lock_timeout`: a failed migration leaves golang-migrate dirty and
        blocks every later deploy, while waiting behind `pg_dump` blocks no
        one, since nothing else touches the table;
      - merge outside the `pg_dump` window;
      - check the migration number against master.

   No dump first: every row can be recomputed or has another copy (below).

   Unlike `DROP COLUMN`, `DROP TABLE` frees its 12 GB at once.

   **Getting the rows back, if ever needed:**
   - **Bingos, phonies, challenges, triple-triples:** turn-level facts. They
     come back as rows of `turns` (step 4), recomputed from every game's
     history.
   - **Notables:** queries over the same rows.
   - **Ratings (type 20):** a replay can't reproduce them exactly, since past
     rating rules and bot drift aren't in the histories. But `liststats` isn't
     the only copy:
     - `games.quickdata` has `OriginalRatings`/`NewRatings` for every rated
       game since 2020: both before and after, at full precision.
     - On a 2023–2025 sample, no game had a `liststats` rating that quickdata
       lacked. The S3 archives (`GameHistory`) hold no ratings.
     - **The copy to protect is quickdata's.** It becomes `rating_history`
       v1 (see "Rating history"), loaded before quickdata's ratings are
       removed (ratings plan step 4, quickdata removal).
   - **The condition:** game histories must outlive the `turns` backfill.
     The history columns are dropped only after the backfill is verified and
     every finished game's history is in S3.
1. **ClickHouse server** (built, `docs/clickhouse_runbook.md`), the schema
   (`pkg/stores/clickhouse/migrations/`), applied at API start, and a client in
   `pkg/stores/clickhouse` (`clickhouse-go` v2, with spans for Jaeger), plus
   ClickHouse in docker-compose and CI.
2. **`pkg/gamestats`**, with tests:
   - table-driven tests on hand-built histories;
   - multi-character-tile cases;
   - a side-by-side test against `pkg/stats` on a few thousand real games,
     for the stats both compute correctly (bingos, turns, score, high turn,
     tiles). The test lists where they disagree on purpose: no-bingo games and
     time used.
3. **The `finished_games` outbox and job** (#2483), and the ratings outbox. The leagues' game-end update switches to `pkg/gamestats` in
   the same PR.
4. **`cmd/backfill-stats`** (steps in `docs/clickhouse_runbook.md`):
   1. Resize the box to t4g.large (stop, change type, start; the data volume
      stays).
   2. Run it on 1% of games and measure the bytes per row and the throughput.
   3. Then run it on everything.
   4. Once background merges finish (`system.merges` is empty), resize back
      to t4g.medium.
5. **`StatsService`** RPCs, with tests against a ClickHouse container in CI.
   Done, with step 6's profile page.
6. **New profile stats UI**, and the rating change on finished games: done.
   A `/stats` page for the leaderboards and the word search comes next.
7. **Tournament stats** endpoint and page.
8. **Stop the old writes:** done.
   - `games.stats` and `profiles.stats` are neither written nor read.
     `pkg/stats`, `GetStats` and `stats_json` are gone.
   - League standings are still counted as each game ends, from the game in
     memory (`gamestats.OfGame`), with no ClickHouse query.
   - Canceling a player's results changes only scores, so the standings keep
     their bingos, tiles and high turns, and it needs no stats either.
   - The admin recalculation makes one small ClickHouse query a division, and
     computes any game ClickHouse doesn't have (`finishedgames.Lookup`).
   - Puzzle generation finds games without phonies with `gamestats`.

   This also closes the stats half of #2074.
9. **Drop the `games.stats` and `profiles.stats` columns**, once a release
   with step 8 is live everywhere, with the other slimming drops (mikado
   step 5). The space comes back at the dump/restore onto RDS.

The analysis mistake index joins in step 3 or later, as a second export source
(`analysis_jobs` rows, by `completed_at` watermark). `rating_history` gets
its v1 load and its live rows as described under "Rating history"; the v2
rows come from the rerate tool when the ratings plan lands.

## ClickHouse server

### Sizing

| | |
|---|---|
| Instance | **t4g.medium** (decided 2026-11-24): Graviton, 2 vCPU, 4 GiB, burstable with a 20% baseline. About $25/month on demand in us-east-2. Resized to t4g.large (8 GiB) for the backfill only. |
| Data volume | separate **gp3, 50 GB** (3000 IOPS / 125 MB/s default), mounted at `/var/lib/clickhouse`; $4/month. A separate volume means the instance can be replaced and the volume reattached. |
| Root | gp3 20 GB |
| Snapshots | DLM daily snapshot of the data volume, keep 14, about $1/month. The stats can be rebuilt from game histories; rating history v1 can't once quickdata's ratings are gone, so it is also exported to S3 once. |
| AZ | us-east-2a, like the API tasks and Postgres, so there are no cross-AZ charges |
| Total | **about $30/month** |

**Why this size:**

- **CPU:** query rate is tiny (profile views peak at 0.07/s). Even a stats page
  ten times as busy is well inside 2 vCPU. Ingest is ~10k games/day. With
  async inserts that is a few small merges a minute. Idle, ClickHouse uses a few
  percent of a core.
- **Memory** is what ClickHouse wants: the mark cache, merges, and query hash
  tables. At this data size, 4 GiB is enough with the settings in step 5.
- **The backfill** is the one heavy job: hundreds of millions of rows inserted,
  then hours of background merges. That is why the box is resized to
  t4g.large while it runs. On a medium it would take longer and could
  exhaust CPU credits.
- **The query that could hurt:** a whole-history `GROUP BY word` over all
  turns. The reader's `max_memory_usage` stops it with an error instead of
  the server running out of memory. Bound such queries by month and lexicon.
- **Disk:** ~10 GB of data plus system logs (with TTLs, below) and merge
  headroom (merges briefly need the size of the parts they merge).
- **When to grow:**
  - if memory errors show up in `system.query_log`, move to t4g.large;
  - if CPU credits run down (CloudWatch `CPUCreditBalance` trending to 0),
    move to m7g.large (non-burstable, ~$60/month).

  Either is the same volume and a stop/start.
- **Not shared:** it can't share the NATS/Valkey box (t4g.micro, 910 MB) or the
  Postgres box (it would compete with Postgres' page cache).
- **ClickHouse Cloud:** its smallest service costs more than this box, and the
  data would sit outside the VPC. Self-hosting wins at this size.

### Deploy runbook

Done 2026-12-16: see `docs/clickhouse_runbook.md` for what was built and how
to look after it. Two changes from the sizing above: snapshots are kept 14
days, and **rating history v1 is exported once to S3** (Parquet, in
`woogles-backups`) before quickdata's ratings are dropped, because from then
on ClickHouse holds its only copy.

## What it buys on the Postgres side

- **Space:**
  - 12 GB as soon as `liststats` is dropped;
  - ~18 GB of `games` TOAST and 0.4 GB of `profiles` after the dump/restore.

  That is about 30% of the database, so the daily dump and the RDS migration
  window shrink by about that much.
- **Writes:** each game end loses ~8 single-row inserts, 4 `profiles`
  updates on TOASTed JSON, and a 4 KB jsonb write on `games`.
- **Reads:** `GetGameWithTurns` no longer loads a stats blob with every game.
  Profile loads no longer parse up to 73 KB of JSON.
- **Money:** the storage saving itself is small, a few dollars a month at
  RDS prices. It doesn't pay for the ClickHouse box. The win is operational,
  plus the features.

## Decisions (2026-11-24)

1. **Profile default:** last 100 rated games. "Humans only" is a toggle,
   off by default.
2. **Rating history** (revised 2026-11-24): `rating_history` holds one set of
   rows per rating system. v1 is the old ratings, loaded once from quickdata
   and never rewritten; the rerate writes v2. The graph defaults to the newest
   live system, with a toggle to overlay the old one and a marker where the
   new one went live. Rating stats follow the system shown. Game records keep
   the ratings they displayed.
3. **Casual and triple-challenge games:** excluded from every profile stat, as
   today. The profile shows only their count. The ClickHouse tables still hold
   them, so tournament stats (triple-challenge events) and head-to-head can
   include them.
4. **Instance:** t4g.medium, resized to t4g.large for the backfill.

## Decisions (2026-12-15)

1. **Ratings go through an outbox** written with the new rating, drained into
   `rating_history` by the export job. No rating history in Postgres; not
   rating columns on `game_players`.
2. **A game page shows its rating change** from a ClickHouse lookup. A reload
   just after the game ends may miss it; accepted.
3. **Stats are exported by the job**, not written at game end: game end stays
   independent of ClickHouse, nothing is lost when it's down, and later
   changes (league penalties) are picked up.
4. **Gibberish games:** phony plays never make records, and games where
   phonies left on the board are a large share of a player's score are left
   out of score stats (`phony_points`; the cutoff is in the query). Results
   and ratings still count.
5. **Gaming the stats:** quick resigns (`game_events`), league penalties
   (`result_adjusted`) and bots (`is_bot`) are filtered at query time; an
   excluded-players table for cheaters and second accounts can come later.
6. **The box** has a 50 GB data volume (it grows online), daily snapshots kept
   14 days.
