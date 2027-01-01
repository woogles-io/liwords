BEGIN;

-- New ratings on their way to ClickHouse's rating_history (pkg/finishedgames):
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

-- Finished games, each waiting for what happens to it after it ends
-- (pkg/finishedgames): its history archived to S3, its stats exported to
-- ClickHouse if it is rated, and then its turn rows deleted, which it is read
-- from until then. Written in the transaction that ends the game
-- (GameStore.Set); a league penalty queues a game again, to re-export it.
-- A row goes when all of that is done, so this only holds the games in
-- between.
CREATE TABLE finished_games (
    game_uuid       TEXT PRIMARY KEY,
    queued_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    exported_at     TIMESTAMPTZ,      -- its stats in ClickHouse, or none to export
    attempts        INTEGER NOT NULL DEFAULT 0,
    last_error      TEXT NOT NULL DEFAULT '',
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX finished_games_due_idx ON finished_games (next_attempt_at);

-- Finished games that still have turn rows: those whose archival hadn't
-- finished when this ran, which it used to do in the background at game end.
INSERT INTO finished_games (game_uuid)
SELECT DISTINCT t.game_uuid
  FROM game_turns t
  JOIN games g ON g.uuid = t.game_uuid
 WHERE g.game_end_reason <> 0
ON CONFLICT (game_uuid) DO NOTHING;

COMMIT;
