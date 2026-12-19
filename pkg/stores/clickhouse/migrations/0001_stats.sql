-- Game stats and rating history (docs/stats_redesign_plan.md).
--
-- Every row is a fact about one game, recomputed from the game's history by
-- pkg/gamestats: the live exporter and the backfill write the same rows, and
-- writing one again replaces it. Aggregates are computed at query time.
--
-- ended_at is the game's last move (its timers' lu), which nothing rewrites.
-- It is in the sorting keys, so it has to be the same on every export: never
-- use games.updated_at, which a league penalty changes.

-- One row per player per finished game.
CREATE TABLE IF NOT EXISTS player_games (
    user_id            UInt32,                  -- users.id
    ended_at           DateTime,
    game_uuid          String,
    started_at         DateTime,                -- game creation
    is_bot             Bool,                    -- this player; bots stay out of leaderboards
    opponent_id        UInt32,
    opponent_is_bot    Bool,
    went_first         Bool,
    score              Int16,                   -- the board's, from the history
    opp_score          Int16,
    result             Enum8('loss' = 0, 'win' = 1, 'draw' = 2),  -- the official one
    result_adjusted    Bool,                    -- official result isn't the board's
                                                -- (a league penalty)
    end_reason         LowCardinality(String),
    lexicon            LowCardinality(String),
    rating_key         LowCardinality(String),  -- entity.ToVariantKey
    variant            LowCardinality(String),
    time_control       LowCardinality(String),  -- ultrablitz … corres
    challenge_rule     LowCardinality(String),
    rated              Bool,
    game_mode          LowCardinality(String),  -- realtime / correspondence
    tournament_id      String,
    division           LowCardinality(String),
    round              Int16,                   -- -1 outside a tournament
    league_season_id   Nullable(UUID),
    league_division_id Nullable(UUID),
    game_events        UInt16,                  -- both players': too few, and a win
                                                -- means nothing (a quick resign)
    turns              UInt16,
    plays              UInt16,
    exchanges          UInt16,
    passes             UInt16,
    bingos             UInt16,
    tiles_played       UInt16,
    blanks_played      UInt16,
    high_turn          Int16,
    high_turn_word     String,
    phonies_played     UInt16,
    phonies_challenged_off UInt16,
    phony_points       Int16,                   -- scored with phonies left on the board:
                                                -- queries leave out games where it's a
                                                -- big share of the score (gibberish games)
    challenges_made    UInt16,
    challenges_won     UInt16,
    time_used_ms       Int64,
    clock_left_ms      Int64,                   -- at the end; < 0 in overtime
    went_out           Bool,
    end_rack_points    Int16,                   -- gained (> 0) or given (< 0)
    max_lead           Int16,                   -- largest lead after any event
    max_deficit        Int16,                   -- largest deficit, as a positive
    stats_version      UInt16                   -- pkg/gamestats; bump to recompute
) ENGINE = ReplacingMergeTree(stats_version)
PARTITION BY toYear(ended_at)
ORDER BY (user_id, ended_at, game_uuid);

ALTER TABLE player_games ADD INDEX IF NOT EXISTS tournament tournament_id TYPE bloom_filter GRANULARITY 4;

ALTER TABLE player_games ADD INDEX IF NOT EXISTS league_division league_division_id TYPE bloom_filter GRANULARITY 4;

-- One row per event of a finished game, belonging to the player who made it.
CREATE TABLE IF NOT EXISTS turns (
    user_id         UInt32,
    ended_at        DateTime,                   -- the game's
    game_uuid       String,
    turn_idx        UInt16,                     -- the event's index in the game
    lexicon         LowCardinality(String),
    kind            Enum8('play' = 1, 'exchange' = 2, 'pass' = 3,
                          'challenge_bonus' = 4, 'phony_returned' = 5,
                          'challenge_turn_loss' = 6, 'end_rack_points' = 7,
                          'end_rack_penalty' = 8, 'time_penalty' = 9,
                          'challenge' = 10),
    score           Int16,
    cumulative      Int16,
    opp_cumulative  Int16,
    word            String,                     -- the main word
    words_formed    Array(String),
    phony_words     Array(String),              -- which of words_formed are invalid
    phony           Nullable(Bool),             -- NULL: the lexicon's word list is gone
    challenged      Bool,
    tiles           String,                     -- as played, '.' for a board tile
    n_tiles         UInt8,
    tiles_in_bag    UInt8,                      -- before the move
    is_bingo        Bool,
    blanks          UInt8,
    word_len        UInt8,                      -- the main word, in tiles
    combinations    UInt64,                     -- bingos only: ways to draw the main
                                                -- word's tiles from a full bag
    row             UInt8,
    col             UInt8,
    vertical        Bool,
    rack            String,
    ms_used         Int64,
    stats_version   UInt16
) ENGINE = ReplacingMergeTree(stats_version)
PARTITION BY toYYYYMM(ended_at)
ORDER BY (user_id, ended_at, game_uuid, turn_idx);

ALTER TABLE turns ADD INDEX IF NOT EXISTS word word TYPE bloom_filter GRANULARITY 4;

-- One row per rated game per player per rating system (docs/ratings_plan.md).
-- v1, the ratings given until 2026-11-30, comes from quickdata, once; v2
-- before the switch comes from the rerate tool, and after it from the
-- ratings outbox as games end. The key has no time in it: the same game's row
-- can come from more than one source, whose end times may differ by a
-- second, and it must replace, not duplicate.
CREATE TABLE IF NOT EXISTS rating_history (
    user_id         UInt32,
    system_version  UInt16,
    rating_key      LowCardinality(String),     -- the pool this system rated it in
    game_uuid       String,
    ts              DateTime,                   -- the game's end
    lexicon         LowCardinality(String),
    variant         LowCardinality(String),
    time_control    LowCardinality(String),
    rating_before   Float32,
    rating_after    Float32,
    rd_after        Nullable(Float32),          -- NULL in v1: quickdata has none
    volatility_after Nullable(Float32)
) ENGINE = ReplacingMergeTree
PARTITION BY system_version                     -- a rerun can drop its system's rows
ORDER BY (user_id, system_version, rating_key, game_uuid);

-- One row per rating system. The graph shows the newest one whose live_from
-- has passed; a game shows the rating from the system live when it ended.
CREATE TABLE IF NOT EXISTS rating_systems (
    system_version  UInt16,
    name            String,
    live_from       Nullable(DateTime),         -- NULL until it goes live
    notes           String
) ENGINE = ReplacingMergeTree
ORDER BY system_version;

-- Rows with the same version replace each other, so this can run twice.
INSERT INTO rating_systems (system_version, name, live_from, notes) VALUES
    (1, 'Glicko-2, 2020–2026', '2020-08-15 00:00:00', 'The ratings players saw until the switch. From quickdata; no RD.'),
    (2, 'Glicko-2, fixed bots', '2026-11-30 03:27:22', 'Bots at fixed ratings, a flatter curve. Before the switch, a replay of every rated game.');

-- Computer analysis, one row per player per analyzed game.
CREATE TABLE IF NOT EXISTS game_analysis (
    user_id          UInt32,
    ended_at         DateTime,
    game_uuid        String,
    mistake_index    Float32,
    analysis_version UInt16,
    analyzed_at      DateTime
) ENGINE = ReplacingMergeTree(analyzed_at)
ORDER BY (user_id, ended_at, game_uuid);
