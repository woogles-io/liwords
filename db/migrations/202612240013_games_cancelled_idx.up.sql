-- For the daily cleanup of cancelled games (pkg/maintenance/cleanup.go):
-- only those, under a hundred at a time, where idx_games_game_end_reason
-- (159 MB, dropped next) has every game.
--
-- Building it reads all of games (19 GB) twice, which takes minutes.
-- One statement, so it runs outside a transaction, as CONCURRENTLY needs:
-- no lock that blocks the table's reads or writes. It waits for every open
-- transaction on the table, though, so never deploy it during the daily
-- pg_dump (18:00-22:00 UTC): it would wait for hours.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_games_cancelled
    ON games (created_at) WHERE game_end_reason = 7;
