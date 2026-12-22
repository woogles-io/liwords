-- Never used (the old ORM's soft-delete index).
-- One statement, so it runs outside a transaction, as CONCURRENTLY needs:
-- no lock that blocks the table's reads or writes.
DROP INDEX CONCURRENTLY IF EXISTS idx_profiles_deleted_at;
