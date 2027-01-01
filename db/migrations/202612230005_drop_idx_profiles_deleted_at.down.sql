-- One statement, outside a transaction: built without blocking writes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_profiles_deleted_at ON profiles (deleted_at);
