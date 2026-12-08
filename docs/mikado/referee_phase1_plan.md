# Referee phase 1: xwordgame decides live moves alongside macondo

Status: approved 2026-12-01, with the decisions below. PR 1 merged (#2406); PR 2 is #2407.

Phase 1 of "After the split" in `pr1975_split.md`; the work items are in #2037.
macondo keeps deciding and serving every move. Behind `SHADOW_REFEREE`,
xwordgame decides the same move in the background, and every disagreement is
logged. Phase 2 (xwordgame serves) starts only after this has been quiet for a
week including a weekend, across real challenges under each rule in use.

## What gets compared

For every move liwords applies, with the flag on:

1. **Accept or reject.** Both engines accept the move, or both reject it. A
   rejection is compared by kind (invalid words, illegal placement, tiles not
   on rack, wrong player), not by message.
2. **The events.** The events macondo appended to the history, field by field,
   against the events xwordgame's result turns into: type, cumulative score,
   rack, position, direction, played tiles, score, bonus, words formed, lost
   score, end-rack points, and the history's `PlayState`, `FinalScores` and
   `Winner` when the move ends the game.
3. **The position.** `xwordbridge.StateFromGame` of macondo's game after the
   move, against xwordgame's state, with `CompareStates`.

Any difference logs one `referee-shadow-mismatch` line naming the game, the
move, and every field that differed, and increments a counter. Agreements
count too, per move kind and challenge rule, so "zero mismatches" can be read
against how many challenges, timeouts and endings were actually checked.

## Design

### The input is the live game, not the turns table

The shadow takes its "before" position from the game in memory
(`StateFromGame(&entGame.Game)`, taken synchronously before macondo applies the
move), not from `StateFromTurns`.

- **Mismatches point at the referee.** Loading from turns is already checked
  by `SHADOW_TURNS_LOAD`. Mixing the two would make every mismatch ambiguous.
- **No database read,** so no extra load and no race with the next move. The
  existing turns shadow had to work around exactly that race.
- **Phase 2 swaps the input** to `StateFromTurns`, which by then has its own
  week of clean shadows.

The one exception is a challenge, which needs the position *before* the
challenged play (below).

### Drawn tiles: compared around the draw

macondo and xwordgame draw replacement tiles with different random sources, so
their racks after a play will almost never match. The shadow checks that
xwordgame drew the same *number* of tiles and that macondo's drawn tiles were
in the bag before the move, then sets xwordgame's rack and bag to macondo's
before comparing the rest.

(Rejected: scripting xwordgame's `Rand` to pick macondo's tiles. `Rand` is only
`IntN(n)`, so the shadow would have to know the bag's walk order, and forcing
the tiles proves nothing more about the move.)

### WordSmog: a `.kad` lexicon of our own

In WordSmog a play is valid when some anagram of each word is a word.
xwordgame asks its `Lexicon` for `HasAnagram`; word-golib's `kwg.Lexicon`
answers by searching the `.kwg` for an arrangement, while macondo reads the
lexicon's `.kad`, a graph of sorted letters where the check is one walk. The
two files are built separately and can disagree.

liwords gets its own `.kad` lexicon (word-golib's `kwg` only, no macondo):
load the file through word-golib's cache, tally the letters, and walk them in
order from the root at node 0's arc. It is checked against the `.kwg`
anagrammer over every word of a lexicon, and the shadow hands it to xwordgame
for WordSmog games, so WordSmog is compared in phase 1 like everything else.

### Challenges need the position before the challenged play

#2037's first item. The replay already computes it (`prev` in `replay.go`) but
`StateFromTurns` doesn't return it. For the shadow, replay the *in-memory*
history up to the challenged play with `ReplayHistory`, which needs no database
read. Then correct the racks before restoring it:

- the challenger keeps their current rack (a phony doesn't change it);
- the challengee gets back the rack recorded in their placement event;
- the bag is recomputed from the tiles that are left.

Phase 2 needs the same function fed from `StateFromTurns`, so it lives next to
the replay, not in the shadow.

### The event emitter is the permanent part

Turning `ApplyResult` into macondo-style `GameEvent`s is what phase 2 writes
to `game_turns` and to the history. It belongs with the turns read path
(`ReplayHistory`, `DecodeTurn`, `MoveFromEvent`), which phase 3 moves into
xwordgame or a storage package. Put it in `pkg/xwordbridge/emit.go` for now,
with a header saying it's permanent, unlike `StateFromGame`, `Compare` and
`quirks.go`.

### Where it hooks in

- `PlayMove` (`pkg/gameplay/game.go`): tile plays, passes and exchanges, for
  players and bots alike (`goHandleBotMove` calls `PlayMove`).
- `handleChallenge`: challenges, the phony's return, challenge bonuses, and
  the turn lost on an unsuccessful challenge.
- `TimedOut`: timeouts, including the one while waiting for the final pass.
- The end of a game: end-rack points or penalties, the overtime penalty
  (10 × max overtime), and the winner recomputed after penalties.
- **Rejected moves:** where `PlayMove` returns the `ValidateMove` error, the
  shadow still runs and compares the rejection.

Each hook snapshots what it needs on the caller's goroutine and hands it to a
background goroutine, like `SpawnShadowCompare` does.

### Shadows must never take the API down

A panic in any goroutine kills the whole process, and the background
goroutines in `pkg/stores/game` didn't recover: `shadowCompareTurns`
(`db.go`), the load shadow's `work`, and the archive upload in `s3.go`, all
running in production. (Socket message handlers recover, in
`bus.recoverToError`; these goroutines are outside them.) The first PR adds
`safego.Go`, which recovers, logs the panic with the game ID and stack, and
counts it, and uses it for all three. The referee shadow uses it from the
start.

## The PRs, in order

Three PRs. The shadows already running replay recorded moves with the word
check off and the racks taken from the record, so they prove xwordgame reaches
macondo's positions; none of them has xwordgame *decide* anything. What is
missing is the code that has it decide -- move parsing, the emitter, the
position before a live challenge -- and the hooks.

1. **`safego` for the existing shadows and the archive goroutine.** Small, and
   worth having whether or not phase 1 goes ahead.
2. **The groundwork, with no change to what production does.** Library code
   and tests:
   - **Rules fixes from #2037** that would otherwise drown the comparison:
     liwords never sends an exchange of zero tiles; a range check on tile
     codes (an undesignated blank, or one outside the alphabet);
     `ApplyTimeout` treats a timeout while waiting for the final pass as an
     automatic pass, not a forfeit, and requires the timed-out player to be on
     turn; and `RulesFor` can be told a lexicon is required, so live callers
     fail instead of rejecting every play.
   - **Client move parsing:** a `ClientGameplayEvent` to an `xwordgame.Move`,
     replacing `CreateAndScorePlacementMove` for the shadow, including
     spelled-out letters on occupied squares turned into play-through markers.
     Tested against macondo's parsing on the same events.
   - **The `.kad` lexicon** for WordSmog (above).
   - **The event emitter,** with the parity differential
     (`TestStateMachineParityAgainstMacondo`) extended to compare decisions and
     events, not just positions: rejections, challenges under all six rules
     (including plays that go out and triple challenges), timeouts, and
     endings. This closes the gap in #2037: challenge decisions have never
     been compared against macondo's.
   - **The position before a challenged play,** from the in-memory history.
   What PR 2 built, for PR 3 to call: `kad.Get` (via `RulesForLive`),
   `MoveFromClient`, `MoveEvents`, `ChallengeEvents`, `TimePenaltyEvent`,
   `FinalResult`, `PositionBeforeLastPlay`, `ReturnedTiles` and `AdoptDraw`
   (compare around the draw, including an ending a draw fed into), all in
   `pkg/xwordbridge`. Its differentials have both engines decide every move
   and challenge and compare the events: 3,938 moves across thirteen
   configurations and 3,408 challenges under every rule, all identical. The
   void configurations still land few plays from random tiles, so most of
   the accept side under void will first be seen on real traffic.
3. **The shadow itself,** behind `SHADOW_REFEREE`, for every move kind at
   once: tile plays, passes, exchanges, rejections, challenges (with returned
   tiles for `ServerChallengeResultEvent`), timeouts, the overtime penalty,
   end-rack points and penalties, the winner after penalties, and WordSmog.
   **Deploy and turn it on here;** the week-long bar starts then.

## Left out of phase 1

- **Downloading a `.kad`.** In production macondo downloads a lexicon's
  `.kad` when it builds a WordSmog game's rules, before any move, so the file
  is on disk whenever the shadow reads it; `kad.Get` only reads. No download
  is planned: the API has the data directory, which is checked before phase 2
  deploys (`referee_phase2_plan.md`).

- **Everything in #2037's phase 2 and 3 lists:** `InvalidWordsError` listing
  the words, empty-row decoding, dealing new games, moving the protos.

## Decisions (2026-12-01)

- Drawn tiles are compared around the draw, not scripted.
- WordSmog is in phase 1, through liwords' own `.kad` lexicon, not macondo's.
- Three PRs instead of seven; `SHADOW_REFEREE` goes on once, with every move
  kind covered.
