-- Lookups for pkg/statsservice, whose stats are in ClickHouse, by users.id.

-- name: GetStatsUsers :many
-- The users' names. Hidden is true for one whose account is suspended.
SELECT u.id, u.uuid, u.username, COALESCE(u.internal_bot, false)::boolean AS is_bot,
       EXISTS (SELECT 1 FROM user_actions a
               WHERE a.user_id = u.id AND a.action_type = 1 -- SUSPEND_ACCOUNT
                 AND a.removed_time IS NULL
                 AND (a.end_time IS NULL OR a.end_time > NOW()))::boolean AS hidden
FROM users u
WHERE u.id = ANY(@ids::int[]);

-- name: GetStatsResetTime :one
-- When a moderator last reset the user's stats: games that ended before it
-- don't count. NULL if never.
SELECT MAX(start_time)::timestamptz AS reset_at
FROM user_actions
WHERE user_id = @user_id AND action_type IN (5, 6); -- RESET_STATS, RESET_STATS_AND_RATINGS

-- name: GetBotIDs :many
SELECT id FROM users WHERE internal_bot;

-- name: GetPoolRatings :many
-- The users' current ratings in one pool.
SELECT user_id::int AS user_id,
       (ratings->'Data'->(@pool::text)->>'r')::float8 AS rating,
       (ratings->'Data'->(@pool::text)->>'rd')::float8 AS deviation,
       (ratings->'Data'->(@pool::text)->>'v')::float8 AS volatility,
       (ratings->'Data'->(@pool::text)->>'ts')::float8 AS last_game
FROM profiles
WHERE user_id = ANY(@ids::int[]) AND ratings->'Data' ? (@pool::text);

-- name: GetGameForRatingChange :one
SELECT g.uuid, g.player0_id, g.player1_id, g.game_request, g.game_end_reason, g.updated_at
FROM games g WHERE g.uuid = @uuid AND g.type = 0;

-- name: GetRatingOutboxForGame :many
-- A game's new ratings, until they are exported to ClickHouse.
SELECT user_id, system_version, rating_before, rating_after
FROM rating_outbox WHERE game_uuid = @game_uuid;
