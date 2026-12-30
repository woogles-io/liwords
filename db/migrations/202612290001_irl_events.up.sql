-- Real-life events (tournaments, club nights, casual matches), which annotated
-- games, broadcasts and collections point to. "irl_event", as "event" already
-- means a move of a game here.
BEGIN;

CREATE TABLE irl_events (
    id          BIGSERIAL PRIMARY KEY,
    uuid        UUID UNIQUE NOT NULL DEFAULT gen_random_uuid(),
    slug        TEXT NOT NULL,
    name        TEXT NOT NULL,
    kind        TEXT NOT NULL DEFAULT 'tournament'
        CHECK (kind IN ('tournament', 'club', 'casual')),
    start_date  DATE NOT NULL,
    end_date    DATE NOT NULL,
    location    TEXT NOT NULL DEFAULT '',
    lexicon     TEXT NOT NULL DEFAULT '',
    -- Who made it, or picked it from another site. An event that has a primary
    -- source is that site's: this gives no right to edit it.
    added_by    BIGINT REFERENCES users(id) ON DELETE SET NULL,
    -- Set when this was a duplicate: its slug leads to the other.
    merged_into BIGINT REFERENCES irl_events(id),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (end_date >= start_date)
);
CREATE UNIQUE INDEX irl_events_slug_lower_key ON irl_events (lower(slug));
CREATE INDEX irl_events_start_date_idx ON irl_events (start_date DESC) WHERE merged_into IS NULL;
CREATE INDEX irl_events_merged_into_idx ON irl_events (merged_into) WHERE merged_into IS NOT NULL;

-- What an event is on other sites, or as a Woogles tournament. Its primary
-- source, if it has one, owns its name, dates, location and lexicon: only a
-- sync writes them. An event without one is handmade, and can be edited.
CREATE TABLE irl_event_sources (
    id          BIGSERIAL PRIMARY KEY,
    event_id    BIGINT NOT NULL REFERENCES irl_events(id) ON DELETE CASCADE,
    source      TEXT NOT NULL,
    external_id TEXT NOT NULL,
    url         TEXT NOT NULL DEFAULT '',
    is_primary  BOOLEAN NOT NULL DEFAULT FALSE,
    -- The listing as last read (irlevents/sources.Listing).
    data        JSONB NOT NULL DEFAULT '{}'::jsonb,
    synced_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_error  TEXT NOT NULL DEFAULT '',
    UNIQUE (source, external_id)
);
CREATE INDEX irl_event_sources_event_idx ON irl_event_sources (event_id);
CREATE UNIQUE INDEX irl_event_sources_primary_key ON irl_event_sources (event_id) WHERE is_primary;

-- The annotated games of an event. Several can be of one real game.
CREATE TABLE irl_event_games (
    game_uuid    TEXT PRIMARY KEY,
    event_id     BIGINT NOT NULL REFERENCES irl_events(id) ON DELETE CASCADE,
    division     TEXT NOT NULL DEFAULT '',
    round        INTEGER,
    table_number INTEGER,
    added_by     BIGINT REFERENCES users(id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX irl_event_games_event_idx ON irl_event_games (event_id);

ALTER TABLE broadcasts ADD COLUMN event_id BIGINT REFERENCES irl_events(id) ON DELETE SET NULL;
CREATE INDEX broadcasts_event_idx ON broadcasts (event_id) WHERE event_id IS NOT NULL;
ALTER TABLE collections ADD COLUMN event_id BIGINT REFERENCES irl_events(id) ON DELETE SET NULL;
CREATE INDEX collections_event_idx ON collections (event_id) WHERE event_id IS NOT NULL;

INSERT INTO permissions (code, description)
VALUES ('can_manage_events', 'Can edit handmade real-life events, merge duplicates and fix their sources.');
INSERT INTO role_permissions (role_id, permission_id)
VALUES ((SELECT id FROM roles WHERE name = 'Manager'),
        (SELECT id FROM permissions WHERE code = 'can_manage_events'));

-- A handmade event for each broadcast with games. Broadcast slugs are unique
-- ignoring case, so they serve as the events'.
INSERT INTO irl_events (slug, name, start_date, end_date, lexicon, added_by)
SELECT b.slug, b.name,
       COALESCE(b.poll_start_time, b.created_at)::date,
       GREATEST(COALESCE(b.poll_end_time, b.poll_start_time, b.created_at),
                COALESCE(b.poll_start_time, b.created_at))::date,
       b.lexicon, b.creator_id
FROM broadcasts b
WHERE EXISTS (SELECT 1 FROM broadcast_games g WHERE g.broadcast_id = b.id);

UPDATE broadcasts b SET event_id = e.id
FROM irl_events e
WHERE e.slug = b.slug
  AND EXISTS (SELECT 1 FROM broadcast_games g WHERE g.broadcast_id = b.id);

INSERT INTO irl_event_games (game_uuid, event_id, division, round, table_number, added_by, created_at)
SELECT g.game_uuid, b.event_id, g.division, g.round, g.table_number, g.annotator_user_id, g.created_at
FROM broadcast_games g
JOIN broadcasts b ON b.id = g.broadcast_id;

COMMIT;
