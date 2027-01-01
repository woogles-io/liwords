-- Annotated games that their owners add to a broadcast.
BEGIN;

ALTER TABLE broadcast_games
    -- 'claimed': made for this broadcast, and deleted if it is unclaimed.
    -- 'submitted': its annotator's own game. Taking it off the broadcast must
    -- never delete it.
    ADD COLUMN origin TEXT NOT NULL DEFAULT 'claimed'
        CHECK (origin IN ('claimed', 'submitted')),
    -- For a submitted game, what the feed calls its players, the one who went
    -- first in the annotation first. '' means those the annotation gives.
    ADD COLUMN feed_player1 TEXT NOT NULL DEFAULT '',
    ADD COLUMN feed_player2 TEXT NOT NULL DEFAULT '';

-- Games that a director must look at before the broadcast shows them. One that
-- is approved moves to broadcast_games.
CREATE TABLE broadcast_submissions (
    game_uuid    TEXT PRIMARY KEY,
    broadcast_id INTEGER NOT NULL REFERENCES broadcasts(id) ON DELETE CASCADE,
    division     TEXT NOT NULL,
    round        INTEGER NOT NULL,
    table_number INTEGER NOT NULL,
    submitted_by INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- Why it wasn't shown at once.
    reason       TEXT NOT NULL,
    declined     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX broadcast_submissions_pending_idx ON broadcast_submissions (broadcast_id) WHERE NOT declined;

COMMIT;
