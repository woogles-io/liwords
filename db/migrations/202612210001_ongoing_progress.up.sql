-- A live game's progress, for the listings: each player's score, the tiles
-- each has on the board, and the tiles not yet played (bag and both racks).
-- Written by every save (UpsertOngoingGame), in the transaction that writes
-- the turn rows, so they can't disagree with the game. NULL until a game's
-- first save after this migration, or cmd/fill-ongoing-progress; the
-- listings fall back to the turn rows meanwhile.
--
-- Nullable and without a default, so adding them rewrites nothing.
SET lock_timeout = '5s';
ALTER TABLE ongoing_games
    ADD COLUMN score0 integer,
    ADD COLUMN score1 integer,
    ADD COLUMN tiles_played0 smallint,
    ADD COLUMN tiles_played1 smallint,
    ADD COLUMN tiles_unplayed smallint;
