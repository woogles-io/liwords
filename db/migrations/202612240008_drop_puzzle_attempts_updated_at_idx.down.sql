-- One statement, outside a transaction: built without blocking writes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS puzzle_attempts_updated_at_idx ON puzzle_attempts (updated_at);
