-- Used only by GetNumberOfBotGames (1.4 GB), which now reads the user's own
-- rows through idx_game_players_player_updated.
-- One statement, so it runs outside a transaction, as CONCURRENTLY needs:
-- no lock that blocks the table's reads or writes. It waits for every open
-- transaction on the table, though, so never deploy it during the daily
-- pg_dump (18:00 UTC).
DROP INDEX CONCURRENTLY IF EXISTS idx_game_players_opponents;
