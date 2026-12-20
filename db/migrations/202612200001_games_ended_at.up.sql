-- When the server ended a game: written once, by the save that ends a live
-- game (EndOngoingGame), and never again -- not by later saves, nor a league
-- penalty. The stats database dates each game by it. NULL for games that
-- ended before this column; for those, updated_at is still the end.
--
-- Nullable without a default, so adding it rewrites nothing, but it needs a
-- brief exclusive lock on games: don't queue behind a long reader (the
-- daily backup) and stall every game save; fail the deploy instead.
SET lock_timeout = '5s';
ALTER TABLE games ADD COLUMN ended_at TIMESTAMPTZ;
