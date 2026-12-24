-- One statement, outside a transaction: built without blocking writes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_notoriousgames_game_id ON notoriousgames (game_id);
