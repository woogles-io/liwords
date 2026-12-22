-- Redundant (321 MB): idx_game_players_player_updated and _player_created both start with player_id.
-- One statement, so it runs outside a transaction, as CONCURRENTLY needs:
-- no lock that blocks the table's reads or writes.
DROP INDEX CONCURRENTLY IF EXISTS idx_game_players_player_id;
