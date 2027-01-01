-- Unused (1.4 GB): a player's games are read by updated_at
-- (idx_game_players_player_updated), and a season's by its own index.
-- One statement, so it runs outside a transaction, as CONCURRENTLY needs:
-- no lock that blocks the table's reads or writes. It waits for every open
-- transaction on the table, though, so never deploy it during the daily
-- pg_dump (18:00-22:00 UTC): it would wait for hours.
DROP INDEX CONCURRENTLY IF EXISTS idx_game_players_player_created;
