-- Turn rows are now written in binary proto only (event_bin); the protojson
-- copy (event) stops being written. Every reader has taken event_bin when a
-- row has one since 202611190005, so the release before this one reads these
-- rows too. Rows written before keep their protojson copy, and the few with
-- only that are read from it. The column goes once those are gone.
--
-- A metadata change, but it takes a moment's exclusive lock on game_turns,
-- which waits behind the daily pg_dump (18:00-22:00 UTC): it gives up after a
-- few seconds rather than queue every move behind it.
SET lock_timeout = '5s';
ALTER TABLE game_turns ALTER COLUMN event DROP NOT NULL;
RESET lock_timeout;
