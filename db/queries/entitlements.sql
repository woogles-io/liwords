-- name: GetNumberOfBotGames :one
-- The user's own rows, found by walking idx_game_players_player_updated from
-- @created_date: a game's updated_at is never before its created_at, so the
-- updated_at bound keeps every game the created_at one does.
SELECT COUNT(*)::bigint FROM game_players
WHERE player_id = @user_id
  AND updated_at >= @created_date
  AND created_at >= @created_date
  AND opponent_id = @bot_id
  AND game_end_reason NOT IN (0, 5, 7);
