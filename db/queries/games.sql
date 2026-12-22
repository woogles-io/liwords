-- name: GetGame :one
SELECT
    id, created_at, updated_at, deleted_at, uuid,
    player0_id, player1_id, timers, started, game_end_reason,
    winner_idx, loser_idx, history, stats, quickdata,
    tournament_data, tournament_id, ready_flag, meta_events, type,
    game_request, player_on_turn, league_id, season_id, league_division_id,
    history_s3_key, last_known_racks
FROM games
WHERE uuid = @uuid; -- this is not even a uuid, sigh.

-- Load a game and its event log in a single snapshot.
--
-- Two separate queries cannot do this. Under READ COMMITTED each statement
-- takes its own snapshot, and pgxpool may even run them on different
-- connections, so a load can read the games row from before a move committed
-- and the turn rows from after it. That leaves the board one move ahead of
-- last_known_racks, and the bag -- distribution minus board minus racks -- comes
-- out wrong. A single statement runs against a single snapshot, which is the
-- guarantee we need; a REPEATABLE READ transaction would give the same thing
-- for four round trips instead of one (measured: 1300 us/load against 468).
--
-- NOT STANDARD SQL -- two things to know:
--
--  * the correlated subquery returns the whole log as one jsonb[] rather than
--    as N rows, so the games row and its events arrive together in one row.
--  * `CASE WHEN @with_turns THEN (...) END` skips the aggregate entirely when
--    the caller does not want the log. Postgres does not evaluate an untaken
--    CASE branch, so a plain game load costs what GetGame costs. turn_events
--    is NULL in that case, which is distinguishable from a game with no events
--    only by the flag the caller passed -- so do not read turn_events unless
--    with_turns was true.
-- name: GetGameWithTurns :one
SELECT
    g.id, g.created_at, g.updated_at, g.deleted_at, g.uuid,
    g.player0_id, g.player1_id, g.timers, g.started, g.game_end_reason,
    g.winner_idx, g.loser_idx, g.history, g.stats, g.quickdata,
    g.tournament_data, g.tournament_id, g.ready_flag, g.meta_events, g.type,
    g.game_request, g.player_on_turn, g.league_id, g.season_id, g.league_division_id,
    g.history_s3_key, g.last_known_racks,
    -- A live game's meta events are kept in its ongoing_games row only. NULL
    -- for a game with no row (a finished one), which keeps the games copy.
    og.meta_events AS ongoing_meta_events,
    -- The players' ratings when the game was made, for a live one. Until
    -- every server writes them (quickdata goes in the next step), a game made
    -- by one still on the old version has them only in its quickdata.
    COALESCE(og.player0_rating::text || CASE WHEN og.player0_provisional THEN '?' ELSE '' END,
        g.quickdata->'pi'->0->>'rating', '')::text AS player0_start_rating,
    COALESCE(og.player1_rating::text || CASE WHEN og.player1_provisional THEN '?' ELSE '' END,
        g.quickdata->'pi'->1->>'rating', '')::text AS player1_start_rating,
    -- The players, for the history of a game loaded from its turn rows (live,
    -- or finished and not archived yet; livehistory.go): names as they are
    -- now, as in every game list.
    u0.username AS player0_username, u0.uuid AS player0_uuid,
    u1.username AS player1_username, u1.uuid AS player1_uuid,
    pr0.first_name AS player0_first_name, pr0.last_name AS player0_last_name,
    pr0.birth_date AS player0_birth_date,
    pr1.first_name AS player1_first_name, pr1.last_name AS player1_last_name,
    pr1.birth_date AS player1_birth_date,
    CASE WHEN @with_turns::boolean THEN (
        -- Binary when the row has it; see GetGameTurns.
        SELECT array_agg(COALESCE(t.event_bin, convert_to(t.event::text, 'UTF8')) ORDER BY t.turn_idx)
        FROM game_turns t
        WHERE t.game_uuid = g.uuid
    ) END::bytea[] AS turn_events
FROM games g
LEFT JOIN ongoing_games og ON og.game_uuid = g.uuid
LEFT JOIN users u0 ON u0.id = g.player0_id
LEFT JOIN users u1 ON u1.id = g.player1_id
LEFT JOIN profiles pr0 ON pr0.user_id = g.player0_id
LEFT JOIN profiles pr1 ON pr1.user_id = g.player1_id
WHERE g.uuid = @uuid;

-- name: GetGameOwner :one
SELECT
    agm.creator_uuid,
    u.username
FROM annotated_game_metadata agm
JOIN users u ON agm.creator_uuid = u.uuid
WHERE agm.game_uuid = @game_uuid;

-- name: GetUserUUIDByUsername :one
SELECT uuid FROM users WHERE lower(username) = lower(@username);

-- name: GetLatestAnnotatedGameForUsername :one
SELECT agm.game_uuid, agm.creator_uuid
FROM annotated_game_metadata agm
JOIN games g ON g.uuid = agm.game_uuid
WHERE agm.creator_uuid = (SELECT uuid FROM users WHERE lower(username) = lower(@username))
ORDER BY g.updated_at DESC
LIMIT 1;

-- name: GetGameMetadata :one
-- The players in the history's order: a finished game's from game_players,
-- a live one's from the games row, with the ratings they had when it was made
-- (its ongoing row); an annotated game's from its document. A finished game
-- shows no rating.
SELECT
    g.id, g.uuid, g.type, g.player0_id, g.player1_id,
    g.timers, g.started, g.game_end_reason, g.winner_idx, g.loser_idx,
    g.tournament_data, g.tournament_id,
    g.created_at, g.updated_at, g.game_request,
    g.league_id, g.season_id, g.league_division_id,
    COALESCE(u0.uuid, gd.document->'players'->0->>'userId', '')::text AS player0_uuid,
    COALESCE(u0.username, gd.document->'players'->0->>'nickname', '')::text AS player0_username,
    COALESCE(u0.internal_bot, false)::boolean AS player0_bot,
    COALESCE(o.player0_rating::text || CASE WHEN o.player0_provisional THEN '?' ELSE '' END, '')::text AS player0_rating, gp0.score AS player0_score,
    COALESCE(u1.uuid, gd.document->'players'->1->>'userId', '')::text AS player1_uuid,
    COALESCE(u1.username, gd.document->'players'->1->>'nickname', '')::text AS player1_username,
    COALESCE(u1.internal_bot, false)::boolean AS player1_bot,
    COALESCE(o.player1_rating::text || CASE WHEN o.player1_provisional THEN '?' ELSE '' END, '')::text AS player1_rating, gp1.score AS player1_score
FROM games g
LEFT JOIN ongoing_games o ON o.game_uuid = g.uuid
LEFT JOIN game_players gp0 ON gp0.game_uuid = g.uuid AND gp0.player_index = 0
LEFT JOIN game_players gp1 ON gp1.game_uuid = g.uuid AND gp1.player_index = 1
LEFT JOIN users u0 ON u0.id = COALESCE(gp0.player_id, g.player0_id)
LEFT JOIN users u1 ON u1.id = COALESCE(gp1.player_id, g.player1_id)
LEFT JOIN game_documents gd ON g.type = 1 AND gd.game_id = g.uuid
WHERE g.uuid = @uuid;

-- name: GetRematchStreak :many
-- Two rows per game, newest game first. It reads only game_players and users:
-- streaks can run to hundreds of games, and reading each one's games row
-- (for quickdata) was slow whenever those rows weren't cached.
SELECT gp.game_uuid, gp.won, u.uuid AS user_uuid, u.username
FROM game_players gp
JOIN users u ON u.id = gp.player_id
WHERE gp.original_request_id = @original_request_id::text
  AND gp.game_end_reason NOT IN (0, 5, 7) -- NONE, ABORTED, CANCELLED
ORDER BY gp.created_at DESC, gp.game_uuid, gp.player_index;

-- name: GetLatestRematchGame :one
-- The most recent finished game in a rematch streak. MATERIALIZED keeps the
-- planner on the original_request_id index; otherwise it may walk the whole
-- created_at index backwards looking for the streak's newest game.
WITH streak AS MATERIALIZED (
  SELECT gp.game_uuid, gp.created_at
  FROM game_players gp
  WHERE gp.original_request_id = @original_request_id::text
    AND gp.game_end_reason NOT IN (0, 5, 7) -- NONE, ABORTED, CANCELLED
)
SELECT game_uuid FROM streak
ORDER BY created_at DESC
LIMIT 1;

-- name: GetRecentGamesByUserId :many
WITH recent_game_uuids AS (
  SELECT gp.game_uuid, gp.updated_at
  FROM game_players gp
  WHERE gp.player_id = @user_id
    AND gp.game_end_reason NOT IN (0, 5, 7)  -- NONE, ABORTED, CANCELLED
  ORDER BY gp.updated_at DESC
  LIMIT @num_games::integer
  OFFSET @offset_games::integer
)
SELECT g.id, g.uuid, g.type, g.player0_id, g.player1_id,
       g.timers, g.started, g.game_end_reason, g.winner_idx, g.loser_idx,
       COALESCE(u0.uuid, '')::text AS player0_uuid, COALESCE(u0.username, '')::text AS player0_username,
       COALESCE(u0.internal_bot, false)::boolean AS player0_bot, gp0.score AS player0_score,
       COALESCE(u1.uuid, '')::text AS player1_uuid, COALESCE(u1.username, '')::text AS player1_username,
       COALESCE(u1.internal_bot, false)::boolean AS player1_bot, gp1.score AS player1_score,
       g.tournament_data, g.created_at, g.updated_at,
       g.game_request, g.league_id, g.season_id, g.league_division_id,
       COALESCE(l.slug, '')::text AS league_slug,
       COALESCE(l.name, '')::text AS league_name,
       COALESCE(t.name, '')::text AS tournament_name,
       COALESCE(t.slug, '')::text AS tournament_slug
FROM recent_game_uuids rgu
JOIN games g ON rgu.game_uuid = g.uuid
LEFT JOIN game_players gp0 ON gp0.game_uuid = g.uuid AND gp0.player_index = 0
LEFT JOIN game_players gp1 ON gp1.game_uuid = g.uuid AND gp1.player_index = 1
LEFT JOIN users u0 ON u0.id = COALESCE(gp0.player_id, g.player0_id)
LEFT JOIN users u1 ON u1.id = COALESCE(gp1.player_id, g.player1_id)
LEFT JOIN leagues l ON l.uuid = g.league_id
LEFT JOIN tournaments t ON t.uuid = g.tournament_id
ORDER BY rgu.updated_at DESC;

-- name: GetGamePlayerUpdatedAt :one
-- Where one of the user's games sits in their history, for paging on from it.
SELECT updated_at FROM game_players
WHERE game_uuid = @game_uuid AND player_id = @user_id;

-- name: GetRecentGamesBefore :many
-- The user's games just older than (@before_time, @before_uuid) in
-- (updated_at, game_uuid) order, newest first: a page of the history found
-- by walking the (player_id, updated_at) index from that point, however deep.
WITH recent_game_uuids AS (
  SELECT gp.game_uuid, gp.updated_at
  FROM game_players gp
  WHERE gp.player_id = @user_id
    AND gp.game_end_reason NOT IN (0, 5, 7)  -- NONE, ABORTED, CANCELLED
    -- the plain bound lets the (player_id, updated_at) index start there;
    -- the row comparison then breaks ties on the same instant by game id.
    AND gp.updated_at <= @before_time::timestamptz
    AND (gp.updated_at, gp.game_uuid) < (@before_time::timestamptz, @before_uuid::text)
  ORDER BY gp.updated_at DESC, gp.game_uuid DESC
  LIMIT @num_games::integer
)
SELECT g.id, g.uuid, g.type, g.player0_id, g.player1_id,
       g.timers, g.started, g.game_end_reason, g.winner_idx, g.loser_idx,
       COALESCE(u0.uuid, '')::text AS player0_uuid, COALESCE(u0.username, '')::text AS player0_username,
       COALESCE(u0.internal_bot, false)::boolean AS player0_bot, gp0.score AS player0_score,
       COALESCE(u1.uuid, '')::text AS player1_uuid, COALESCE(u1.username, '')::text AS player1_username,
       COALESCE(u1.internal_bot, false)::boolean AS player1_bot, gp1.score AS player1_score,
       g.tournament_data, g.created_at, g.updated_at,
       g.game_request, g.league_id, g.season_id, g.league_division_id,
       COALESCE(l.slug, '')::text AS league_slug,
       COALESCE(l.name, '')::text AS league_name,
       COALESCE(t.name, '')::text AS tournament_name,
       COALESCE(t.slug, '')::text AS tournament_slug
FROM recent_game_uuids rgu
JOIN games g ON rgu.game_uuid = g.uuid
LEFT JOIN game_players gp0 ON gp0.game_uuid = g.uuid AND gp0.player_index = 0
LEFT JOIN game_players gp1 ON gp1.game_uuid = g.uuid AND gp1.player_index = 1
LEFT JOIN users u0 ON u0.id = COALESCE(gp0.player_id, g.player0_id)
LEFT JOIN users u1 ON u1.id = COALESCE(gp1.player_id, g.player1_id)
LEFT JOIN leagues l ON l.uuid = g.league_id
LEFT JOIN tournaments t ON t.uuid = g.tournament_id
ORDER BY rgu.updated_at DESC, rgu.game_uuid DESC;

-- name: GetRecentGamesAfter :many
-- The user's games just newer than (@after_time, @after_uuid), oldest first
-- (the caller reverses them).
WITH recent_game_uuids AS (
  SELECT gp.game_uuid, gp.updated_at
  FROM game_players gp
  WHERE gp.player_id = @user_id
    AND gp.game_end_reason NOT IN (0, 5, 7)  -- NONE, ABORTED, CANCELLED
    AND gp.updated_at >= @after_time::timestamptz
    AND (gp.updated_at, gp.game_uuid) > (@after_time::timestamptz, @after_uuid::text)
  ORDER BY gp.updated_at ASC, gp.game_uuid ASC
  LIMIT @num_games::integer
)
SELECT g.id, g.uuid, g.type, g.player0_id, g.player1_id,
       g.timers, g.started, g.game_end_reason, g.winner_idx, g.loser_idx,
       COALESCE(u0.uuid, '')::text AS player0_uuid, COALESCE(u0.username, '')::text AS player0_username,
       COALESCE(u0.internal_bot, false)::boolean AS player0_bot, gp0.score AS player0_score,
       COALESCE(u1.uuid, '')::text AS player1_uuid, COALESCE(u1.username, '')::text AS player1_username,
       COALESCE(u1.internal_bot, false)::boolean AS player1_bot, gp1.score AS player1_score,
       g.tournament_data, g.created_at, g.updated_at,
       g.game_request, g.league_id, g.season_id, g.league_division_id,
       COALESCE(l.slug, '')::text AS league_slug,
       COALESCE(l.name, '')::text AS league_name,
       COALESCE(t.name, '')::text AS tournament_name,
       COALESCE(t.slug, '')::text AS tournament_slug
FROM recent_game_uuids rgu
JOIN games g ON rgu.game_uuid = g.uuid
LEFT JOIN game_players gp0 ON gp0.game_uuid = g.uuid AND gp0.player_index = 0
LEFT JOIN game_players gp1 ON gp1.game_uuid = g.uuid AND gp1.player_index = 1
LEFT JOIN users u0 ON u0.id = COALESCE(gp0.player_id, g.player0_id)
LEFT JOIN users u1 ON u1.id = COALESCE(gp1.player_id, g.player1_id)
LEFT JOIN leagues l ON l.uuid = g.league_id
LEFT JOIN tournaments t ON t.uuid = g.tournament_id
ORDER BY rgu.updated_at ASC, rgu.game_uuid ASC;

-- name: GetRecentCorrespondenceGamesByUserId :many
WITH recent_game_uuids AS (
  SELECT gp.game_uuid, gp.updated_at
  FROM game_players gp
  WHERE gp.player_id = @user_id
    AND gp.game_end_reason NOT IN (0, 5, 7)  -- NONE, ABORTED, CANCELLED
    AND gp.game_mode = 1  -- CORRESPONDENCE only; uses idx_game_players_player_correspondence
  ORDER BY gp.updated_at DESC
  LIMIT @num_games::integer
)
SELECT g.id, g.uuid, g.type, g.player0_id, g.player1_id,
       g.timers, g.started, g.game_end_reason, g.winner_idx, g.loser_idx,
       COALESCE(u0.uuid, '')::text AS player0_uuid, COALESCE(u0.username, '')::text AS player0_username,
       COALESCE(u0.internal_bot, false)::boolean AS player0_bot, gp0.score AS player0_score,
       COALESCE(u1.uuid, '')::text AS player1_uuid, COALESCE(u1.username, '')::text AS player1_username,
       COALESCE(u1.internal_bot, false)::boolean AS player1_bot, gp1.score AS player1_score,
       g.tournament_data, g.created_at, g.updated_at,
       g.game_request, g.league_id, g.season_id, g.league_division_id,
       l.slug as league_slug
FROM recent_game_uuids rgu
JOIN games g ON rgu.game_uuid = g.uuid
LEFT JOIN game_players gp0 ON gp0.game_uuid = g.uuid AND gp0.player_index = 0
LEFT JOIN game_players gp1 ON gp1.game_uuid = g.uuid AND gp1.player_index = 1
LEFT JOIN users u0 ON u0.id = COALESCE(gp0.player_id, g.player0_id)
LEFT JOIN users u1 ON u1.id = COALESCE(gp1.player_id, g.player1_id)
LEFT JOIN leagues l ON g.league_id = l.uuid
ORDER BY rgu.updated_at DESC;

-- name: GetRecentTourneyGames :many
SELECT
    g.id, g.uuid, g.type, g.player0_id, g.player1_id,
    g.timers, g.started, g.game_end_reason, g.winner_idx, g.loser_idx,
    COALESCE(u0.uuid, '')::text AS player0_uuid, COALESCE(u0.username, '')::text AS player0_username,
    COALESCE(u0.internal_bot, false)::boolean AS player0_bot, gp0.score AS player0_score,
    COALESCE(u1.uuid, '')::text AS player1_uuid, COALESCE(u1.username, '')::text AS player1_username,
    COALESCE(u1.internal_bot, false)::boolean AS player1_bot, gp1.score AS player1_score,
    g.tournament_data, g.created_at, g.updated_at, g.game_request,
    g.league_id, g.season_id, g.league_division_id
FROM games g
LEFT JOIN game_players gp0 ON gp0.game_uuid = g.uuid AND gp0.player_index = 0
LEFT JOIN game_players gp1 ON gp1.game_uuid = g.uuid AND gp1.player_index = 1
LEFT JOIN users u0 ON u0.id = COALESCE(gp0.player_id, g.player0_id)
LEFT JOIN users u1 ON u1.id = COALESCE(gp1.player_id, g.player1_id)
WHERE g.tournament_id = @tourney_id::text
    AND g.game_end_reason NOT IN (0, 5, 7) -- NONE, ABORTED, CANCELLED
ORDER BY g.updated_at DESC
LIMIT @num_games::integer
OFFSET @offset_games::integer;

-- name: CreateGame :exec
INSERT INTO games (
    created_at, updated_at, uuid, type, player0_id, player1_id,
    ready_flag, timers, started, game_end_reason, winner_idx, loser_idx,
    quickdata, history, meta_events, stats, tournament_id, tournament_data, game_request, player_on_turn,
    league_id, season_id, league_division_id, last_known_racks
) VALUES (
    @created_at, @updated_at, @uuid, @type, @player0_id, @player1_id,
    @ready_flag, @timers, @started, @game_end_reason, @winner_idx, @loser_idx,
    @quickdata, @history, @meta_events, @stats, @tournament_id, @tournament_data, @game_request, @player_on_turn,
    @league_id, @season_id, @league_division_id, @last_known_racks
);

-- name: UpdateGame :exec
UPDATE games SET
    -- Once a native game has ended, updated_at is when it ended, and no later
    -- save moves it: the stats database dates the game by it, in its tables'
    -- sorting keys, so a re-export with another value would add rows instead
    -- of replacing them (pkg/finishedgames endedAt). The right-hand side reads
    -- the row as it was, so the save that ends the game still sets it.
    -- Annotated games (type 1) keep it as their last edit.
    updated_at = CASE WHEN games.type = 0 AND games.game_end_reason <> 0
                      THEN games.updated_at ELSE @updated_at END,
    player0_id = @player0_id,
    player1_id = @player1_id,
    timers = @timers,
    started = @started,
    game_end_reason = @game_end_reason,
    winner_idx = @winner_idx,
    loser_idx = @loser_idx,
    quickdata = @quickdata,
    history = @history,
    -- meta_events is not written: a live game's are in its ongoing_games row,
    -- and nothing reads them after the game ends (see GetGameWithTurns).
    stats = @stats,
    tournament_data = @tournament_data,
    tournament_id = @tournament_id,
    -- ready_flag is deliberately absent. It is owned by SetReady, which ORs one
    -- bit per player into it inside a single statement, and this UPDATE is
    -- built from the in-memory game -- which has no ready_flag field, so it had
    -- nothing to write and wrote a literal 0. Any save landing between the two
    -- players readying therefore wiped the first bit, and the second player
    -- readying returned 2 rather than 3, so the game never started and the
    -- first player had to ready up again.
    --
    -- The rule this is an instance of: a column the database accumulates -- an
    -- OR, an increment, a counter -- must never appear in a whole-row UPDATE
    -- built from in-memory state. One owner or the other, never both.
    game_request = @game_request,
    player_on_turn = @player_on_turn,
    league_id = @league_id,
    season_id = @season_id,
    league_division_id = @league_division_id,
    last_known_racks = @last_known_racks
WHERE uuid = @uuid;

-- name: CreateRawGame :exec
INSERT INTO games (
    uuid, history, quickdata, timers, game_end_reason, type, game_request
) VALUES (
    @uuid, @history, @quickdata, @timers, @game_end_reason, @type, @game_request
);

-- name: SetReady :one
-- Returns the flag as it now stands, including when this player's bit was
-- already set. readyForGame starts the game when it reads 3, so a start that
-- failed after both players readied is retried the next time either one opens
-- the game room. It used to update nothing in that case and report 0, and the
-- game could then never start; it was cancelled as never started.
--
-- That condition was what kept two simultaneous readies from both reading 3.
-- The game lock does that now: readyForGame holds it, reloads the game and
-- stops if it has started, and StartGame refuses a started game.
--
-- COALESCE because the column is nullable and NULL | bit is NULL.
UPDATE games
SET ready_flag = COALESCE(ready_flag, 0) | (1 << @player_idx::integer)
WHERE uuid = @uuid
RETURNING ready_flag;

-- name: ListAllIDs :many
SELECT uuid FROM games
ORDER BY created_at ASC;

-- name: GetHistory :one
SELECT history, history_s3_key, game_end_reason, last_known_racks,
       game_request, uuid
FROM games
WHERE uuid = @uuid;

-- name: GameExists :one
SELECT EXISTS (
    SELECT 1 FROM games WHERE uuid = @uuid
) AS exists;

-- name: GameCount :one
SELECT COUNT(*) FROM games;

-- name: InsertGamePlayers :exec
INSERT INTO game_players (
    game_uuid,
    player_id,
    player_index,
    score,
    won,
    game_end_reason,
    created_at,
    game_type,
    opponent_id,
    opponent_score,
    original_request_id,
    league_season_id,
    updated_at,
    game_mode
) VALUES
    -- Player 0
    (
        @game_uuid,
        @player0_id,
        0,
        @player0_score,
        @player0_won,
        @game_end_reason,
        @created_at,
        @game_type,
        @player1_id,
        @player1_score,
        @original_request_id,
        @league_season_id,
        @updated_at,
        @game_mode
    ),
    -- Player 1
    (
        @game_uuid,
        @player1_id,
        1,
        @player1_score,
        @player1_won,
        @game_end_reason,
        @created_at,
        @game_type,
        @player0_id,
        @player0_score,
        @original_request_id,
        @league_season_id,
        @updated_at,
        @game_mode
    )
ON CONFLICT (game_uuid, player_id) DO NOTHING;

-- name: SetGameHistoryS3Key :exec
UPDATE games SET history_s3_key = @history_s3_key WHERE uuid = @uuid;

-- name: ListPendingArchival :many
-- Returns finished games that have game_turns rows but no S3 archive yet.
-- Excludes CANCELLED (7) — those are deleted by the maintenance task after 2 days.
-- ABORTED (5) is included: those games had real play and should be archived for audit.
SELECT DISTINCT g.uuid FROM games g
JOIN game_turns gt ON gt.game_uuid = g.uuid
WHERE g.history_s3_key IS NULL
  AND g.game_end_reason NOT IN (0, 7)
ORDER BY g.uuid;

-- name: ListStalePendingArchival :many
-- Like ListPendingArchival, but only games that ended before @ended_before:
-- a game that ended more recently may still have its archive upload running.
SELECT g.uuid FROM games g
WHERE g.uuid IN (SELECT DISTINCT game_uuid FROM game_turns)
  AND g.history_s3_key IS NULL
  AND g.game_end_reason NOT IN (0, 7)
  AND g.updated_at < @ended_before
ORDER BY g.uuid
LIMIT @max_games;

-- name: ListByteaBackfillBatch :many
-- Finished games needing direct bytea→S3 archival (no game_turns assembly).
-- Includes ABORTED (5) for audit; excludes CANCELLED (7) which the maintenance
-- task deletes after 2 days. Keyset-paginated by uuid via
-- idx_games_history_s3_key_pending.
SELECT uuid, history, created_at FROM games
WHERE history_s3_key IS NULL
  AND game_end_reason NOT IN (0, 7)
  AND history IS NOT NULL
  AND created_at IS NOT NULL
  AND uuid > @after_uuid
ORDER BY uuid
LIMIT @lim;

-- name: GetGameDBIDFromUUID :one
SELECT id FROM games WHERE uuid = @uuid;

-- name: OutstandingAnnotatedGames :many
SELECT game_uuid, private_broadcast FROM annotated_game_metadata
WHERE creator_uuid = @creator_uuid AND done = 'f';
