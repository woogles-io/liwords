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

-- The slugs, in lower case, of broadcasts that were combined into another, so
-- that links and overlays with them keep working.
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

-- Moves everything of one broadcast into another and deletes it, for when their
-- events turn out to be the same one. Feeds of the same address become one. If
-- both show a game of the same table, the finished one is shown, or else that
-- of the broadcast that stays; the other is still in the event. A slot whose
-- name is taken gets a number.
CREATE FUNCTION combine_broadcasts(from_id INTEGER, into_id INTEGER) RETURNS VOID LANGUAGE plpgsql AS $$
DECLARE
    f         RECORD;
    s         RECORD;
    same      INTEGER;
    n         INTEGER;
    from_name TEXT;
    into_name TEXT;
BEGIN
    PERFORM 1 FROM broadcasts WHERE id IN (from_id, into_id) ORDER BY id FOR UPDATE;
    SELECT name INTO STRICT from_name FROM broadcasts WHERE id = from_id;
    SELECT name INTO STRICT into_name FROM broadcasts WHERE id = into_id;

    FOR s IN SELECT a.slot_name FROM broadcast_slots a
             JOIN broadcast_slots b ON b.broadcast_id = into_id AND b.slot_name = a.slot_name
             WHERE a.broadcast_id = from_id LOOP
        n := 2;
        WHILE EXISTS (SELECT 1 FROM broadcast_slots
                      WHERE broadcast_id IN (from_id, into_id) AND slot_name = s.slot_name || '-' || n) LOOP
            n := n + 1;
        END LOOP;
        UPDATE broadcast_slots SET slot_name = s.slot_name || '-' || n
        WHERE broadcast_id = from_id AND slot_name = s.slot_name;
        UPDATE user_obs_slots SET target_slot_name = s.slot_name || '-' || n
        WHERE target_broadcast_id = from_id AND target_slot_name = s.slot_name;
    END LOOP;

    FOR f IN SELECT id, url FROM broadcast_feeds WHERE broadcast_id = from_id ORDER BY id LOOP
        SELECT id INTO same FROM broadcast_feeds WHERE broadcast_id = into_id AND url = f.url;
        IF same IS NULL THEN
            UPDATE broadcast_feeds SET label = into_name WHERE broadcast_id = into_id AND label = '';
            UPDATE broadcast_feeds
            SET broadcast_id = into_id, label = CASE WHEN label = '' THEN from_name ELSE label END
            WHERE id = f.id;
            CONTINUE;
        END IF;
        DELETE FROM broadcast_games g USING broadcast_games o
        WHERE g.feed_id = same AND o.feed_id = f.id
          AND (g.division, g.round, g.table_number) = (o.division, o.round, o.table_number)
          AND g.completed_at IS NULL AND o.completed_at IS NOT NULL;
        DELETE FROM broadcast_games g USING broadcast_games o
        WHERE g.feed_id = f.id AND o.feed_id = same
          AND (g.division, g.round, g.table_number) = (o.division, o.round, o.table_number);
        UPDATE broadcast_games       SET feed_id = same, broadcast_id = into_id WHERE feed_id = f.id;
        UPDATE broadcast_slots       SET feed_id = same, broadcast_id = into_id WHERE feed_id = f.id;
        UPDATE broadcast_submissions SET feed_id = same, broadcast_id = into_id WHERE feed_id = f.id;
        INSERT INTO broadcast_division_settings
        SELECT same, d.division, d.lexicon, d.letter_distribution, d.challenge_rule
        FROM broadcast_division_settings d WHERE d.feed_id = f.id
        ON CONFLICT DO NOTHING;
        UPDATE broadcast_feeds k
        SET format = o.format, raw_gz = o.raw_gz, content_hash = o.content_hash,
            current_round = o.current_round, fetched_at = o.fetched_at, changed_at = o.changed_at
        FROM broadcast_feeds o
        WHERE k.id = same AND o.id = f.id AND o.raw_gz IS NOT NULL
          AND (k.raw_gz IS NULL OR k.fetched_at < o.fetched_at);
    END LOOP;

    INSERT INTO broadcast_directors SELECT into_id, user_id FROM broadcast_directors
    WHERE broadcast_id = from_id ON CONFLICT DO NOTHING;
    INSERT INTO broadcast_annotators SELECT into_id, user_id FROM broadcast_annotators
    WHERE broadcast_id = from_id ON CONFLICT DO NOTHING;
    UPDATE user_obs_slots SET target_broadcast_id = into_id WHERE target_broadcast_id = from_id;
    UPDATE broadcast_old_slugs SET broadcast_id = into_id WHERE broadcast_id = from_id;
    INSERT INTO broadcast_old_slugs SELECT lower(slug), into_id FROM broadcasts WHERE id = from_id
    ON CONFLICT (slug) DO UPDATE SET broadcast_id = EXCLUDED.broadcast_id;
    UPDATE broadcasts b
    SET active = b.active OR o.active,
        description = COALESCE(NULLIF(b.description, ''), o.description),
        games_version = b.games_version + o.games_version + 1, updated_at = NOW()
    FROM broadcasts o WHERE b.id = into_id AND o.id = from_id;
    DELETE FROM broadcasts WHERE id = from_id;
END $$;

-- An event for each broadcast without one, which only a development database has.
WITH made AS (
    INSERT INTO irl_events (slug, name, start_date, end_date, added_by)
    SELECT 'broadcast-' || id, name, created_at::date, created_at::date, creator_id
    FROM broadcasts WHERE event_id IS NULL
    RETURNING id, slug
)
UPDATE broadcasts b SET event_id = made.id FROM made WHERE made.slug = 'broadcast-' || b.id;

SELECT combine_broadcasts(b.id, first.id)
FROM broadcasts b
JOIN (SELECT event_id, MIN(id) AS id FROM broadcasts GROUP BY event_id) first
  ON first.event_id = b.event_id AND first.id <> b.id
ORDER BY b.id;

-- Lekki Classics 2026. LSC2026's address was changed during the event from the
-- file of division A and the kiddies to that of division B, so most of its games
-- are of the feed that was lekkiclassics2026a's. One was claimed before the
-- event, is blank, and is of no pairing.
DELETE FROM broadcast_games WHERE game_uuid = '7Gfst7exdyWjWq7RAYgims';
WITH feeds AS (
    SELECT a.id AS a, b.id AS b
    FROM broadcasts c
    JOIN broadcast_feeds a ON a.broadcast_id = c.id AND a.url LIKE '%/lekkiclassics2026a/html/tourney.js'
    JOIN broadcast_feeds b ON b.broadcast_id = c.id AND b.url LIKE '%/lekkiclassics2026b/html/tourney.js'
    WHERE c.slug = 'LSC2026'
), labels AS (
    UPDATE broadcast_feeds f
    SET label = CASE WHEN f.id = feeds.a THEN 'Div A and Kiddies' ELSE 'Div B' END,
        challenge_rule = CASE WHEN f.challenge_rule = 0 THEN 4 ELSE f.challenge_rule END
    FROM feeds WHERE f.id IN (feeds.a, feeds.b)
)
UPDATE broadcast_games g SET feed_id = feeds.a
FROM feeds
WHERE g.feed_id = feeds.b AND (g.round, g.table_number) NOT IN ((12, 2), (13, 9), (18, 1));

DROP INDEX broadcasts_event_idx;
ALTER TABLE broadcasts
    ALTER COLUMN event_id SET NOT NULL,
    ADD CONSTRAINT broadcasts_event_key UNIQUE (event_id),
    DROP CONSTRAINT broadcasts_event_id_fkey,
    ADD CONSTRAINT broadcasts_event_id_fkey FOREIGN KEY (event_id) REFERENCES irl_events(id) ON DELETE RESTRICT;

COMMIT;
