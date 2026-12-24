-- What only a live game has is in ongoing_games, and a finished game's clocks
-- come from its events, with games.started_at. Nothing has read these columns
-- since live-game state moved there, and nothing has written them since the
-- release after it: deploy this only once that release is the one running,
-- as its servers serve while this runs.
--
-- It only changes the catalog, but needs a moment's exclusive lock: give up
-- rather than queue every query behind it. The space comes back when the
-- table is next rewritten.
SET lock_timeout = '5s';
ALTER TABLE games
    DROP COLUMN IF EXISTS timers,
    DROP COLUMN IF EXISTS started,
    DROP COLUMN IF EXISTS player_on_turn,
    DROP COLUMN IF EXISTS ready_flag,
    DROP COLUMN IF EXISTS meta_events;
RESET lock_timeout;
