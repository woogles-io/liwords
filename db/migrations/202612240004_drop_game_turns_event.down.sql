-- The column comes back nullable and empty: rows are read from event_bin.
ALTER TABLE game_turns ALTER COLUMN event_bin DROP NOT NULL, ADD COLUMN event jsonb;
