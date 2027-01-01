-- One statement, outside a transaction: built without blocking writes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_users_deleted_at ON users (deleted_at);
