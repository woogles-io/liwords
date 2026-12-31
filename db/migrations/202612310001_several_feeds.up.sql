-- A broadcast can have several feeds, and an event has one broadcast at most.
--
-- What was the feed's in broadcasts (address, poll times, lexicon, letter
-- distribution, challenge rule, last_polled_at, next_poll_at) moves to
-- broadcast_feeds. Its columns there are only for servers of the release before
-- this one, and go in the release after, with the two triggers below.

BEGIN;

ALTER TABLE broadcast_feeds DROP CONSTRAINT broadcast_feeds_pkey;
ALTER TABLE broadcast_feeds
    ADD COLUMN id                    SERIAL PRIMARY KEY,
    -- Tells a broadcast's feeds apart. '' if it has just the one.
    ADD COLUMN label                 TEXT NOT NULL DEFAULT '',
    -- Where it comes from, in a format: an address, or for woogles_tournament a
    -- tournament's uuid. (format is that of the copy stored in raw_gz.)
    ADD COLUMN url                   TEXT NOT NULL DEFAULT '',
    ADD COLUMN url_format            TEXT NOT NULL DEFAULT 'tsh_newt_json',
    ADD COLUMN poll_interval_seconds INTEGER NOT NULL DEFAULT 300,
    ADD COLUMN poll_start_time       TIMESTAMPTZ,
    ADD COLUMN poll_end_time         TIMESTAMPTZ,
    -- Claimed by one server at a time (see ClaimFeedForPolling).
    ADD COLUMN next_poll_at          TIMESTAMPTZ,
    -- What games claimed from it start with, unless their division differs.
    ADD COLUMN lexicon               TEXT NOT NULL DEFAULT 'CSW24',
    ADD COLUMN letter_distribution   TEXT NOT NULL DEFAULT 'english',
    ADD COLUMN challenge_rule        INTEGER NOT NULL DEFAULT 0;

INSERT INTO broadcast_feeds (broadcast_id)
SELECT b.id FROM broadcasts b
WHERE NOT EXISTS (SELECT 1 FROM broadcast_feeds f WHERE f.broadcast_id = b.id)
ORDER BY b.id;

UPDATE broadcast_feeds f
SET url = b.broadcast_url, url_format = b.broadcast_url_format,
    poll_interval_seconds = b.poll_interval_seconds,
    poll_start_time = b.poll_start_time, poll_end_time = b.poll_end_time,
    next_poll_at = b.next_poll_at, lexicon = b.lexicon,
    letter_distribution = b.letter_distribution, challenge_rule = b.challenge_rule
FROM broadcasts b WHERE b.id = f.broadcast_id;

ALTER TABLE broadcast_feeds
    ADD CONSTRAINT broadcast_feeds_id_broadcast_key UNIQUE (id, broadcast_id),
    ADD CONSTRAINT broadcast_feeds_url_key UNIQUE (broadcast_id, url);
-- A tournament here has one broadcast.
CREATE UNIQUE INDEX broadcast_feeds_tournament_key ON broadcast_feeds (url)
    WHERE url_format = 'woogles_tournament';

-- Divisions whose games start with other settings than their feed's. The feed
-- may not have the division yet.
CREATE TABLE broadcast_division_settings (
    feed_id             INTEGER NOT NULL REFERENCES broadcast_feeds(id) ON DELETE CASCADE,
    division            TEXT NOT NULL,
    lexicon             TEXT NOT NULL,
    letter_distribution TEXT NOT NULL,
    challenge_rule      INTEGER NOT NULL,
    PRIMARY KEY (feed_id, division)
);

-- A table is known by its feed, division, round and number.
ALTER TABLE broadcast_games       ADD COLUMN feed_id INTEGER;
ALTER TABLE broadcast_slots       ADD COLUMN feed_id INTEGER;
ALTER TABLE broadcast_submissions ADD COLUMN feed_id INTEGER;
UPDATE broadcast_games g       SET feed_id = f.id FROM broadcast_feeds f WHERE f.broadcast_id = g.broadcast_id;
UPDATE broadcast_slots s       SET feed_id = f.id FROM broadcast_feeds f WHERE f.broadcast_id = s.broadcast_id;
UPDATE broadcast_submissions s SET feed_id = f.id FROM broadcast_feeds f WHERE f.broadcast_id = s.broadcast_id;

-- The feed is always one of the same broadcast. Moving it to another broadcast
-- moves what is of it. It can't be deleted while it has games or slots, unless
-- its broadcast is.
ALTER TABLE broadcast_games
    ALTER COLUMN feed_id SET NOT NULL,
    DROP CONSTRAINT broadcast_games_broadcast_id_division_round_table_number_key,
    ADD CONSTRAINT broadcast_games_table_key UNIQUE (feed_id, division, round, table_number),
    ADD CONSTRAINT broadcast_games_feed_fkey FOREIGN KEY (feed_id, broadcast_id)
        REFERENCES broadcast_feeds (id, broadcast_id) ON UPDATE CASCADE;
DROP INDEX idx_broadcast_games_broadcast_round;
ALTER TABLE broadcast_slots
    ALTER COLUMN feed_id SET NOT NULL,
    ADD CONSTRAINT broadcast_slots_feed_fkey FOREIGN KEY (feed_id, broadcast_id)
        REFERENCES broadcast_feeds (id, broadcast_id) ON UPDATE CASCADE;
ALTER TABLE broadcast_submissions
    ALTER COLUMN feed_id SET NOT NULL,
    ADD CONSTRAINT broadcast_submissions_feed_fkey FOREIGN KEY (feed_id, broadcast_id)
        REFERENCES broadcast_feeds (id, broadcast_id) ON UPDATE CASCADE ON DELETE CASCADE;
CREATE INDEX broadcast_slots_feed_idx ON broadcast_slots (feed_id);
CREATE INDEX broadcast_submissions_feed_idx ON broadcast_submissions (feed_id);

-- For servers of the release before, which know of one feed per broadcast.
ALTER TABLE broadcasts ALTER COLUMN broadcast_url SET DEFAULT '';

CREATE FUNCTION broadcast_first_feed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    SELECT f.id INTO NEW.feed_id FROM broadcast_feeds f
    WHERE f.broadcast_id = NEW.broadcast_id ORDER BY f.id LIMIT 1;
    RETURN NEW;
END $$;
CREATE TRIGGER broadcast_games_first_feed BEFORE INSERT ON broadcast_games
    FOR EACH ROW WHEN (NEW.feed_id IS NULL) EXECUTE FUNCTION broadcast_first_feed();
CREATE TRIGGER broadcast_slots_first_feed BEFORE INSERT ON broadcast_slots
    FOR EACH ROW WHEN (NEW.feed_id IS NULL) EXECUTE FUNCTION broadcast_first_feed();
CREATE TRIGGER broadcast_submissions_first_feed BEFORE INSERT ON broadcast_submissions
    FOR EACH ROW WHEN (NEW.feed_id IS NULL) EXECUTE FUNCTION broadcast_first_feed();

CREATE FUNCTION broadcast_add_first_feed() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO broadcast_feeds (broadcast_id, url, url_format, poll_interval_seconds,
        poll_start_time, poll_end_time, lexicon, letter_distribution, challenge_rule)
    VALUES (NEW.id, NEW.broadcast_url, NEW.broadcast_url_format, NEW.poll_interval_seconds,
        NEW.poll_start_time, NEW.poll_end_time, NEW.lexicon, NEW.letter_distribution, NEW.challenge_rule);
    RETURN NULL;
END $$;
CREATE TRIGGER broadcasts_add_first_feed AFTER INSERT ON broadcasts
    FOR EACH ROW WHEN (NEW.broadcast_url <> '') EXECUTE FUNCTION broadcast_add_first_feed();

-- The slugs, in lower case, of broadcasts that were combined into another by
-- hand, so that links and overlays with them keep working.
CREATE TABLE broadcast_old_slugs (
    slug         TEXT PRIMARY KEY,
    broadcast_id INTEGER NOT NULL REFERENCES broadcasts(id) ON DELETE CASCADE
);
CREATE INDEX broadcast_old_slugs_broadcast_idx ON broadcast_old_slugs (broadcast_id);

CREATE FUNCTION broadcast_id_of_slug(of_slug TEXT) RETURNS INTEGER LANGUAGE sql STABLE AS $$
    SELECT COALESCE(
        (SELECT b.id FROM broadcasts b WHERE lower(b.slug) = lower(of_slug)),
        (SELECT o.broadcast_id FROM broadcast_old_slugs o WHERE o.slug = lower(of_slug)))
$$;

-- An event for each broadcast without one, which only a development database has.
WITH made AS (
    INSERT INTO irl_events (slug, name, start_date, end_date, added_by)
    SELECT 'broadcast-' || id, name, created_at::date, created_at::date, creator_id
    FROM broadcasts WHERE event_id IS NULL
    RETURNING id, slug
)
UPDATE broadcasts b SET event_id = made.id FROM made WHERE made.slug = 'broadcast-' || b.id;

-- Fails if an event has two, which were to be combined by hand before this.
DROP INDEX broadcasts_event_idx;
ALTER TABLE broadcasts
    ALTER COLUMN event_id SET NOT NULL,
    ADD CONSTRAINT broadcasts_event_key UNIQUE (event_id),
    DROP CONSTRAINT broadcasts_event_id_fkey,
    ADD CONSTRAINT broadcasts_event_id_fkey FOREIGN KEY (event_id) REFERENCES irl_events(id) ON DELETE RESTRICT;

COMMIT;
