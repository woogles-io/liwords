-- Redundant: idx_notoriousgames_player_game starts with player_id.
-- One statement, so it runs outside a transaction, as CONCURRENTLY needs:
-- no lock that blocks the table's reads or writes.
DROP INDEX CONCURRENTLY IF EXISTS idx_notoriousgames_player_id;
