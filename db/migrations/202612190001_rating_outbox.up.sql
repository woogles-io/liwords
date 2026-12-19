BEGIN;

-- New ratings on their way to ClickHouse's rating_history (pkg/statsexport):
-- written in the transaction that rates a game (UpdateRatings), deleted once
-- ClickHouse has them. Postgres keeps no rating history: each player's
-- current rating is in profiles, and the history is in ClickHouse.
CREATE TABLE rating_outbox (
    id               BIGSERIAL PRIMARY KEY,
    game_uuid        TEXT NOT NULL,
    user_id          INTEGER NOT NULL,          -- users.id
    system_version   SMALLINT NOT NULL,         -- the rating system that rated it
    rating_key       TEXT NOT NULL,             -- the pool
    lexicon          TEXT NOT NULL,
    variant          TEXT NOT NULL,
    time_control     TEXT NOT NULL,
    rating_before    DOUBLE PRECISION NOT NULL,
    rating_after     DOUBLE PRECISION NOT NULL,
    rd_after         DOUBLE PRECISION NOT NULL,
    volatility_after DOUBLE PRECISION NOT NULL,
    ended_at         TIMESTAMPTZ NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- The stats export reads finished games by when their game_players rows last
-- changed. Production has had this index since 2026-01 (made by hand: see
-- 202601250107); this makes it everywhere else.
CREATE INDEX IF NOT EXISTS idx_game_players_updated_at ON game_players (updated_at);

COMMIT;
