-- Unused (1.2 GB): the only query that sorted games by created_at alone was
-- ListAllIDs, which nothing called. Puzzle generation filters by lexicon and
-- created_at, through idx_games_lexicon_created_at.
-- One statement, so it runs outside a transaction, as CONCURRENTLY needs.
-- Like any concurrent drop, it waits for open transactions on the table, so
-- never deploy it during the daily pg_dump (18:00 UTC).
DROP INDEX CONCURRENTLY IF EXISTS idx_game_creation_date;
