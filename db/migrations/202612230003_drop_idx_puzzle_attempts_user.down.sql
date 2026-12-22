-- One statement, outside a transaction: built without blocking writes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_puzzle_attempts_user ON puzzle_attempts (user_id);
