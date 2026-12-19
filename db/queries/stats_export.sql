-- name: GamesChangedSince :many
-- Finished games whose game_players rows were written or changed after
-- @since, oldest first: the stats export's next batch (pkg/statsexport).
-- game_players rows are written when a game ends, and again when a league
-- penalty changes its result.
SELECT game_uuid, max(updated_at)::timestamptz AS changed_at
  FROM game_players
 WHERE updated_at > @since
 GROUP BY game_uuid
 ORDER BY changed_at, game_uuid
 LIMIT @max_games;

-- name: GamesForStats :many
-- What the stats of the given games are computed from.
SELECT g.uuid, g.history, g.game_request, g.created_at, g.updated_at, g.timers,
       g.game_end_reason, g.winner_idx, g.type, g.tournament_id, g.tournament_data,
       g.season_id, g.league_division_id,
       u0.id AS player0_id, u0.uuid AS player0_uuid, COALESCE(u0.internal_bot, false)::boolean AS player0_bot,
       u1.id AS player1_id, u1.uuid AS player1_uuid, COALESCE(u1.internal_bot, false)::boolean AS player1_bot
  FROM games g
  JOIN users u0 ON u0.id = g.player0_id
  JOIN users u1 ON u1.id = g.player1_id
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
