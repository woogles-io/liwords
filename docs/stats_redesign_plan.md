# Game stats redesign: audit, ClickHouse, new stats surfaces

Status: plan (2026-11-24). Step 0 is in PRs #2380 and #2381; nothing else is
built. Tracks issue #2172 and the stats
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
- **The ClickHouse box:** a t4g.medium (2 vCPU, 4 GiB) with a 50 GB gp3 data
  volume, about $35 a month, with the memory settings below. Query traffic is
  tiny. Resize it to a t4g.large for the backfill only, then back.
- **Quick win that needs no ClickHouse:** stop writing `liststats` and drop
  it. That frees 12 GB at once and removes about 8 single-row
  INSERTs from each game end.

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
| High game, low game, with game links | `score` |
| Points per turn, counting only plays (New) | `turns` where `kind = 'play'` |
| High turn, with its word and game link | `turns` |
| **Best non-bingo play** (New (chosen)): the highest-scoring play that wasn't a bingo | `turns` where `kind = 'play'` and not `is_bingo` |
| **Share of points from bingos** (New (chosen)) | sum of bingo scores ÷ sum of play scores |
| Triple-triples | `turns`, computed in `pkg/gamestats` |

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
| **Upsets** (New (chosen)): wins against opponents rated 200 or more above you | `rating_before`, `opp_rating_before` |
| **Best win** (New (chosen)): the highest-rated opponent beaten, with game link | `opp_rating_before` where won |
| Average opponent rating (New) | `opp_rating_before` |

`rating_before` and `opp_rating_before` are the ratings shown at the time of
the game. Where they come from is up to the ratings work (see "Rating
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

### ClickHouse tables (draft)

```sql
-- One row per player per finished game. Answers profile, H2H, tournament,
-- league-recalc and "last N games" questions.
CREATE TABLE player_games (
    user_id            UInt32,                 -- users.id
    ended_at           DateTime,               -- immutable: last event's time
    game_uuid          String,
    opponent_id        UInt32,
    opponent_is_bot    Bool,
    went_first         Bool,
    score              Int16,
    opp_score          Int16,
    result             Enum8('loss' = 0, 'win' = 1, 'draw' = 2),
    end_reason         LowCardinality(String),
    lexicon            LowCardinality(String),
    rating_key         LowCardinality(String), -- entity.ToVariantKey
    variant            LowCardinality(String),
    time_control       LowCardinality(String), -- ultrablitz … corres
    challenge_rule     LowCardinality(String),
    rated              Bool,
    game_mode          LowCardinality(String), -- realtime / correspondence
    tournament_id      String,
    division           LowCardinality(String),
    round              Int16,
    league_season_id   Nullable(UUID),
    league_division_id Nullable(UUID),
    turns UInt8, plays UInt8, exchanges UInt8, passes UInt8,
    bingos UInt8, tiles_played UInt8, blanks_played UInt8,
    high_turn Int16, high_turn_word String,
    phonies_played UInt8, phonies_challenged_off UInt8,
    challenges_made UInt8, challenges_won UInt8,
    time_used_ms UInt32, went_out Bool, end_rack_points Int16,
    started_at         DateTime,               -- game creation; tilt check
    max_lead           Int16,                  -- largest lead after any event
    max_deficit        Int16,                  -- largest deficit, as a positive
    clock_left_ms      Int32,                  -- at game end; < 0 in overtime
    rating_before      Nullable(Float32),      -- ratings shown at the time,
    opp_rating_before  Nullable(Float32),      --   from the ratings work
    stats_version UInt16                       -- bump to recompute
) ENGINE = ReplacingMergeTree(stats_version)
PARTITION BY toYear(ended_at)
ORDER BY (user_id, ended_at, game_uuid);
-- tournament / division lookups:
ALTER TABLE player_games ADD INDEX tid tournament_id TYPE bloom_filter GRANULARITY 4;

-- One row per turn (~27/game, ~360M rows for all history).
CREATE TABLE turns (
    user_id UInt32, ended_at DateTime, game_uuid String, turn_idx UInt8,
    lexicon LowCardinality(String),
    kind Enum8('play' = 1, 'exchange' = 2, 'pass' = 3, 'challenge_loss' = 4,
               'phony_returned' = 5, 'end_rack' = 6, 'timeout_penalty' = 7),
    score Int16, cumulative Int16, opp_cumulative Int16,
    word String, words_formed Array(String), tiles String, n_tiles UInt8,
    is_bingo Bool, blanks UInt8, phony Nullable(Bool), challenged Bool,
    phony_words Array(String),  -- which of words_formed were invalid
                                -- (liststats stored only words_formed[0])
    word_len UInt8,             -- main word, in tiles (a digraph counts once)
    combinations UInt64,        -- bingos only, else 0: ways to draw the
                                -- main word's alphagram, blanks included
    row UInt8, col UInt8, vertical Bool, rack String, ms_used UInt32,
    stats_version UInt16
) ENGINE = ReplacingMergeTree(stats_version)
PARTITION BY toYYYYMM(ended_at)
ORDER BY (user_id, ended_at, game_uuid, turn_idx);
ALTER TABLE turns ADD INDEX w word TYPE bloom_filter GRANULARITY 4;

-- One row per rated game per player per rating system. Derived data: the
-- games are the source of truth, and a rating system is a function of them.
-- See "Rating history" below.
CREATE TABLE rating_history (
    user_id         UInt32,
    lexicon         LowCardinality(String),  -- the game's exact lexicon
    variant         LowCardinality(String),
    time_control    LowCardinality(String),
    rating_key      LowCardinality(String),  -- the pool this system rated it in
    game_id         String,
    ts              DateTime,                -- game end
    system_version  UInt16,                  -- 1 = old ratings, 2 = rerate, …
    rating_before   Float32,
    rating_after    Float32,
    rd              Nullable(Float32)        -- RD after the game; NULL in v1
) ENGINE = ReplacingMergeTree
PARTITION BY system_version   -- a pre-switch rerate can drop and rewrite its rows
ORDER BY (user_id, system_version, rating_key, ts, game_id);

-- One row per rating system. live_from stays NULL until the system goes live,
-- so its rows can be loaded and checked before any profile shows them.
CREATE TABLE rating_systems (
    system_version  UInt16,
    name            String,                  -- e.g. 'Glicko, 2020–2026'
    live_from       Nullable(DateTime),
    notes           String
) ENGINE = ReplacingMergeTree
ORDER BY system_version;

-- Computer analysis per player per game (from analysis_jobs columns).
CREATE TABLE game_analysis (
    user_id UInt32, ended_at DateTime, game_uuid String,
    mistake_index Float32, analysis_version UInt16, analyzed_at DateTime
) ENGINE = ReplacingMergeTree(analyzed_at)
ORDER BY (user_id, ended_at, game_uuid);
```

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

### Getting rows in: one exporter, run live and as the backfill

**A `jobs` schedule, `stats_export`, every minute:**

1. Read `game_players` rows with `updated_at > watermark − 1h`. They are
   written at game end; `idx_game_players_updated_at` exists.
2. Load each game's history: the `history` bytea while it exists, the S3
   archive after.
3. Run `pkg/gamestats` on it and batch-insert into ClickHouse.
4. Advance the watermark.

**Why this is safe:**

- The 1 h overlap and `ReplacingMergeTree` make re-exports harmless.
- A cheater-results update (`UPDATE game_players` in `leagues.sql`) re-exports
  the game, which is what we want.
- No outbox table is needed, and the game-end hot path does nothing.

**The backfill** is the same function over all games before the exporter's
first watermark, run as `cmd/backfill-stats`:

- **Order:** the exporter goes on first, so no game finishing during the
  backfill is missed. This keeps the mikado graph's order.
- **Source:** read `history` in id batches from the database, not S3, while the
  bytea exists. Stay out of the daily `pg_dump` window.
- **Cost:** CPU is about 50 µs a game, and inserts run at about 1M rows/s, so
  reading ~20 GB of TOAST dominates. Expect hours, not days.
- **Lexicons:** the unchallenged-phony flag needs each lexicon's KWG. The
  sample saw 23 lexicons, including NWL18, CSW19, RD28 and OSPS49. Where a KWG
  is gone, write `phony = NULL` rather than guess.

### Rating history

**Status (2026-11-24): provisional, coordinate with the ratings work.** The
ratings work will probably start with an append-only rating history table in
Postgres and move it to ClickHouse when it's time, done first or in parallel
with this plan. What follows is the eventual ClickHouse shape, not a
commitment. Nothing in this plan's other tables depends on it, except the
two rating columns of `player_games`, which take the rating shown at the time
from wherever the ratings work keeps it.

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

Replace the `stats_json` string with typed protos on a new connect service:

| RPC | Returns |
|---|---|
| `GetPlayerSummary(user, filter)` | the numbers of the stats catalog above, for the filter |
| `GetPlayerHighlights(user, filter)` | the single-game entries, each with its game: biggest comeback, blown leads, high and low game, high turn, best non-bingo play, rarest bingo per length, best win |
| `GetPlayerSeries(user, filter, bucket = week\|month)` | the same numbers per bucket, for "am I improving" charts |
| `GetHeadToHead(a, b, filter, last_n)` | record, spread, average scores, the list of games |
| `GetOpponents(user, filter, min_games)` | record against each opponent, for nemesis and favorite opponent |
| `GetRatingHistory(user, rating_key, range, system_version?, overlay?)` | points for the graph (default: newest live system), the overlay system's points if asked, `live_from` markers, peak |
| `GetTournamentStats(tournament_id, division?)` | per player: average score, against, spread, bingos, high game, high play; per division and overall: high game, high play, most bingos, biggest win |

**Shared `filter`:**

- period: last 30 days, 3 months or 12 months, or a date range;
- or last N games: 50, 100 or 500;
- rating key or lexicon, time control;
- rated only;
- opponents: everyone or humans only.

**Guarding the database:**

- The API connects as a read-only ClickHouse user with `max_execution_time`
  (2 s) and `max_memory_usage` (1 GB) limits.
- Responses for a finished tournament never change, so they can be cached
  without expiry.

**Profile defaults (decided 2026-11-24):**

- "last 100 rated games, all variants", with the dropdowns above;
- **which games count:** rated games that aren't triple-challenge, as today.
  Casual and triple-challenge games appear in no stat; the profile shows only
  how many there are (e.g. "plus 312 casual games");
- opponents default to everyone, with a "humans only" toggle;
- a month-over-month chart (average score, win %, rating);
- on someone else's profile, when logged in: "your record against them, last
  50 games".

The current lifetime cards can stay as an "All time" choice in the period
dropdown. Build the new UI in Mantine (`docs/mantine_migration_plan.md`).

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

0. **Quick win, no ClickHouse:**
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
1. **ClickHouse server** (below), plus a migrations directory
   (`db/clickhouse/`) and a client in `pkg/stores/clickhouse`
   (`clickhouse-go` v2, with spans for Jaeger).
2. **`pkg/gamestats`**, with tests:
   - table-driven tests on hand-built histories;
   - multi-character-tile cases;
   - a side-by-side test against `pkg/stats` on a few thousand real games,
     for the stats both compute correctly (bingos, turns, score, high turn,
     tiles). The test lists where they disagree on purpose: no-bingo games and
     time used.
3. **`stats_export` job**, turned on with the watermark at "now". The
   leagues' game-end update switches to `pkg/gamestats` in the same PR.
4. **`cmd/backfill-stats`:**
   1. Resize the box to t4g.large (stop, change type, start; the data volume
      stays).
   2. Run it on 1% of games and measure the bytes per row and the throughput.
   3. Then run it on everything.
   4. Once background merges finish (`system.merges` is empty), resize back
      to t4g.medium.
5. **`StatsService`** RPCs, with tests against a ClickHouse container in CI.
6. **New profile stats UI.** It may take two PRs.
7. **Tournament stats** endpoint and page. The league admin recalculation moves
   to ClickHouse in the same PR.
8. **Stop the old writes:**
   - stop writing `games.stats` and `profiles.stats`;
   - delete `pkg/stats`, `ComputeGameStats` and `UpdateStats`;
   - remove `stats` from `GetGameWithTurns`;
   - retire `GetStats` and the `stats_json` field.

   This also closes the stats half of #2074.
9. **Drop the `games.stats` column**, with the other slimming drops (mikado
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
| Snapshots | DLM daily snapshot of the data volume, keep 7, about $1/month. The data can be rebuilt, so this only saves rebuild time. |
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

Every step that changes AWS needs the go-ahead first, as with the NATS and Valkey
runbooks.

1. **Security group `clickhouse`:**
   - inbound TCP 9000 (native protocol) from `sg-061d3a39f2040585b`
     (`liwords-fargate-tasks`);
   - 8123 (HTTP) and 9000 from the tunnel, 10.19.88.0/24;
   - 22 from the tunnel.
   - Nothing from all of 10.0.0.0/16.
2. **Instance:**
   - t4g.medium, AL2023 arm64 AMI, subnet in us-east-2a;
   - IMDSv2 required, SG `clickhouse`;
   - a 20 GB gp3 root and a 50 GB gp3 data volume (`/dev/sdf`), with delete on
     termination off for the data volume;
   - tag `Name=clickhouse-prod`.
3. **Data volume:**
   ```bash
   sudo mkfs.xfs /dev/nvme1n1
   sudo mkdir -p /var/lib/clickhouse
   echo "UUID=$(sudo blkid -s UUID -o value /dev/nvme1n1) /var/lib/clickhouse xfs defaults,noatime,nofail 0 2" | sudo tee -a /etc/fstab
   sudo mount -a
   ```
4. **Install** the current LTS from the official repo, pinned. Run `dnf` with
   `nice -n 19 ionice -c3`, as on the NATS box.
   ```bash
   sudo dnf install -y dnf-plugins-core
   sudo dnf config-manager --add-repo https://packages.clickhouse.com/rpm/clickhouse.repo
   sudo dnf install -y clickhouse-server-<LTS> clickhouse-client-<LTS> clickhouse-common-static-<LTS>
   sudo dnf install -y python3-dnf-plugin-versionlock && sudo dnf versionlock add 'clickhouse-*'
   sudo chown -R clickhouse:clickhouse /var/lib/clickhouse
   ```
5. **Config:** `/etc/clickhouse-server/config.d/woogles.xml`:
   - **Network:** `listen_host` 0.0.0.0. Access is limited by the SG.
   - **Memory:**
     - `max_server_memory_usage_to_ram_ratio` 0.75 (~3 GB on the medium);
     - `mark_cache_size` 268435456 (256 MB);
     - `uncompressed_cache_size` 0;
     - `background_pool_size` 4;
     - `max_concurrent_queries` 20.
   - **System logs:**
     - `query_log`: TTL 30 days;
     - `part_log` and `metric_log`: TTL 14 days;
     - `trace_log`, `asynchronous_metric_log`, `text_log` and
       `processors_profile_log`: TTL 7 days, or disable them.
     - On small boxes these system tables are what fills the disk.
   - **Server logs:** `logger` level `warning`, size-capped files.
6. **Users:** `users.d/woogles.xml` plus SQL with `access_management`:
   - **The `default` user:** set a password, restrict it to localhost, use it
     only for administration.
   - **`liwords_writer`:** INSERT and SELECT on `woogles.*`, for the exporter
     and the backfill.
   - **`liwords_reader`:** SELECT only, profile settings `readonly = 1`,
     `max_execution_time = 2`, `max_memory_usage = 800000000`,
     `max_result_rows`. This is the API's read path.
   - **Passwords:** in the secrets store the API task definition already uses
     for the DB password.
7. **Start:** `sudo systemctl enable --now clickhouse-server`. Check
   `clickhouse-client -q 'SELECT version()'`.
8. **DNS:** `clickhouse.woogles.io A <private IP>`, TTL 60, in the public zone,
   like `nats.woogles.io` and `valkey.woogles.io`.
9. **Snapshots:** a DLM policy on the data volume: daily, keep 7.
10. **Monitoring:**
    - the CloudWatch agent for disk and memory;
    - an alarm at 80% disk, and one on `CPUCreditBalance`;
    - ClickHouse's `/metrics` (Prometheus endpoint) can be enabled later.
11. **App config:** in the `liwords-api-fargate` task definition (CFN
    `aws/cfn/fargate/liwords-api.yaml`):
    - `CLICKHOUSE_ADDR=clickhouse.woogles.io:9000`;
    - user and password from secrets.

    The client uses `async_insert=1, wait_for_async_insert=1` for the
    exporter's inserts.
12. **Smoke test:**
    1. Apply the ClickHouse migrations.
    2. Insert one game's rows from a dev build.
    3. Query them over the tunnel.

**Upgrades:** take a snapshot, `dnf versionlock delete`, install the next LTS,
restart. Clients retry. The exporter's next run catches up with the
watermark, so a restart loses nothing.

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
