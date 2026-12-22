-- Used 3 times since March 2026 (the old ORM's soft-delete index).
-- One statement, so it runs outside a transaction, as CONCURRENTLY needs:
-- no lock that blocks the table's reads or writes.
DROP INDEX CONCURRENTLY IF EXISTS idx_users_deleted_at;
