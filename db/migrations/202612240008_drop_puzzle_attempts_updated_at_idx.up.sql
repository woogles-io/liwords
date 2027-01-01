-- Unused (686 MB): attempts are always read for one user, through
-- idx_puzzle_attempts_user_updated.
-- One statement, so it runs outside a transaction, as CONCURRENTLY needs:
-- no lock that blocks the table's reads or writes. It waits for every open
-- transaction on the table, though, so never deploy it during the daily
-- pg_dump (18:00-22:00 UTC): it would wait for hours.
DROP INDEX CONCURRENTLY IF EXISTS puzzle_attempts_updated_at_idx;
