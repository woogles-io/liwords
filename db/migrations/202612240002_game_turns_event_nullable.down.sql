-- Fails while any row has no protojson copy: those rows would need it first.
ALTER TABLE game_turns ALTER COLUMN event SET NOT NULL;
