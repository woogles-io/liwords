-- games.history, each game's history as one protobuf blob, is no longer read
-- (#2502) or written (#2503): a game's history is its turn rows until it is
-- archived to S3, and its S3 copy after. Every archived game's key was checked
-- against the bucket before this was written.
--
-- Dropping a column only marks it dropped: no rewrite, and its space comes
-- back when the table is next rewritten. It needs a moment's exclusive lock on
-- games, though, which waits behind every open transaction on it -- the daily
-- pg_dump (18:00-22:00 UTC) holds one for hours, and every query on games
-- would queue behind the wait. So it gives up after a few seconds, failing
-- the deploy instead: never deploy this during the dump.
SET lock_timeout = '5s';
ALTER TABLE games DROP COLUMN history;
RESET lock_timeout;
