-- One statement, outside a transaction: built without blocking writes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_game_players_player_created ON game_players (player_id, created_at DESC);
