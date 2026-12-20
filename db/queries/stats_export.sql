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
-- What the stats of the given games are computed from: their turn rows, kept
-- until the export has read them (DeleteReadArchivedTurns), and the history
-- bytea only for a game that has none (one archived before the export ran).
-- game_players keeps each player's official score, which a league penalty
-- changes.
SELECT g.uuid, g.game_request, g.created_at, g.updated_at, g.timers,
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

-- name: DeleteReadArchivedTurns :execrows
-- The turn rows of finished games that are archived and that the stats
-- export has read: all their game_players rows are at or before its
-- watermark, @read_through. With the export on, archival leaves turn rows
-- (DBStore.SetKeepTurnsForStats), since they are what the export reads.
-- Looks only at games whose game_players rows changed after @read_since (an
-- hour before the watermark), through idx_game_players_updated_at: the ones
-- the export has just read (about 10 ms; reading all of game_turns, mostly live games, took
-- 73). DeleteAllReadArchivedTurns catches the rest.
DELETE FROM game_turns t
 WHERE t.game_uuid IN (
    SELECT g.uuid FROM games g
     WHERE g.uuid IN (SELECT gp.game_uuid FROM game_players gp
                       WHERE gp.updated_at > @read_since
                         AND gp.updated_at <= @read_through)
       AND g.game_end_reason <> 0
       AND g.history_s3_key IS NOT NULL AND g.history_s3_key NOT IN ('', '0')
       AND NOT EXISTS (SELECT 1 FROM game_players gp
                        WHERE gp.game_uuid = g.uuid AND gp.updated_at > @read_through));

-- name: DeleteAllReadArchivedTurns :execrows
-- DeleteReadArchivedTurns for every finished game that still has turn rows,
-- however long ago it was read: one archived more than an hour after the
-- export read it. A finished game has no ongoing_games row, so the live
-- games' rows are passed over without looking each one up (about 30 ms).
DELETE FROM game_turns t
 WHERE NOT EXISTS (SELECT 1 FROM ongoing_games o WHERE o.game_uuid = t.game_uuid)
   AND t.game_uuid IN (
    SELECT g.uuid FROM games g
     WHERE g.game_end_reason <> 0
       AND g.history_s3_key IS NOT NULL AND g.history_s3_key NOT IN ('', '0')
       AND EXISTS (SELECT 1 FROM game_players gp WHERE gp.game_uuid = g.uuid)
       AND NOT EXISTS (SELECT 1 FROM game_players gp
                        WHERE gp.game_uuid = g.uuid AND gp.updated_at > @read_through));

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
