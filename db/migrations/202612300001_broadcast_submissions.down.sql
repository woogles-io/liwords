BEGIN;
DROP TABLE broadcast_submissions;
ALTER TABLE broadcast_games
    DROP COLUMN origin,
    DROP COLUMN feed_player1,
    DROP COLUMN feed_player2;
COMMIT;
