-- One statement, outside a transaction: built without blocking writes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_games_division_unfinished ON games (league_division_id) INCLUDE (player0_id, player1_id) WHERE game_end_reason = 0;
