-- The columns come back empty.
SET lock_timeout = '5s';
ALTER TABLE games
    ADD COLUMN IF NOT EXISTS timers jsonb,
    ADD COLUMN IF NOT EXISTS started boolean,
    ADD COLUMN IF NOT EXISTS player_on_turn integer,
    ADD COLUMN IF NOT EXISTS ready_flag bigint,
    ADD COLUMN IF NOT EXISTS meta_events jsonb;
RESET lock_timeout;
