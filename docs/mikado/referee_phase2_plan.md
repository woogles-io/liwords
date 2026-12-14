# Referee phase 2: xwordgame serves

Status: done. #2412 and #2428 (the switch) deployed with the flag off;
`realtime` on 2026-12-11 (#2430, with the clock fix #2433); `all` on
2026-12-14 (#2444). Phase 2 of "After the split" in `pr1975_split.md`; phase 1
is `referee_phase1_plan.md`.

Phase 1 has xwordgame decide every live move beside macondo, and compares
them (`SHADOW_REFEREE`). Phase 2 serves xwordgame's decisions.

## Design: xwordgame decides, macondo follows

Only a handful of places change a game, and nearly all are in
`pkg/gameplay`: validating and playing a move (`PlayMove`), challenges
(`handleChallenge`), and the end-of-game code that writes penalty events and
the result into the history. Some 60 other call sites only read the game
through macondo (`History()`, `Playing()`, `PlayerOnTurn()`, racks).

So in phase 2 xwordgame takes over the writes, and macondo's game stays as a
read model of the history:

- **Loading** still rebuilds macondo's game from the history, so every reader
  is unchanged. With the flag on, xwordgame's position is also rebuilt from
  `game_turns` (`StateFromTurns`, which the load shadow has checked against
  macondo on every load since November).
- **A move, a challenge, or a timeout's pass** is decided by xwordgame, with
  what phase 1 built and its shadow checked on real traffic: `MoveFromClient`
  or `MoveFromMacondo` (bots), `ApplyMove`, `PositionBeforeLastPlay` and
  `AdjudicateChallenge`, `ApplyTimeout`, and the emitters (`MoveEvents`,
  `ChallengeEvents`, `ReturnedTiles`). Its events are appended to the history
  and the turn rows, and macondo's game is rebuilt from the history, so the
  rest of the move (events to clients, endings, ratings, stats) runs as it
  does today.
- **Endings** (time penalties, the final result, resignations, timeouts,
  aborts) stay liwords code writing the history, as today.
- **Refusals** are shown to players as written, so xwordgame refuses in
  macondo's words (`InvalidWordsError` lists the words exactly as macondo
  does; the invalid-word-play tooling searches for that text).
- **Rollback** is turning the flag off: both engines read and write the same
  events, so a game can switch engines between moves.

## Safety

- **xwordgame serves only a position it can vouch for.** On load, a game it
  is to decide gets its position rebuilt from its turn rows, read in the same
  statement as its games row, and compared field by field with macondo's
  game rebuilt from the history (the load shadow's comparison). If the rows
  don't account for every event, the rules don't load, or the two disagree,
  macondo decides that move instead, and `referee-load-fallback` says why.
  Games already under way when dual-write began fall back this way, game
  after game, until they end.
- **Every move xwordgame serves is checked.** After its events go into the
  history, macondo's copy is rebuilt from them and compared with xwordgame's
  position. Any disagreement is logged as `referee-serve-divergence`. Nothing
  is undone (both were built from the same events, so it would be a rebuild
  bug, not a bad move), but it should never appear.
- **The phase 1 shadow** keeps comparing every move macondo still decides,
  and every game's ending. It skips moves xwordgame decides: macondo decides
  nothing there to compare with.

## Flag

`XWORDGAME_REFEREE`: `off` (default), `realtime`, or `all`. Real-time games
first: a bad real-time game is over in twenty minutes, a bad correspondence
game carries a broken position for weeks. The phase 1 shadow keeps running
for games macondo still decides.

## Rollout

1. Deploy with `XWORDGAME_REFEREE` unset (off): nothing changes.
2. Check the data directory (below), then set `XWORDGAME_REFEREE=realtime`.
3. Watch: `referee-load-fallback` (each with its reason; games older than
   dual-write are expected), `referee-serve-divergence` (should be none),
   refused-move and `invalid-word-play` rates, `archive-verify-mismatch` at
   archival, and the shadow summary for the games macondo still decides.
4. After a quiet stretch, `XWORDGAME_REFEREE=all`.

Rollback is setting it back to `off`.

## Before deploying

- **The lexicon files.** xwordgame reads each lexicon's `.kwg`, and `.kad`
  for WordSmog, from the data directory. macondo downloads missing files, and
  xwordgame doesn't: check that the API's data directory has every lexicon in
  use, both files.
- **The corpus tests** (`XWORDGAME_CORPUS`) against a fresh production
  export.
- **The phase 1 bar:** no mismatches for a week including a weekend, across
  real challenges of each rule in use.

## The PRs

1. **Preparation, no change in behavior.** xwordgame refuses in macondo's
   words; an empty turn row is an error; the shadow counts by variant, so
   WordSmog and ZOMGWords (`classic_super`) have their own numbers.
2. **The switch,** behind `XWORDGAME_REFEREE`. The gameplay tests run once
   with each engine and the same assertions (CI runs them a second time with
   `TEST_XWORDGAME_REFEREE=all`); with xwordgame deciding they cover plays,
   passes, exchanges, challenges under every rule both ways, and a timeout
   after the opponent went out.

## Not needed

- **Widening the WordSmog differential** (#2037). Random tiles are rarely
  anagrams of words, so the synthetic test lands few WordSmog plays; the
  shadow now checks real WordSmog games, counted on their own lines.

## Before phase 3: stats to ClickHouse

Phase 3 stops writing the `history` bytea. Game stats must move to ClickHouse
first (#2172, the stats redesign plan): backfilling them afterwards would
mean reading every game's history from the S3 archives instead of the bytea
in Postgres.
