-- The column comes back empty: histories are in S3 (archived games) and in
-- game_turns (live ones).
ALTER TABLE games ADD COLUMN history bytea;
