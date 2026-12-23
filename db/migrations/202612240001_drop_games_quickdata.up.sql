-- games.quickdata is no longer read (#2496) or written (#2499).
--
-- Dropping a column only marks it dropped: no rewrite, and its space comes
-- back when the table is next rewritten. It needs a moment's exclusive lock on
-- games, though, which waits behind every open transaction on it -- the daily
-- pg_dump (18:00-22:00 UTC) holds one for hours, and every query on games
-- would queue behind the wait. So it gives up after a few seconds, failing
-- the deploy instead: never deploy this during the dump.
SET lock_timeout = '5s';
ALTER TABLE games DROP COLUMN quickdata;
RESET lock_timeout;
