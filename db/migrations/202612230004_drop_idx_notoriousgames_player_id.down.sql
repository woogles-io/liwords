-- One statement, outside a transaction: built without blocking writes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_notoriousgames_player_id ON notoriousgames (player_id);
