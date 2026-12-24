-- When a game's clocks started. It was only in games.timers, which goes away
-- with the other live-game columns (ongoing_games has them); a finished game
-- keeps this for the times of its moves. NULL for a game that never started,
-- and for games from before the column, whose created_at is within a minute
-- of it (usually a second or two): not backfilled, as that would rewrite
-- every row of the table.
--
-- Adding a nullable column only changes the catalog, but it needs a moment's
-- exclusive lock: give up rather than queue every query behind it.
SET lock_timeout = '5s';
ALTER TABLE games ADD COLUMN IF NOT EXISTS started_at timestamptz;
RESET lock_timeout;
