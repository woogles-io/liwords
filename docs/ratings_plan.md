# Ratings plan: new rating system, fixed bot ratings, rating history

Status: step 1 merged (#2386, the v2 rules behind a switch). First written
2026-11-16; rewritten 2026-11-24 with the rating system chosen from a replay
of a year of games; history moved to ClickHouse 2026-11-27.

## Why

Ratings today are wrong in three ways:

- **Bots float, and they drift.** Bots play 70–80% of rated games, and Glicko
  treats them as well-measured opponents (every bot sits at the RD floor, 60), so
  their drift spreads into every human rating. A bot plays the same as it did
  at launch, but its rating random-walks 50–130 points a week, and the same bot
  sits at very different levels in different rating pools. BeginnerBot reached 2255 in CSW ultrablitz.
- **The curve is too steep.** The site predicts ten-to-one odds at 400 points
  apart. Real human-vs-human results show ten-to-one at about 505. NASPA's curve
  is ten-to-one at 722.
- **The field is squeezed.** NASPA 1100 and NASPA 2000 players end up about 500
  points apart on the site, so intermediate players sit near 2000.

## The rating system (v2)

Chosen by replaying every rated game from the last year (2.6M) under each
candidate and scoring predictions on the last 30 days (36,700 games between
established humans). Players were also matched to NASPA ratings: 246 accounts,
by verified NASPA link or unique full name.

| Setting | v2 | Today (v1) |
|---|---|---|
| Rating formula | Glicko-2 with the spread-based score, unchanged | same |
| Curve (`GlickoToGlicko225Conversion`) | **315** | 173.7178 |
| `Steepness` (win boost) | **0.00276**, rescaled for the new curve | 0.005 |
| `InitialRating` | **1200** | 1500 |
| `InitialRatingDeviation` / `MaximumRatingDeviation` | **600 / 600** | 350 / 350 |
| `MinimumRatingDeviation` | 60 | 60 |
| Established cutoff (no `?`, can join "established only" seeks) | **RD 160** | RD 90 |
| Volatility, tau, rating period, `SpreadScaling`, `MinimumWinBoost` | unchanged | |
| Bots | **fixed ratings, never written** (below) | floating |
| Quits (resign, timeout, forfeit, triple challenge) | count as the maximum spread, ±125 | same |
| A player's first game in a new rating pool | **seeded from their other ratings** (below) | starts at 1500 |

**Fixed bot ratings.** One ladder for every lexicon and time control:

| BeginnerBot | BasicBot | BetterBot | STEEBot | HastyBot | BestBot |
|---|---|---|---|---|---|
| 600 | 1000 | 1400 | 1800 | 2050 | 2200 |

- The human is rated against the bot's fixed rating with RD 0. The bot's rating
  is never written. Bot-vs-bot games are not rated.
- The gaps come from what humans actually score against each bot: players who
  played both bots of a pair, over a year. Macondo self-play (2.8M games) gave
  much wider gaps, because bots barely vary from game to game; it was used only
  as a check.
- HastyBot's level comes from the site-to-NASPA fit (about NASPA 1960–2130),
  rounded to 2050 by decision. Moving it moves every bot by the same amount, so
  it can be adjusted up to the switch.
- The fixed ratings live in code (`FixedBotRatings`). The switch also saves
  them in the bots' profiles, for the profile page; rating never reads those.

**Seeding.** When a player has no rating in a pool (for example, their first
correspondence game), look at their other pools of the same variant with RD at
most 300. Prefer the same lexicon family, then the lowest RD. Start them at that
pool's rating, with RD max(250, that pool's RD). If no pool qualifies, start at
1200 / 600.

- A pool's RD here is its RD as of the new game, not the RD saved at its last
  game: RD grows with time away (Glicko-2's step 6, which every game applies
  before rating). An RD of 60 passes 300 after about two years idle, so a pool
  abandoned long ago doesn't seed with false confidence. In the full replay
  this moves 170 of 27,379 established ratings by more than 20 points.

- Why: pools that are almost all human-vs-human (correspondence, rapid, blitz)
  are anchored by where newcomers start, not by the bots. Without seeding,
  strong players arriving at 1200 drag the pool down: correspondence sat about
  130 below NASPA. With seeding, about 35.
- The RD 300 cutoff was tested against 100, 150 and 200 and against picking by
  games played. Looser was better: at RD 100 (close to the provisional cutoff),
  most second pools don't qualify and correspondence sits 76 below NASPA, against
  28 at RD 300. Log loss 0.6300 at RD 100, 0.6281 at RD 300.

**Established cutoff.** Today a rating loses its `?` at RD 90 (the floor plus
30). On the wider v2 scale RD 90 is much stricter: in the replay, most players
would need over 100 games to reach it. RD 160 is today's 90 scaled to the new
curve, and players reach it after about as many games as they reach 90 today
(more than half of players with 20–30 games, nearly all with 50+). The cutoff
is part of each rating system and also sets which ratings count as stable for
league placement.

**Puzzles stay on v1.** Puzzle ratings use the same Glicko code but always
with v1's settings and cutoff; nothing in this plan changes them.

**Replay results** (last 30 days, human vs human):

| | Today (v1) | v2 |
|---|---|---|
| Log loss (lower is better) | 0.6386 | 0.6281 |
| Calibration (1.0 is perfect) | 0.86 | 0.93 |
| Correlation with NASPA (NWL, 118 players) | 0.69 | 0.82 |
| Average vs NASPA's 1513 | 1671 | 1518 |
| Spread (SD) vs NASPA's 295 | 146 | 280 |
| Established CSW players at 2000+ | 321 | 90 |
| 5th percentile, established CSW | about 1125 | about −150 |

- Average site minus NASPA, NWL: regular +27, rapid +10, blitz −126,
  correspondence −28. Lower blitz ratings are expected.
- Some players will be below zero, mostly heavy quitters against BeginnerBot.
  Accepted for now. Counting quits as a minimum-margin loss instead keeps the
  5th percentile near 70 and predicts slightly better (about 0.627); it was
  considered and not chosen.
- Newcomers' first bot games are predicted worse than today (0.64 against 0.57):
  a 1200 newcomer is expected to beat BeginnerBot easily, and many quit. The
  high starting RD corrects them within a few games.
- Tried and rejected: curves of 360 and 400; starting at 800 or 1000 (worse
  NASPA match); starting at 1400 or 1500 (predicts worse, more players at
  2000+); RD floor 50 or 70 (no difference); starting RD 350; higher bot ratings
  for correspondence only.
- Open: the BetterBot → STEEBot gap is about 490 in CSW and 340 in NWL against
  400 on the ladder. Split the ladder by lexicon only if it matters after the
  switch.

## Rating history: v1 and v2

Ratings are **derived from game results**. Results are immutable facts; a
rating system is a function over them. Each system gets a version number, and
history keeps both.

| | What it is | Source | Can it change? |
|---|---|---|---|
| v1 | the ratings players saw before the switch | quickdata `OriginalRatings`/`NewRatings` | never |
| v2 | a from-scratch recalculation of every rated game, before and after the switch | the rerate tool | can be regenerated |

- **ClickHouse owns rating history.** `docs/stats_redesign_plan.md` owns its
  `rating_history` and `rating_systems` tables, the profile rating graph and
  the old/new toggle. There is no history table in Postgres.
- **v1** is loaded once from quickdata for games that ended before the switch.
  Quickdata doesn't store RD or volatility, so v1 has none. Quickdata's rating
  fields must stay until that load is done.
- **v2** is a deterministic function of game results, so it doesn't need to be
  recorded as games end. The rerate tool replays every rated game and writes the
  v2 rows, with RD and volatility, once `rating_history` exists. Quickdata's
  ratings on games after the switch (v2 numbers) are a check on that replay.
- **Bots get no v2 rows.** Their rating is fixed. Their v1 rows show them
  drifting until the switch. To draw a flat v2 line, write rows with the fixed
  rating instead; decide when the loader is written.
- **One graph, not two.** The profile graph draws v2 across the whole history,
  as one line ending at the player's current rating, with a marker at the
  switch (before it, v2 is the replay; after it, ratings given as games ended).
  v1 is drawn faintly behind it for the years it covers. Stitching v1 before
  the switch to v2 after it was rejected: most players would show a jump at
  the switch, since the scales differ.
- **Game records are never rewritten.** An old game keeps showing the v1 rating
  it was played at.

## Steps

### 1. v2 behind a switch (done: #2386, #2393)

- The v2 rules in `pkg/glicko` (`glicko.V2`) and `pkg/gameplay/rating_system.go`:
  fixed bot ratings, seeding, the bot-vs-bot rule, the established cutoff. The
  Go code matches the Python replay to 1e-6; V1 matches the old code to 1e-8.
- The switch is the `config_settings` value `config:rating-system`: `1`
  (default when unset), `2`, or `paused`. While paused, games end normally but
  nobody's rating changes; nothing waits or holds a lock. Game end reads the
  setting fresh; displayed ratings and seek checks cache it for 5 seconds.

### 2. (dropped) Postgres history table

A `rating_changes` table in Postgres was planned here. History goes to
ClickHouse instead (above), so the switch doesn't wait for it.

### 3. Rerate tool (`cmd/rerate`)

> **Retired 2026-12-21.** The switch to v2 is done and the rating history is in
> ClickHouse. The tool read `games.quickdata`, which is being dropped, so it
> was deleted (it is in git history). A future v3 replay would read
> ClickHouse's `player_games` instead.

- `rerate extract` reads, read-only, every finished rated game (about 13M,
  from `games`, by id range), users, moderator rating resets and saved
  ratings into a local file. Given an earlier file, it reads only games that
  ended since: new ids, and games that were unfinished then.
- `rerate replay` replays them under v1 or v2 in end-time order, from the first
  game, with the same code that rates games at game end
  (`gameplay.RatingSpread`, `RatingSystem.RateGame`), and writes a dry-run
  report. Nothing writes to the database yet; writing profiles on switch day
  and ClickHouse rows come later.
- **Checked against the Python replay** on the same games (to 1e-6).
- What the data turned out to need:
  - **End time** is `games.updated_at`. Finished games aren't touched
    afterward, except by a league penalty (below), and for games that ended
    on time it is the real end, unlike the timers' last move.
  - **Which games count:** rated mode and not aborted, cancelled or unfinished.
    This matches exactly the games that got ratings, in samples from 2020 to
    now. Older requests are stored in camelCase JSON (`ratingMode`,
    `initialTimeSeconds`), so requests are parsed with protojson, not by key.
  - **Players** come from quickdata `pi[].user_id`. Until about 2022,
    `player0_id`/`player1_id` are swapped relative to the game's own order (which
    scores and `winner_idx` follow) in about half of games.
  - **Early bots:** MacondoBot1–5 (about 5,000 games in August–September
    2020) were HastyBot under earlier names. They're flagged as bots only in
    the game record, and are rated at HastyBot's fixed rating.
  - **League penalties for cheating** (`CancelPlayerResults`, 182 games as of
    November 2026) make the cheater lose each game of the season by 100. They
    rewrite `game_players` scores and the game's `winner_idx` and
    `updated_at`, but not quickdata's scores or the history. The replay finds
    them by the mismatch, rates the penalized result, and takes the real end
    time from the timers' last update.
  - **Results:** for games that ended normally the winner comes from the
    scores; `winner_idx` only decides quits. One 2023 game has a wrong
    `winner_idx` (both indexes 1): the old GORM store skipped zero values on
    update, so two saves with opposite winners left both set.
  - **Five games are skipped:** they ended (on time or by triple challenge)
    without final scores and were never rated: three stuck 2020 games closed
    by a cleanup, and two false timeouts during a bad deploy in June 2023.
  - **Moderator rating resets** (6, in 2021–2022) are applied at their time.
  - **No recorded v1 ratings before about late October 2020** (roughly the
    first 20,000 games): quickdata has no `NewRatings` there. v1 history in
    ClickHouse starts then; v2 covers them.
  - Bots play at the same strength they did at launch, so one fixed rating
    per bot holds for every game, old or new.

### 4. Dry run (done)

- A read-only extract of prod (10.36M rated games, about 70 minutes) and a
  full v2 replay (about 10 seconds). The last year matches the Python replay
  for every pool.
- CSW classic's median is far lower than today (about 640, against about
  1590), because the pool holds very many beginners who mostly play
  BeginnerBot; about 1,600 established players end below 0. This is wanted:
  beginners sit apart from experts. The top is about 200 lower than today.
- No announcement.

### 5. Switch (`rerate switch`)

`rerate switch -from <recent extract>` does it all; `-dry-run` first says how
many profiles it would write and changes nothing (a read-only login works).
The real run needs a login that can write.

Before it, the servers must run the same rating code as the replay
(#2395's aged seeding, #2401's pools): after the switch, they rate new games
and those ratings must continue the replay. Not between 18:00 and 22:00 UTC
(the database backup).

1. Catch up the extract while ratings run normally.
2. Set `config:rating-system` to `paused`, and wait 10 seconds for games
   being rated to finish.
3. Catch up again (seconds), replay every game under v2, and write each
   player's v2 game ratings into their profile, in batches of user ids.
   Puzzle ratings are kept. Each bot on the ladder gets its fixed rating
   (RD 0) in every pool it has played in, for the profile page; other game
   ratings that v2 doesn't produce are removed. Batches are safe because nothing else
   writes ratings while paused.
4. Set the setting to `2`. Games that end from now on are rated under v2.
5. Wait 10 seconds, then rate the games that ended while paused after the
   last read, through the same profile update as game end. Games rated as
   they ended have ratings in their quickdata and are left alone.
6. Log the switch time; ClickHouse's `rating_systems` table uses it as v2's
   go-live date.

If it fails before writing a profile, the setting goes back to `1`. If it
fails while writing, ratings stay paused, and running it again finishes.
Ratings are paused for two or three minutes; games carry on and nothing
waits.

Games in progress keep going. One that ends after the switch is rated under
v2, as if it had been part of the replay; its header still shows the v1
rating it started with.

Right after the switch, deploy the follow-up (#2400): the lobby's
established-only seek filter (RD 90 in the front end), the 1200 starting
rating shown in the front end, seek rating ranges for pools a player hasn't
played, RD aged to now wherever it's shown or checked, and league placement
(which should leave out puzzle ratings, still on the old scale).

### 6. Remove the old copies

- Stop writing the `liststats` Ratings rows (stat_type 20) if they still exist.
- Remove quickdata's `OriginalRatings`/`NewRatings` once ClickHouse has loaded
  v1.
- Simplify the rating-system setting. Drop the `1` value and v1 as a live
  system: unset or `2` means v2. Displays and seek checks then use v2
  directly, so `LiveRatingSystem` and its 5-second cache go. Keep `paused`,
  read fresh at game end (one primary-key read per rated game): applying later
  league penalties and any future v3 switch need it. Keep `RatingSystemV1` in
  code for the rerate tool.

## Later, not part of this plan

- **Correspondence:** rated per game at the end, against an opponent whose
  rating has drifted since the game began. Weekly rating periods could be tried
  on past data with the rerate tool.
- **Puzzle ratings** (`LexiconToPuzzleVariantKey`) are separate.
- **Renaming the pool keys** (`NWL18` → `NWL`, `NSWL20` holding NSWL23, and
  so on) is a separate step a week or so after the switch, not part of it.
  Saved ratings are the only place the keys are stored, and since #2401 the
  names live in one table in Go and one copy in the frontend. The order: deploy
  code that reads the new name and falls back to the old one, but still writes
  the old one; rename the keys in every profile, puzzle ratings included,
  while ratings are paused; deploy code that writes the new names; later, drop
  the fallback. The ClickHouse v1 history loader maps old names to new ones.
- **Future versions:** a v3 is another rerate run with a new version number.

## Constraints for whoever picks this up

- **Branches and merging:**
  - work in a separate git worktree;
  - never commit to master;
  - ask before merging, one PR at a time.
- **Migrations:**
  - never apply them by hand; the app applies them on restart;
  - check version collisions with master.
- **Code generation:** use `go generate` for sqlc and protos.
- **Production:** AWS and prod DB access is read-only. Keep queries light, with
  a `statement_timeout`.
- **Writing:** American spelling; generic wording in commits and PRs (this is an
  open-source repo). No player names in docs or reports.
