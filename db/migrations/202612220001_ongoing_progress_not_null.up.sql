-- Every save writes a live game's progress (202612210001), and
-- cmd/fill-ongoing-progress filled the rows saved before that. Run only once
-- SELECT count(*) FROM ongoing_games WHERE score0 IS NULL is 0: a NULL left
-- fails this, and leaves the migration dirty. The table is a few thousand
-- rows, so the check holds the lock for milliseconds.
SET lock_timeout = '5s';
ALTER TABLE ongoing_games
    ALTER COLUMN score0 SET NOT NULL,
    ALTER COLUMN score1 SET NOT NULL,
    ALTER COLUMN tiles_played0 SET NOT NULL,
    ALTER COLUMN tiles_played1 SET NOT NULL,
    ALTER COLUMN tiles_unplayed SET NOT NULL;
