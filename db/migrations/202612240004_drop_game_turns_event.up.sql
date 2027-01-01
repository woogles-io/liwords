-- A turn row is its binary proto (event_bin) only. The protojson copy (event)
-- has not been written since #2503 or read since #2508; the last rows with only
-- it were given their binary copy on 2026-12-23, so every row has event_bin,
-- and it is now required.
--
-- Deploy only after #2508 is live everywhere: the servers before it name
-- event in their queries.
--
-- Both take a moment's exclusive lock on game_turns (SET NOT NULL scans the
-- table to check it, ~35k rows), which waits behind the daily pg_dump
-- (18:00-22:00 UTC) and would hold up every move behind it. So it gives up
-- after a few seconds instead, failing the deploy: never deploy this during
-- the dump.
SET lock_timeout = '5s';
ALTER TABLE game_turns DROP COLUMN event, ALTER COLUMN event_bin SET NOT NULL;
RESET lock_timeout;
