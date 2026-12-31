-- Keeps each broadcast's first feed, and what is of it. Broadcasts that were
-- combined stay so.

BEGIN;

ALTER TABLE broadcasts
    DROP CONSTRAINT broadcasts_event_key,
    ALTER COLUMN event_id DROP NOT NULL,
    DROP CONSTRAINT broadcasts_event_id_fkey,
    ADD CONSTRAINT broadcasts_event_id_fkey FOREIGN KEY (event_id) REFERENCES irl_events(id) ON DELETE SET NULL;
CREATE INDEX broadcasts_event_idx ON broadcasts (event_id) WHERE event_id IS NOT NULL;

DROP FUNCTION combine_broadcasts(INTEGER, INTEGER);
DROP FUNCTION broadcast_id_of_slug(TEXT);
DROP TABLE broadcast_old_slugs;
DROP TRIGGER broadcasts_add_first_feed ON broadcasts;
DROP FUNCTION broadcast_add_first_feed();
DROP TRIGGER broadcast_games_first_feed ON broadcast_games;
DROP TRIGGER broadcast_slots_first_feed ON broadcast_slots;
DROP TRIGGER broadcast_submissions_first_feed ON broadcast_submissions;
DROP FUNCTION broadcast_first_feed();

DELETE FROM broadcast_games g USING broadcast_feeds f WHERE f.broadcast_id = g.broadcast_id AND f.id < g.feed_id;
DELETE FROM broadcast_slots s USING broadcast_feeds f WHERE f.broadcast_id = s.broadcast_id AND f.id < s.feed_id;
DELETE FROM broadcast_submissions s USING broadcast_feeds f WHERE f.broadcast_id = s.broadcast_id AND f.id < s.feed_id;
DELETE FROM broadcast_feeds g USING broadcast_feeds f WHERE f.broadcast_id = g.broadcast_id AND f.id < g.id;

UPDATE broadcasts b
SET broadcast_url = f.url, broadcast_url_format = f.url_format,
    poll_interval_seconds = f.poll_interval_seconds,
    poll_start_time = f.poll_start_time, poll_end_time = f.poll_end_time,
    next_poll_at = f.next_poll_at, last_polled_at = f.fetched_at, lexicon = f.lexicon,
    letter_distribution = f.letter_distribution, challenge_rule = f.challenge_rule
FROM broadcast_feeds f WHERE f.broadcast_id = b.id;
ALTER TABLE broadcasts ALTER COLUMN broadcast_url DROP DEFAULT;

ALTER TABLE broadcast_games
    DROP COLUMN feed_id,
    ADD UNIQUE (broadcast_id, division, round, table_number);
CREATE INDEX idx_broadcast_games_broadcast_round ON broadcast_games (broadcast_id, division, round);
ALTER TABLE broadcast_slots DROP COLUMN feed_id;
ALTER TABLE broadcast_submissions DROP COLUMN feed_id;

DROP TABLE broadcast_division_settings;
DROP INDEX broadcast_feeds_tournament_key;
ALTER TABLE broadcast_feeds
    DROP CONSTRAINT broadcast_feeds_url_key,
    DROP CONSTRAINT broadcast_feeds_id_broadcast_key,
    DROP COLUMN id,
    DROP COLUMN label,
    DROP COLUMN url,
    DROP COLUMN url_format,
    DROP COLUMN poll_interval_seconds,
    DROP COLUMN poll_start_time,
    DROP COLUMN poll_end_time,
    DROP COLUMN next_poll_at,
    DROP COLUMN lexicon,
    DROP COLUMN letter_distribution,
    DROP COLUMN challenge_rule,
    ADD PRIMARY KEY (broadcast_id);

COMMIT;
