-- Used 10 times since March 2026 (787 MB): nothing in the app reads games by lexicon and date.
-- One statement, so it runs outside a transaction, as CONCURRENTLY needs:
-- no lock that blocks the table's reads or writes.
DROP INDEX CONCURRENTLY IF EXISTS idx_games_lexicon_created_at;
