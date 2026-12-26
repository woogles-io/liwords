-- For the daily cleanup of cancelled games (pkg/maintenance/cleanup.go):
-- only those, under a hundred at a time, where idx_games_game_end_reason
-- (159 MB, dropped next) has every game.
--
-- Building it reads all of games (19 GB) twice, which takes minutes.
-- One statement, so it runs outside a transaction, as CONCURRENTLY needs:
-- no lock that blocks the table's reads or writes. It waits for every open
-- transaction on the table, though, so never deploy it during the daily
-- pg_dump (18:00-22:00 UTC): it would wait for hours.
--
-- No IF NOT EXISTS: a build that fails leaves an invalid index behind, which
-- that would accept, and the next migration drops the index in use until now.
-- If this says it already exists, drop idx_games_cancelled and run it again.
CREATE INDEX CONCURRENTLY idx_games_cancelled
    ON games (created_at) WHERE game_end_reason = 7;
