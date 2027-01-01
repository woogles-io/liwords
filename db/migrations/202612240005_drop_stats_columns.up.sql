-- games.stats and profiles.stats, the old per-game and per-player stats, are
-- neither read nor written since #2507. Stats are in ClickHouse, which holds
-- every rated game, and can be computed again from the games' histories in S3
-- (cmd/backfill-stats). Current ratings stay, in profiles.ratings.
--
-- Deploy only after #2507 is live everywhere: the servers before it name both
-- columns in their queries. For the same reason there is no rolling back past
-- it afterward without the down migration.
--
-- Dropping a column only marks it dropped: no rewrite, and its space comes
-- back when the table is next rewritten. Each needs a moment's exclusive lock,
-- though, which waits behind every open transaction on the table -- the daily
-- pg_dump (18:00-22:00 UTC) holds one for hours, and every query on it would
-- queue behind the wait. So it gives up after a few seconds, failing the
-- deploy instead: never deploy this during the dump.
SET lock_timeout = '5s';
ALTER TABLE games DROP COLUMN stats;
ALTER TABLE profiles DROP COLUMN stats;
RESET lock_timeout;
