-- One statement, outside a transaction: built without blocking writes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_game_creation_date ON games (created_at);
