-- The single write path for a live game's row.
--
-- A game gets its row when it is created (Create) and keeps it, updated by
-- every save (Set), until it ends. The games that were already live when the
-- table was introduced got theirs from `cmd/backfill-ongoing-games`, which
-- goes through this same query under the game's lock.
--
-- The rules and player columns are immutable, so ON CONFLICT deliberately does
-- not rewrite them -- if they ever disagreed with the row that exists, the
-- existing row is the one the game has actually been played under. The
-- tournament and league columns are not immutable in the same way: they can be
-- filled in after Create (see below).
--
-- Every write to a live game's games row must go through DBStore.Set, which
-- calls this in the same transaction. A query that updates games directly
-- leaves this row behind, and the listings read this row. The one exception,
-- AddTimeBank*, updates both tables in one statement.
--
-- No position is stored here. play_state and on_turn are denormalized for the
-- listings and are derived from the event log on load, never read back into a
-- game.
-- name: UpsertOngoingGame :exec
INSERT INTO ongoing_games (
    game_uuid, play_state, on_turn,
    lexicon, letter_distribution, board_layout, variant, challenge_rule,
    player0_id, player1_id,
    timers, meta_events, ready_flag, started,
    game_mode, game_type, tournament_id,
    league_id, season_id, league_division_id,
    score0, score1, tiles_played0, tiles_played1, tiles_unplayed,
    player0_rating, player0_provisional, player1_rating, player1_provisional,
    created_at, updated_at
) VALUES (
    @game_uuid, @play_state, @on_turn,
    @lexicon, @letter_distribution, @board_layout, @variant, @challenge_rule,
    @player0_id, @player1_id,
    @timers, @meta_events,
    -- Readiness is copied from the games row on insert, so a game whose row is
    -- created after a player has readied (the backfill, or the first save
    -- after the flag goes on) does not lose that player's bit. From then on
    -- SetReady writes both.
    COALESCE((SELECT g.ready_flag FROM games g WHERE g.uuid = @game_uuid), 0),
    @started,
    @game_mode, @game_type, @tournament_id,
    @league_id, @season_id, @league_division_id,
    @score0, @score1, @tiles_played0, @tiles_played1, @tiles_unplayed,
    @player0_rating, @player0_provisional, @player1_rating, @player1_provisional,
    now(), now()
)
ON CONFLICT (game_uuid) DO UPDATE SET
    play_state = EXCLUDED.play_state,
    -- The game's progress, as of this save (ongoingParams).
    score0 = EXCLUDED.score0,
    score1 = EXCLUDED.score1,
    tiles_played0 = EXCLUDED.tiles_played0,
    tiles_played1 = EXCLUDED.tiles_played1,
    tiles_unplayed = EXCLUDED.tiles_unplayed,
    -- The ratings are the game's from when it was made: kept, but filled in
    -- for a row made before they were.
    player0_provisional = CASE WHEN ongoing_games.player0_rating IS NULL
        THEN EXCLUDED.player0_provisional ELSE ongoing_games.player0_provisional END,
    player0_rating = COALESCE(ongoing_games.player0_rating, EXCLUDED.player0_rating),
    player1_provisional = CASE WHEN ongoing_games.player1_rating IS NULL
        THEN EXCLUDED.player1_provisional ELSE ongoing_games.player1_provisional END,
    player1_rating = COALESCE(ongoing_games.player1_rating, EXCLUDED.player1_rating),
    on_turn = EXCLUDED.on_turn,
    timers = EXCLUDED.timers,
    meta_events = EXCLUDED.meta_events,
    -- ready_flag is deliberately NOT updated here. It is owned by
    -- SetOngoingGameReady, which ORs one bit per player into it, and a save
    -- landing between the two players readying would otherwise wipe the first
    -- one and make them ready up again (the bug games.ready_flag had until
    -- UpdateGame stopped writing it). The value in the INSERT above therefore
    -- applies only when the row is first created.
    started = EXCLUDED.started,
    -- Filled in, never rewritten. Create writes the row as soon as the game
    -- exists, and season start tags a game with its league only after that,
    -- before the StartGame save. Without this the row would keep NULLs and the
    -- game would be missing from every league listing until it ended.
    tournament_id = COALESCE(ongoing_games.tournament_id, EXCLUDED.tournament_id),
    league_id = COALESCE(ongoing_games.league_id, EXCLUDED.league_id),
    season_id = COALESCE(ongoing_games.season_id, EXCLUDED.season_id),
    league_division_id = COALESCE(ongoing_games.league_division_id, EXCLUDED.league_division_id),
    updated_at = now();

-- name: GetOngoingGame :one
SELECT * FROM ongoing_games WHERE game_uuid = @game_uuid;

-- name: SetOngoingGameReady :one
-- Mirrors games.SetReady: a re-ready is a no-op on the bits, not a miss, so
-- the row stays in step with games.ready_flag. No rows means the game has no
-- ongoing row (yet), which the caller ignores.
UPDATE ongoing_games
SET ready_flag = ready_flag | (1 << @player_idx::integer),
    updated_at = now()
WHERE game_uuid = @game_uuid
RETURNING ready_flag;

-- Removing the row is how a game stops being ongoing. Called in the same
-- transaction that records the outcome on `games` and `game_players`.
-- name: DeleteOngoingGame :exec
DELETE FROM ongoing_games WHERE game_uuid = @game_uuid;

-- name: QueueFinishedGame :exec
-- A game that just ended, for the finished-games job (pkg/finishedgames): in
-- the transaction that ends it. Not once it's archived: saving a game the
-- job is done with doesn't queue it again.
INSERT INTO finished_games (game_uuid)
SELECT @game_uuid::text
 WHERE NOT EXISTS (SELECT 1 FROM games g WHERE g.uuid = @game_uuid AND g.history_s3_key IS NOT NULL)
ON CONFLICT (game_uuid) DO NOTHING;

-- name: CountOngoingGames :one
SELECT COUNT(*)::int FROM ongoing_games;

-- name: ListLiveGamesWithoutOngoingRow :many
-- For the backfill: games that are still being played and have no row. Not
-- annotated games (type 1), which are never saved through Set.
SELECT g.uuid::text AS uuid
FROM games g
WHERE g.game_end_reason = 0
    AND g.type IS DISTINCT FROM 1
    AND NOT EXISTS (SELECT 1 FROM ongoing_games o WHERE o.game_uuid = g.uuid)
ORDER BY g.id;

-- The active-game listings. ongoing_games picks the games; the columns still
-- come from games, joined on its unique uuid index. (They used to filter games
-- by game_end_reason = 0, walking an index over 12M rows full of dead entries
-- for a few thousand live games.)
--
-- Filters use the ongoing_games columns: game_mode for
-- game_request->>'game_mode', on_turn for player_on_turn, and tournament_id,
-- league_id and the player ids. Annotated games never get a row; none is live
-- in production, so the listings lose nothing.

-- name: ListActiveGames :many
SELECT u0.uuid AS player0_uuid, u0.username AS player0_username, COALESCE(u0.internal_bot, false)::boolean AS player0_bot,
    COALESCE(o.player0_rating::text || CASE WHEN o.player0_provisional THEN '?' ELSE '' END, '')::text AS player0_rating,
    u1.uuid AS player1_uuid, u1.username AS player1_username, COALESCE(u1.internal_bot, false)::boolean AS player1_bot,
    COALESCE(o.player1_rating::text || CASE WHEN o.player1_provisional THEN '?' ELSE '' END, '')::text AS player1_rating,
    g.uuid, g.started, g.tournament_data, g.game_request, g.player_on_turn, g.league_id, g.season_id, g.league_division_id
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
JOIN users u0 ON u0.id = o.player0_id
JOIN users u1 ON u1.id = o.player1_id
WHERE o.game_mode != 1 -- Exclude CORRESPONDENCE games
ORDER BY g.id;

-- name: ListActiveRealTimeGamesForAdjudication :many
SELECT g.uuid, g.started, g.player_on_turn, g.timers, g.game_request, g.type, g.created_at, g.tournament_id,
    u0.uuid AS player0_uuid, u1.uuid AS player1_uuid
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
JOIN users u0 ON u0.id = o.player0_id
JOIN users u1 ON u1.id = o.player1_id
WHERE o.game_mode != 1 -- Exclude CORRESPONDENCE games
ORDER BY g.id;

-- name: ListActiveTournamentGames :many
SELECT u0.uuid AS player0_uuid, u0.username AS player0_username, COALESCE(u0.internal_bot, false)::boolean AS player0_bot,
    COALESCE(o.player0_rating::text || CASE WHEN o.player0_provisional THEN '?' ELSE '' END, '')::text AS player0_rating,
    u1.uuid AS player1_uuid, u1.username AS player1_username, COALESCE(u1.internal_bot, false)::boolean AS player1_bot,
    COALESCE(o.player1_rating::text || CASE WHEN o.player1_provisional THEN '?' ELSE '' END, '')::text AS player1_rating,
    g.uuid, g.started, g.tournament_data, g.game_request, g.player_on_turn, g.league_id, g.season_id, g.league_division_id
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
JOIN users u0 ON u0.id = o.player0_id
JOIN users u1 ON u1.id = o.player1_id
WHERE o.tournament_id = @tournament_id::text
    AND o.game_mode != 1 -- Exclude CORRESPONDENCE games
ORDER BY g.id;

-- name: ListActiveCorrespondenceGames :many
SELECT u0.uuid AS player0_uuid, u0.username AS player0_username, COALESCE(u0.internal_bot, false)::boolean AS player0_bot,
    COALESCE(o.player0_rating::text || CASE WHEN o.player0_provisional THEN '?' ELSE '' END, '')::text AS player0_rating,
    u1.uuid AS player1_uuid, u1.username AS player1_username, COALESCE(u1.internal_bot, false)::boolean AS player1_bot,
    COALESCE(o.player1_rating::text || CASE WHEN o.player1_provisional THEN '?' ELSE '' END, '')::text AS player1_rating,
    g.uuid, g.started, g.tournament_data, g.game_request, g.player_on_turn, g.timers, g.type, g.updated_at, g.league_id, g.season_id, g.league_division_id,
    COALESCE(l.slug, '')::text AS league_slug
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
JOIN users u0 ON u0.id = o.player0_id
JOIN users u1 ON u1.id = o.player1_id
LEFT JOIN leagues l ON l.uuid = g.league_id
WHERE o.game_mode = 1 -- Only CORRESPONDENCE games
ORDER BY g.id;

-- name: ListActiveCorrespondenceGamesForUser :many
-- Scores come from the ongoing row; its turn rows only for a game whose row
-- doesn't have them yet.
SELECT u0.uuid AS player0_uuid, u0.username AS player0_username, COALESCE(u0.internal_bot, false)::boolean AS player0_bot,
    COALESCE(o.player0_rating::text || CASE WHEN o.player0_provisional THEN '?' ELSE '' END, '')::text AS player0_rating,
    u1.uuid AS player1_uuid, u1.username AS player1_username, COALESCE(u1.internal_bot, false)::boolean AS player1_bot,
    COALESCE(o.player1_rating::text || CASE WHEN o.player1_provisional THEN '?' ELSE '' END, '')::text AS player1_rating,
    g.uuid, g.started, g.tournament_data, g.game_request, g.player_on_turn, g.timers, g.updated_at, g.league_id, g.season_id, g.league_division_id,
    o.score0, o.score1,
    (CASE WHEN o.score0 IS NULL THEN (SELECT array_agg(COALESCE(t.event_bin, convert_to(t.event::text, 'UTF8')) ORDER BY t.turn_idx) FROM game_turns t WHERE t.game_uuid = g.uuid) END)::bytea[] AS turn_events,
    COALESCE(l.slug, '')::text AS league_slug
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
JOIN users u0 ON u0.id = o.player0_id
JOIN users u1 ON u1.id = o.player1_id
LEFT JOIN leagues l ON l.uuid = g.league_id
WHERE o.game_mode = 1 -- Only CORRESPONDENCE games
    AND (
        o.player0_id = (SELECT id FROM users WHERE uuid = @user_uuid::text)
        OR o.player1_id = (SELECT id FROM users WHERE uuid = @user_uuid::text)
    )
ORDER BY g.id;

-- name: ListActiveCorrespondenceGamesForUserAndLeague :many
SELECT u0.uuid AS player0_uuid, u0.username AS player0_username, COALESCE(u0.internal_bot, false)::boolean AS player0_bot,
    COALESCE(o.player0_rating::text || CASE WHEN o.player0_provisional THEN '?' ELSE '' END, '')::text AS player0_rating,
    u1.uuid AS player1_uuid, u1.username AS player1_username, COALESCE(u1.internal_bot, false)::boolean AS player1_bot,
    COALESCE(o.player1_rating::text || CASE WHEN o.player1_provisional THEN '?' ELSE '' END, '')::text AS player1_rating,
    g.uuid, g.started, g.tournament_data, g.game_request, g.player_on_turn, g.timers, g.updated_at, g.league_id, g.season_id, g.league_division_id,
    o.score0, o.score1,
    (CASE WHEN o.score0 IS NULL THEN (SELECT array_agg(COALESCE(t.event_bin, convert_to(t.event::text, 'UTF8')) ORDER BY t.turn_idx) FROM game_turns t WHERE t.game_uuid = g.uuid) END)::bytea[] AS turn_events
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
JOIN users u0 ON u0.id = o.player0_id
JOIN users u1 ON u1.id = o.player1_id
WHERE o.league_id = @league_id::uuid
    AND o.game_mode = 1 -- Only CORRESPONDENCE games
    AND (
        o.player0_id = (SELECT id FROM users WHERE uuid = @user_uuid::text)
        OR o.player1_id = (SELECT id FROM users WHERE uuid = @user_uuid::text)
    )
ORDER BY g.id;

-- name: CountActiveCorrespondenceGames :one
SELECT COUNT(*)::int
FROM ongoing_games
WHERE game_mode = 1; -- Only CORRESPONDENCE games

-- name: ListActiveCorrespondenceGamesWithBotOnTurn :many
SELECT g.uuid
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
WHERE o.game_mode = 1 -- Only CORRESPONDENCE games
    AND o.on_turn IS NOT NULL
    AND EXISTS (
        SELECT 1 FROM users u
        WHERE u.id = CASE WHEN o.on_turn = 0 THEN o.player0_id ELSE o.player1_id END
            AND u.internal_bot = true AND lower(u.username) != 'bestbot'
    )
ORDER BY g.id;

-- name: ListActiveRealtimeGamesWithBotOnTurn :many
SELECT g.uuid
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
WHERE o.game_mode != 1 -- Exclude CORRESPONDENCE games
    AND o.on_turn IS NOT NULL
    AND EXISTS (
        SELECT 1 FROM users u
        WHERE u.id = CASE WHEN o.on_turn = 0 THEN o.player0_id ELSE o.player1_id END
            AND u.internal_bot = true AND lower(u.username) != 'bestbot'
    )
ORDER BY g.id;

-- name: ListCorrespondenceTimeoutCandidates :many
-- The correspondence games whose player on turn may have run out of time at
-- now_ms, decided from ongoing_games alone; games is read only for the rows
-- that pass. Same columns as ListActiveCorrespondenceGames, so its rows
-- convert to that query's row type.
--
-- This must never miss a game that Timers.RanOut would time out; an extra
-- candidate only costs the adjudicator a RanOut call (and TimedOut checks
-- again on the loaded game). So anything it cannot judge is a candidate:
--   * timers without "inc" (written before the field, until the next save);
--   * timers not reset-to-increment (none in production; the other RanOut
--     branch, left to Go).
-- Otherwise RanOut times the player out when the turn has exceeded the
-- increment by more than their bank: deficit > bank, a missing bank counting
-- as 0 (then any positive deficit). That is RanOut exactly, boundary included.
SELECT u0.uuid AS player0_uuid, u0.username AS player0_username, COALESCE(u0.internal_bot, false)::boolean AS player0_bot,
    COALESCE(o.player0_rating::text || CASE WHEN o.player0_provisional THEN '?' ELSE '' END, '')::text AS player0_rating,
    u1.uuid AS player1_uuid, u1.username AS player1_username, COALESCE(u1.internal_bot, false)::boolean AS player1_bot,
    COALESCE(o.player1_rating::text || CASE WHEN o.player1_provisional THEN '?' ELSE '' END, '')::text AS player1_rating,
    g.uuid, g.started, g.tournament_data, g.game_request, g.player_on_turn, g.timers, g.type, g.updated_at, g.league_id, g.season_id, g.league_division_id,
    COALESCE(l.slug, '')::text AS league_slug
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
JOIN users u0 ON u0.id = o.player0_id
JOIN users u1 ON u1.id = o.player1_id
LEFT JOIN leagues l ON l.uuid = g.league_id
WHERE o.game_mode = 1 -- Only CORRESPONDENCE games
    AND o.started
    AND o.on_turn IS NOT NULL
    AND (
        o.timers->'inc' IS NULL
        OR NOT COALESCE((o.timers->>'rtiat')::boolean, false)
        -- now - lu - inc*1000 > bank, rearranged so the parameter stands alone
        OR (o.timers->>'lu')::bigint + (o.timers->>'inc')::bigint * 1000
            + COALESCE((o.timers->'tb'->>(o.on_turn::int))::bigint, 0)
            < sqlc.arg(now_ms)::bigint
    )
ORDER BY g.id;

-- name: ClaimStaleBotTurns :many
-- The games where a bot has been on turn, with nothing saved, for longer than
-- @stale_seconds (@bestbot_stale_seconds for BestBot, whose simming moves take
-- longer): its move request or its answer was probably lost. Each game
-- returned is claimed by bumping updated_at, so it comes back no sooner than
-- its threshold from now, however often this runs.
UPDATE ongoing_games o
SET updated_at = now()
WHERE o.started
    AND o.on_turn IS NOT NULL
    AND o.updated_at < now() - make_interval(secs => LEAST(@stale_seconds::float8, @bestbot_stale_seconds::float8))
    AND EXISTS (
        SELECT 1 FROM users u
        WHERE u.id = CASE WHEN o.on_turn = 0 THEN o.player0_id ELSE o.player1_id END
            AND u.internal_bot = true
            AND o.updated_at < now() - make_interval(secs =>
                CASE WHEN lower(u.username) = 'bestbot'
                    THEN @bestbot_stale_seconds::float8
                    ELSE @stale_seconds::float8 END)
    )
RETURNING o.game_uuid;

-- name: ListStartedRealtimeGamePlayers :many
-- The players of the started real-time games, for rebuilding the active-game
-- presence entries (pkg/bus, ReconcileActiveGames).
SELECT o.game_uuid,
       u0.uuid AS player0_uuid, u0.username AS player0_username,
       u1.uuid AS player1_uuid, u1.username AS player1_username
FROM ongoing_games o
JOIN users u0 ON u0.id = o.player0_id
JOIN users u1 ON u1.id = o.player1_id
WHERE o.game_mode != 1 -- Exclude CORRESPONDENCE games
  AND o.started;

-- name: ListOngoingWithoutProgress :many
-- Live games whose ongoing row has no progress yet, with their turn rows, for
-- cmd/fill-ongoing-progress.
SELECT o.game_uuid, o.letter_distribution,
    (SELECT array_agg(COALESCE(t.event_bin, convert_to(t.event::text, 'UTF8')) ORDER BY t.turn_idx)
       FROM game_turns t WHERE t.game_uuid = o.game_uuid)::bytea[] AS turn_events
FROM ongoing_games o
WHERE o.score0 IS NULL AND o.game_uuid > @after::text
ORDER BY o.game_uuid
LIMIT @max_games;

-- name: SetOngoingProgress :execrows
-- Only a row still without progress: a save since the turn rows were read
-- wrote its own, which is newer.
UPDATE ongoing_games SET score0 = @score0, score1 = @score1, tiles_played0 = @tiles_played0,
    tiles_played1 = @tiles_played1, tiles_unplayed = @tiles_unplayed
WHERE game_uuid = @game_uuid AND score0 IS NULL;
