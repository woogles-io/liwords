-- name: DueFinishedGames :many
-- The finished games waiting for the finished-games job (pkg/finishedgames)
-- whose next attempt is due, oldest first.
SELECT game_uuid, queued_at, exported_at, attempts
  FROM finished_games
 WHERE next_attempt_at <= NOW()
 ORDER BY next_attempt_at, game_uuid
 LIMIT @max_games;

-- name: MarkFinishedGamesExported :exec
-- Their stats are in ClickHouse, or they have none to export.
UPDATE finished_games SET exported_at = NOW(), last_error = ''
 WHERE game_uuid = ANY(@uuids::text[]);

-- name: FinishedGameFailed :exec
-- A step failed: try again after @retry_after_seconds, with the error kept.
UPDATE finished_games
   SET attempts = attempts + 1, last_error = @last_error,
       next_attempt_at = NOW() + make_interval(secs => @retry_after_seconds::float8)
 WHERE game_uuid = @game_uuid;

-- name: CompleteFinishedGame :execrows
-- Done with a game: its row goes, and its turn rows with it if
-- @delete_turns, in one statement. Only the row as it was read (@queued_at):
-- a league penalty that queued the game again meanwhile keeps it, for the
-- next run.
WITH done AS (
    DELETE FROM finished_games
     WHERE game_uuid = @game_uuid AND queued_at = @queued_at AND exported_at IS NOT NULL
    RETURNING game_uuid
)
DELETE FROM game_turns
 WHERE game_turns.game_uuid = @game_uuid AND @delete_turns::boolean
   AND EXISTS (SELECT 1 FROM done);

-- name: FinishedGamesBacklog :one
-- How many finished games are waiting, and the oldest.
SELECT COUNT(*)::int AS waiting, MIN(queued_at)::timestamptz AS oldest FROM finished_games;

-- name: GamesForStats :many
-- What the finished-games job needs of the given games: whether they're
-- archived, and what their stats are computed from -- their turn rows, kept
-- until the job is done with them; for a game that has none (one requeued
-- after they were deleted), the history bytea, or its S3 copy when it has no
-- bytea (Job.archived).
-- game_players keeps each player's official score, which a league penalty
-- changes.
SELECT g.uuid, g.game_request, g.created_at, g.updated_at, g.timers, g.history_s3_key,
       g.game_end_reason, g.winner_idx, g.type, g.tournament_id, g.tournament_data,
       g.season_id, g.league_division_id,
       u0.id AS player0_id, u0.uuid AS player0_uuid, COALESCE(u0.internal_bot, false)::boolean AS player0_bot,
       u1.id AS player1_id, u1.uuid AS player1_uuid, COALESCE(u1.internal_bot, false)::boolean AS player1_bot,
       gp0.score AS player0_official_score, gp1.score AS player1_official_score,
       (SELECT array_agg(COALESCE(t.event_bin, convert_to(t.event::text, 'UTF8')) ORDER BY t.turn_idx)
          FROM game_turns t WHERE t.game_uuid = g.uuid)::bytea[] AS turn_events,
       (CASE WHEN NOT EXISTS (SELECT 1 FROM game_turns t WHERE t.game_uuid = g.uuid)
            THEN g.history END)::bytea AS history
  FROM games g
  JOIN users u0 ON u0.id = g.player0_id
  JOIN users u1 ON u1.id = g.player1_id
  LEFT JOIN game_players gp0 ON gp0.game_uuid = g.uuid AND gp0.player_id = g.player0_id
  LEFT JOIN game_players gp1 ON gp1.game_uuid = g.uuid AND gp1.player_id = g.player1_id
 WHERE g.uuid = ANY(@uuids::text[]);

-- name: RatingOutboxBatch :many
-- The oldest rating changes not yet in ClickHouse's rating history.
SELECT id, game_uuid, user_id, system_version, rating_key, lexicon, variant,
       time_control, rating_before, rating_after, rd_after, volatility_after, ended_at
  FROM rating_outbox
 ORDER BY id
 LIMIT @max_rows;

-- name: DeleteRatingOutbox :execrows
-- Rating changes ClickHouse has confirmed.
DELETE FROM rating_outbox WHERE id = ANY(@ids::bigint[]);

-- name: FinishedGamesForBackfill :many
-- Finished native games with ids after @after_id, up to @to_id, oldest
-- first, for the stats backfill (cmd/backfill-stats). @every picks a sample:
-- 1 is every game, 100 one in a hundred.
SELECT id, uuid FROM games
 WHERE id > @after_id AND id <= @to_id
   AND type = 0 AND game_end_reason NOT IN (0, 5, 7)
   AND id % @every::int = 0
 ORDER BY id
 LIMIT @max_games;

-- name: RatingsForBackfill :many
-- The ratings the given games were rated with, as quickdata keeps them, and
-- their players: the rating history's first rating system (v1), loaded once
-- (cmd/backfill-stats). Quickdata's players are in the history's order,
-- which games.player0_id isn't always in old games.
SELECT g.uuid, g.game_request, g.timers, g.updated_at, g.quickdata,
       u0.id AS player0_id, u1.id AS player1_id
  FROM games g
  LEFT JOIN users u0 ON u0.uuid = g.quickdata->'pi'->0->>'user_id'
  LEFT JOIN users u1 ON u1.uuid = g.quickdata->'pi'->1->>'user_id'
 WHERE g.uuid = ANY(@uuids::text[])
   AND g.quickdata IS NOT NULL; -- no quickdata: no ratings kept
