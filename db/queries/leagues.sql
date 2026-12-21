-- League operations

-- name: CreateLeague :one
INSERT INTO leagues (uuid, name, description, slug, settings, is_active, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: GetLeagueByUUID :one
SELECT * FROM leagues WHERE uuid = $1;

-- name: GetLeagueBySlug :one
SELECT * FROM leagues WHERE LOWER(slug) = LOWER($1);

-- name: GetAllLeagues :many
SELECT * FROM leagues
WHERE (@active_only::boolean = false OR is_active = true)
ORDER BY name;

-- name: UpdateLeagueSettings :exec
UPDATE leagues
SET settings = $2, updated_at = NOW()
WHERE uuid = $1;

-- name: UpdateLeagueMetadata :exec
UPDATE leagues
SET name = $2, description = $3, updated_at = NOW()
WHERE uuid = $1;

-- name: SetCurrentSeason :exec
UPDATE leagues
SET current_season_id = $2, updated_at = NOW()
WHERE uuid = $1;

-- Season operations

-- name: CreateSeason :one
INSERT INTO league_seasons (uuid, league_id, season_number, start_date, end_date, status, promotion_formula, registration_notice_pending)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING *;

-- name: GetSeason :one
SELECT * FROM league_seasons WHERE uuid = $1;

-- name: GetCurrentSeason :one
SELECT ls.* FROM league_seasons ls
JOIN leagues l ON l.current_season_id = ls.uuid
WHERE l.uuid = $1;

-- name: GetPastSeasons :many
SELECT * FROM league_seasons
WHERE league_id = $1 AND status = 2  -- SeasonStatus.SEASON_COMPLETED
ORDER BY season_number DESC;

-- name: GetSeasonsByLeague :many
SELECT * FROM league_seasons
WHERE league_id = $1
ORDER BY season_number DESC;

-- name: GetRecentSeasons :many
SELECT * FROM league_seasons
WHERE league_id = $1
ORDER BY season_number DESC
LIMIT $2;

-- name: GetSeasonChampion :one
-- Get the champion (result = RESULT_CHAMPION in division 1) for a completed season
SELECT u.uuid as user_uuid, u.username
FROM league_standings ls
JOIN league_divisions ld ON ls.division_id = ld.uuid
JOIN users u ON ls.user_id = u.id
WHERE ld.season_id = $1
  AND ld.division_number = 1
  AND ls.result = 4;  -- RESULT_CHAMPION only

-- name: GetSeasonByLeagueAndNumber :one
SELECT * FROM league_seasons
WHERE league_id = $1 AND season_number = $2;

-- name: UpdateSeasonStatus :exec
UPDATE league_seasons
SET status = $2, updated_at = NOW()
WHERE uuid = $1;

-- name: UpdateSeasonDates :exec
UPDATE league_seasons
SET start_date = $2, end_date = $3, updated_at = NOW()
WHERE uuid = $1;

-- name: UpdateSeasonPromotionFormula :exec
UPDATE league_seasons
SET promotion_formula = $2, updated_at = NOW()
WHERE uuid = $1;

-- Task tracking queries for hourly runner idempotency

-- name: MarkSeasonClosed :exec
UPDATE league_seasons
SET closed_at = NOW(), updated_at = NOW()
WHERE uuid = $1;

-- name: MarkDivisionsPrepared :exec
UPDATE league_seasons
SET divisions_prepared_at = NOW(), updated_at = NOW()
WHERE uuid = $1;

-- name: MarkSeasonStarted :exec
UPDATE league_seasons
SET started_at = NOW(), updated_at = NOW()
WHERE uuid = $1;

-- name: MarkRegistrationOpened :exec
-- Marks when registration was opened for this season
UPDATE league_seasons
SET registration_opened_at = NOW(), updated_at = NOW()
WHERE uuid = $1;

-- name: MarkStartingSoonNotificationSent :exec
UPDATE league_seasons
SET starting_soon_notification_sent_at = NOW(), updated_at = NOW()
WHERE uuid = $1;

-- name: ClaimRegistrationNotice :execrows
-- Clears registration_notice_pending, in the transaction that writes the
-- registration-open messages. 0 rows: they were written already.
UPDATE league_seasons
SET registration_notice_pending = FALSE,
    registration_opened_at = COALESCE(registration_opened_at, NOW()),
    updated_at = NOW()
WHERE uuid = $1 AND registration_notice_pending;

-- name: ClaimStartingSoonNotice :execrows
-- Sets starting_soon_notification_sent_at, in the transaction that writes
-- the starting-soon messages. 0 rows: they were written already.
UPDATE league_seasons
SET starting_soon_notification_sent_at = NOW(), updated_at = NOW()
WHERE uuid = $1 AND starting_soon_notification_sent_at IS NULL;

-- name: ClaimSeasonStartedNotice :execrows
-- Marks every game of the season created (games_created_at, and started_at
-- if unset), in the transaction that writes the season-started messages.
-- 0 rows: they were written already.
UPDATE league_seasons
SET games_created_at = NOW(), started_at = COALESCE(started_at, NOW()),
    updated_at = NOW()
WHERE uuid = $1 AND games_created_at IS NULL;

-- name: MarkSeasonComplete :exec
UPDATE league_seasons
SET status = 2, actual_end_date = NOW(), updated_at = NOW()  -- SeasonStatus.SEASON_COMPLETED
WHERE uuid = $1;

-- Division operations

-- name: CreateDivision :one
INSERT INTO league_divisions (uuid, season_id, division_number, division_name, is_complete)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: GetDivision :one
SELECT * FROM league_divisions WHERE uuid = $1;

-- name: GetDivisionsBySeason :many
SELECT * FROM league_divisions
WHERE season_id = $1
ORDER BY division_number ASC;

-- name: MarkDivisionComplete :exec
UPDATE league_divisions
SET is_complete = true, updated_at = NOW()
WHERE uuid = $1;

-- name: DeleteDivision :exec
DELETE FROM league_divisions
WHERE uuid = $1;

-- name: UpdateDivisionNumber :exec
UPDATE league_divisions
SET division_number = $2, division_name = $3, updated_at = NOW()
WHERE uuid = $1;

-- Registration operations

-- name: RegisterPlayer :one
INSERT INTO league_registrations (user_id, season_id, division_id, registration_date, firsts_count, status, placement_status, previous_division_rank, seasons_away)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (user_id, season_id)
DO UPDATE SET
    division_id = EXCLUDED.division_id,
    firsts_count = EXCLUDED.firsts_count,
    status = EXCLUDED.status,
    placement_status = EXCLUDED.placement_status,
    previous_division_rank = EXCLUDED.previous_division_rank,
    seasons_away = EXCLUDED.seasons_away
RETURNING *;

-- name: UnregisterPlayer :exec
DELETE FROM league_registrations
WHERE season_id = $1 AND user_id = $2;

-- name: GetPlayerRegistration :one
SELECT * FROM league_registrations
WHERE season_id = $1 AND user_id = $2;

-- name: GetSeasonRegistrations :many
SELECT
    lr.*,
    u.uuid as user_uuid,
    u.username as username,
    ld.division_number as division_number
FROM league_registrations lr
JOIN users u ON lr.user_id = u.id
LEFT JOIN league_divisions ld ON lr.division_id = ld.uuid
WHERE lr.season_id = $1
ORDER BY lr.registration_date;

-- name: GetPreviousSeasonRegistrantsNotInCurrent :many
-- Get registrants from previous season who are NOT already registered in the new season
-- Used for sending registration open emails to past players
SELECT DISTINCT u.uuid, u.username, u.email
FROM league_registrations lr
JOIN users u ON lr.user_id = u.id
JOIN league_seasons prev_s ON lr.season_id = prev_s.uuid
WHERE prev_s.league_id = $1
  AND prev_s.season_number = $2
  AND NOT EXISTS (
    SELECT 1 FROM league_registrations lr2
    JOIN league_seasons new_s ON lr2.season_id = new_s.uuid
    WHERE lr2.user_id = lr.user_id
      AND new_s.league_id = $1
      AND new_s.season_number = $2 + 1
  );

-- name: GetDivisionRegistrations :many
SELECT lr.*, u.uuid as user_uuid, u.username FROM league_registrations lr
JOIN users u ON lr.user_id = u.id
WHERE lr.division_id = $1
-- user_id breaks ties: season start pairs players by their place in this
-- order, and a start cut off partway must pair them the same way again.
ORDER BY lr.registration_date, lr.user_id;

-- name: UpdatePlayerDivision :exec
UPDATE league_registrations
SET division_id = $1, firsts_count = $2
WHERE user_id = $3 AND season_id = $4;

-- name: UpdateRegistrationDivision :exec
UPDATE league_registrations
SET division_id = $2, firsts_count = $3, updated_at = NOW()
WHERE season_id = $1 AND user_id = $4;

-- name: UpdatePlacementStatus :exec
UPDATE league_registrations
SET placement_status = $2, previous_division_rank = $3, updated_at = NOW()
WHERE user_id = $1 AND season_id = $4;

-- name: UpdatePreviousDivisionRank :exec
UPDATE league_registrations
SET previous_division_rank = $2, updated_at = NOW()
WHERE user_id = $1 AND season_id = $3;

-- name: UpdatePlacementStatusWithSeasonsAway :exec
UPDATE league_registrations
SET placement_status = $2, previous_division_rank = $3, seasons_away = $4, updated_at = NOW()
WHERE user_id = $1 AND season_id = $5;

-- name: GetRegistrationsByDivision :many
SELECT * FROM league_registrations
WHERE division_id = $1
ORDER BY placement_status, previous_division_rank;

-- name: GetPlayerSeasonHistory :many
SELECT lr.*, ls.season_number, ls.league_id
FROM league_registrations lr
JOIN league_seasons ls ON lr.season_id = ls.uuid
WHERE lr.user_id = $1
  AND (@league_id::uuid IS NULL OR ls.league_id = @league_id)
ORDER BY ls.season_number DESC;

-- name: GetLeagueRoster :many
-- Get all players across all seasons of a league with their division and standings.
-- LEFT JOIN on divisions so players registered but not yet placed are included.
SELECT
    u.uuid as user_uuid,
    u.username,
    ls.season_number,
    COALESCE(ld.division_number, 0) as division_number,
    COALESCE(lst.wins, 0) as wins,
    COALESCE(lst.losses, 0) as losses,
    COALESCE(lst.draws, 0) as draws,
    COALESCE(lst.spread, 0) as spread,
    COALESCE(lst.result, 0) as result,
    COALESCE(lst.timeouts, 0) as timeouts
FROM league_registrations lr
JOIN users u ON lr.user_id = u.id
JOIN league_seasons ls ON lr.season_id = ls.uuid
LEFT JOIN league_divisions ld ON lr.division_id = ld.uuid
LEFT JOIN league_standings lst ON lst.division_id = ld.uuid AND lst.user_id = lr.user_id
WHERE ls.league_id = $1
ORDER BY u.username, ls.season_number;

-- Standings operations

-- name: UpsertStanding :exec
-- Note: rank column is not upserted - it's calculated on-demand from wins/losses/draws/spread
INSERT INTO league_standings (division_id, user_id, wins, losses, draws, spread, games_played, games_remaining, result,
    total_score, total_opponent_score, total_bingos, total_opponent_bingos, total_turns, high_turn, high_game, timeouts, blanks_played,
    total_tiles_played, total_opponent_tiles_played, total_mistake_index, games_analyzed, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, NOW())
ON CONFLICT (division_id, user_id)
DO UPDATE SET
    wins = EXCLUDED.wins,
    losses = EXCLUDED.losses,
    draws = EXCLUDED.draws,
    spread = EXCLUDED.spread,
    games_played = EXCLUDED.games_played,
    games_remaining = EXCLUDED.games_remaining,
    result = EXCLUDED.result,
    total_score = EXCLUDED.total_score,
    total_opponent_score = EXCLUDED.total_opponent_score,
    total_bingos = EXCLUDED.total_bingos,
    total_opponent_bingos = EXCLUDED.total_opponent_bingos,
    total_turns = EXCLUDED.total_turns,
    high_turn = EXCLUDED.high_turn,
    high_game = EXCLUDED.high_game,
    timeouts = EXCLUDED.timeouts,
    blanks_played = EXCLUDED.blanks_played,
    total_tiles_played = EXCLUDED.total_tiles_played,
    total_opponent_tiles_played = EXCLUDED.total_opponent_tiles_played,
    -- total_mistake_index and games_analyzed are deliberately not updated:
    -- they are owned by RefreshDivisionMistakeIndex, and copying back a value
    -- read earlier would undo a refresh that ran in between.
    updated_at = NOW();

-- name: UpdateStandingResult :exec
-- Updates only the result (outcome) field for a standing without touching other stats
UPDATE league_standings
SET result = $3, updated_at = NOW()
WHERE division_id = $1 AND user_id = $2;

-- name: GetStandings :many
-- Note: rank column is deprecated and not queried. Sorting is done in Go code.
SELECT ls.id, ls.division_id, ls.user_id, ls.wins, ls.losses, ls.draws,
       ls.spread, ls.games_played, ls.games_remaining, ls.result, ls.updated_at,
       ls.total_score, ls.total_opponent_score, ls.total_bingos, ls.total_opponent_bingos,
       ls.total_turns, ls.high_turn, ls.high_game, ls.timeouts, ls.blanks_played,
       ls.total_tiles_played, ls.total_opponent_tiles_played,
       ls.total_mistake_index, ls.games_analyzed,
       u.uuid as user_uuid, u.username
FROM league_standings ls
JOIN users u ON ls.user_id = u.id
WHERE ls.division_id = $1;

-- name: GetPlayerStanding :one
SELECT * FROM league_standings
WHERE division_id = $1 AND user_id = $2;

-- name: RefreshDivisionMistakeIndex :exec
-- Rebuilds total_mistake_index and games_analyzed for every standing in a
-- division from the jobs' summary columns, so a refresh is idempotent and
-- repairs any earlier drift. Each game counts once, using its newest job that
-- has both players' mistake indexes. A requeued job keeps its old columns
-- until the new result lands (ResetAnalysisJobKeepResult), so the game stays
-- counted during reanalysis, whatever the job's status.
WITH latest AS (
    SELECT DISTINCT ON (aj.game_id)
        g.player0_id,
        g.player1_id,
        aj.player0_mistake_index AS mi0,
        aj.player1_mistake_index AS mi1
    FROM analysis_jobs aj
    JOIN games g ON g.uuid = aj.game_id
    WHERE g.league_division_id = sqlc.arg(division_id)::uuid
      AND aj.player0_mistake_index IS NOT NULL
      AND aj.player1_mistake_index IS NOT NULL
    ORDER BY aj.game_id, aj.created_at DESC
),
per_player AS (
    SELECT player0_id AS user_id, mi0 AS mi FROM latest WHERE player0_id IS NOT NULL
    UNION ALL
    SELECT player1_id AS user_id, mi1 AS mi FROM latest WHERE player1_id IS NOT NULL
),
totals AS (
    SELECT user_id, SUM(mi) AS total, COUNT(*)::INT AS n
    FROM per_player
    GROUP BY user_id
)
UPDATE league_standings ls
SET total_mistake_index = COALESCE(t.total, 0),
    games_analyzed = COALESCE(t.n, 0),
    updated_at = NOW()
FROM league_standings cur
LEFT JOIN totals t ON t.user_id = cur.user_id
WHERE ls.id = cur.id
  AND cur.division_id = sqlc.arg(division_id)::uuid;

-- name: GetSeasonOpponentMistakeIndex :many
-- Sums, per player, the mistake index their opponents scored in the season's
-- analyzed games. It counts the same games as RefreshDivisionMistakeIndex
-- (each game once, its newest job with both players' indexes), so dividing
-- by n gives the average opponent mistake index over the player's analyzed
-- games. Players come from game_players rather than games: its rows are
-- small and stay cached, while reading old seasons' games rows was slow.
--
-- The season's game_players rows are read once, through the season index, and
-- used both to pick the games and to name their players. Looking the players
-- up again by game_uuid walked game_players_pkey once per game, and for an old
-- season those index pages are cold: about 0.5 ms a game, most of a second
-- for a full season.
WITH season_players AS (
    SELECT gp.game_uuid, gp.player_id, gp.player_index
    FROM game_players gp
    WHERE gp.league_season_id = sqlc.arg(season_id)::uuid
),
latest AS (
    SELECT DISTINCT ON (aj.game_id)
        aj.game_id,
        aj.player0_mistake_index AS mi0,
        aj.player1_mistake_index AS mi1
    FROM analysis_jobs aj
    WHERE aj.game_id IN (SELECT sp.game_uuid FROM season_players sp)
      AND aj.player0_mistake_index IS NOT NULL
      AND aj.player1_mistake_index IS NOT NULL
    ORDER BY aj.game_id, aj.created_at DESC
)
SELECT sp.player_id::INT AS user_id,
       SUM(CASE sp.player_index WHEN 0 THEN l.mi1 ELSE l.mi0 END)::FLOAT8 AS total,
       COUNT(*)::INT AS n
FROM latest l
JOIN season_players sp ON sp.game_uuid = l.game_id
GROUP BY sp.player_id;

-- name: DeleteDivisionStandings :exec
DELETE FROM league_standings
WHERE division_id = $1;

-- name: IncrementStandingsAtomic :exec
-- Atomically increment standings for a player after a game completes
-- This avoids race conditions by using database-level arithmetic
INSERT INTO league_standings (division_id, user_id, wins, losses, draws, spread, games_played, games_remaining, result,
    total_score, total_opponent_score, total_bingos, total_opponent_bingos, total_turns, high_turn, high_game, timeouts, blanks_played,
    total_tiles_played, total_opponent_tiles_played, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, 1, $7, 0, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, NOW())
ON CONFLICT (division_id, user_id)
DO UPDATE SET
    wins = league_standings.wins + EXCLUDED.wins,
    losses = league_standings.losses + EXCLUDED.losses,
    draws = league_standings.draws + EXCLUDED.draws,
    spread = league_standings.spread + EXCLUDED.spread,
    games_played = league_standings.games_played + 1,
    games_remaining = GREATEST(league_standings.games_remaining - 1, 0),
    total_score = league_standings.total_score + EXCLUDED.total_score,
    total_opponent_score = league_standings.total_opponent_score + EXCLUDED.total_opponent_score,
    total_bingos = league_standings.total_bingos + EXCLUDED.total_bingos,
    total_opponent_bingos = league_standings.total_opponent_bingos + EXCLUDED.total_opponent_bingos,
    total_turns = league_standings.total_turns + EXCLUDED.total_turns,
    high_turn = GREATEST(league_standings.high_turn, EXCLUDED.high_turn),
    high_game = GREATEST(league_standings.high_game, EXCLUDED.high_game),
    timeouts = league_standings.timeouts + EXCLUDED.timeouts,
    blanks_played = league_standings.blanks_played + EXCLUDED.blanks_played,
    total_tiles_played = league_standings.total_tiles_played + EXCLUDED.total_tiles_played,
    total_opponent_tiles_played = league_standings.total_opponent_tiles_played + EXCLUDED.total_opponent_tiles_played,
    updated_at = NOW();

-- Game queries for league games

-- name: GetLeagueGames :many
SELECT
    id, created_at, updated_at, deleted_at, uuid,
    player0_id, player1_id, timers, started, game_end_reason,
    winner_idx, loser_idx, history, stats, quickdata,
    tournament_data, tournament_id, ready_flag, meta_events, type,
    game_request, player_on_turn, league_id, season_id, league_division_id
FROM games
WHERE league_division_id = $1
ORDER BY created_at;

-- name: GetLeagueGamesByStatus :many
SELECT
    id, created_at, updated_at, deleted_at, uuid,
    player0_id, player1_id, timers, started, game_end_reason,
    winner_idx, loser_idx, history, stats, quickdata,
    tournament_data, tournament_id, ready_flag, meta_events, type,
    game_request, player_on_turn, league_id, season_id, league_division_id
FROM games g
WHERE g.league_division_id = $1
  AND (@include_finished::boolean = true
       OR EXISTS (SELECT 1 FROM ongoing_games o WHERE o.game_uuid = g.uuid))
ORDER BY g.created_at;

-- name: CountDivisionGamesComplete :one
SELECT COUNT(*) FROM games
WHERE league_division_id = $1 AND game_end_reason != 0;

-- name: CountDivisionGamesTotal :one
SELECT COUNT(*) FROM games
WHERE league_division_id = $1;

-- name: GetUnfinishedLeagueGames :many
SELECT
    o.game_uuid as game_id,
    o.player0_id,
    o.player1_id
FROM ongoing_games o
WHERE o.season_id = $1;

-- name: GetUnfinishedDivisionGames :many
-- Get unfinished games for a specific division (lightweight: just player IDs)
SELECT
    o.player0_id,
    o.player1_id
FROM ongoing_games o
WHERE o.league_division_id = $1;

-- name: GetStandingsForDivisions :many
-- Batched GetStandings for a whole season: fetch every listed division's
-- standings in one query, ordered by division_number so the caller can split
-- the flat result into contiguous per-division buckets (groupByDivision).
-- Reuses idx_league_standings_division_id via = ANY. Row shape matches
-- GetStandings; sorting within a division is still done in Go.
SELECT ls.id, ls.division_id, ls.user_id, ls.wins, ls.losses, ls.draws,
       ls.spread, ls.games_played, ls.games_remaining, ls.result, ls.updated_at,
       ls.total_score, ls.total_opponent_score, ls.total_bingos, ls.total_opponent_bingos,
       ls.total_turns, ls.high_turn, ls.high_game, ls.timeouts, ls.blanks_played,
       ls.total_tiles_played, ls.total_opponent_tiles_played,
       ls.total_mistake_index, ls.games_analyzed,
       u.uuid as user_uuid, u.username
FROM league_standings ls
JOIN users u ON ls.user_id = u.id
JOIN league_divisions d ON d.uuid = ls.division_id
WHERE ls.division_id = ANY(@division_ids::uuid[])
ORDER BY d.division_number;

-- name: GetDivisionRegistrationsForDivisions :many
-- Batched GetDivisionRegistrations for a whole season, ordered by
-- division_number then registration_date (preserving the single-division
-- order within each division). Reuses idx_league_registrations_division_id
-- via = ANY.
SELECT lr.*, u.uuid as user_uuid, u.username
FROM league_registrations lr
JOIN users u ON lr.user_id = u.id
JOIN league_divisions d ON d.uuid = lr.division_id
WHERE lr.division_id = ANY(@division_ids::uuid[])
ORDER BY d.division_number, lr.registration_date, lr.user_id;

-- name: GetUnfinishedGamesForDivisions :many
-- Batched GetUnfinishedDivisionGames for a whole season. Adds league_division_id
-- to the projection (the single-division query omits it) so the flat result can
-- be split by division. Ordered by division_number to align with the
-- divisions list.
SELECT o.league_division_id AS division_id,
       o.player0_id,
       o.player1_id
FROM ongoing_games o
JOIN league_divisions d ON d.uuid = o.league_division_id
WHERE o.league_division_id = ANY(@division_ids::uuid[])
ORDER BY d.division_number;

-- name: GetSeasonZeroMoveGames :many
-- Get all in-progress games in a season that have zero moves
-- Uses timers field: if lu (last update) == ts (time started), no moves have been made
-- This helps league managers identify players who haven't started their games
SELECT
    g.uuid as game_uuid,
    g.created_at,
    g.player0_id,
    g.player1_id,
    u_player0.uuid as player0_uuid,
    u_player0.username as player0_username,
    u_player1.uuid as player1_uuid,
    u_player1.username as player1_username,
    g.league_division_id as division_id
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
INNER JOIN users u_player0 ON g.player0_id = u_player0.id
INNER JOIN users u_player1 ON g.player1_id = u_player1.id
WHERE o.season_id = $1
  AND (g.timers->>'lu')::bigint = (g.timers->>'ts')::bigint
ORDER BY g.created_at ASC;

-- name: GetSeasonPlayersWithUnstartedGames :many
-- Get players who are on turn but haven't made their first move yet
-- Groups by player to show who needs reminders
SELECT
    u.uuid as user_uuid,
    u.username,
    COUNT(*) as unstarted_game_count
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
INNER JOIN users u ON (
    (o.on_turn = 0 AND u.id = o.player0_id) OR
    (o.on_turn = 1 AND u.id = o.player1_id)
)
WHERE o.season_id = $1
  AND (g.timers->>'lu')::bigint = (g.timers->>'ts')::bigint
GROUP BY u.uuid, u.username
ORDER BY unstarted_game_count DESC, u.username;

-- name: GetForceFinishedGamesMissingPlayers :many
-- Find force-finished or adjudicated games in a season that are missing game_players rows
-- This is used by the repair tool to backfill missing data
SELECT
    g.uuid as game_id,
    g.player0_id,
    g.player1_id,
    g.game_end_reason
FROM games g
LEFT JOIN game_players gp ON g.uuid = gp.game_uuid
WHERE g.season_id = $1
  AND g.game_end_reason IN (8, 9)  -- FORCE_FORFEIT or ADJUDICATED
  AND gp.game_uuid IS NULL;  -- No game_players rows exist

-- name: GetDivisionGameResults :many
SELECT
    g.uuid,
    g.player0_id,
    g.player1_id,
    gp0.score as player0_score,
    gp1.score as player1_score,
    gp0.won as player0_won,
    gp1.won as player1_won,
    gp0.game_end_reason
FROM games g
INNER JOIN game_players gp0 ON g.uuid = gp0.game_uuid AND gp0.player_index = 0
INNER JOIN game_players gp1 ON g.uuid = gp1.game_uuid AND gp1.player_index = 1
WHERE g.league_division_id = $1
  AND gp0.game_end_reason != 0  -- Only finished games
  AND gp0.game_end_reason != 5  -- Exclude ABORTED
  AND gp0.game_end_reason != 7; -- Exclude CANCELLED

-- name: GetDivisionGamesWithStats :many
-- Get all finished games for a division including the stats JSON blob
-- Used for recalculating extended standings stats from historical games
SELECT
    g.uuid,
    g.player0_id,
    g.player1_id,
    gp0.score as player0_score,
    gp1.score as player1_score,
    gp0.won as player0_won,
    gp1.won as player1_won,
    gp0.game_end_reason,
    g.stats
FROM games g
INNER JOIN game_players gp0 ON g.uuid = gp0.game_uuid AND gp0.player_index = 0
INNER JOIN game_players gp1 ON g.uuid = gp1.game_uuid AND gp1.player_index = 1
WHERE g.league_division_id = $1
  AND gp0.game_end_reason != 0  -- Only finished games
  AND gp0.game_end_reason != 5  -- Exclude ABORTED
  AND gp0.game_end_reason != 7; -- Exclude CANCELLED

-- name: GetDivisionCrosstableGames :many
-- Every game of a division that is in progress or finished (not aborted or
-- canceled), for the cross-table. Finished games take their scores from
-- game_players; games in progress take theirs, and the tiles left, from their
-- ongoing row, or their turn rows if it doesn't have them yet.
SELECT
    g.uuid AS game_uuid,
    u0.uuid AS player0_uuid,
    u1.uuid AS player1_uuid,
    g.game_end_reason,
    g.winner_idx,
    g.player_on_turn,
    COALESCE(gp0.score, 0)::INT AS player0_score,
    COALESCE(gp1.score, 0)::INT AS player1_score,
    o.score0 AS live_score0, o.score1 AS live_score1, o.tiles_unplayed,
    (CASE WHEN g.game_end_reason = 0 AND o.score0 IS NULL THEN (SELECT array_agg(COALESCE(t.event_bin, convert_to(t.event::text, 'UTF8')) ORDER BY t.turn_idx) FROM game_turns t WHERE t.game_uuid = g.uuid) END)::bytea[] AS turn_events,
    COALESCE(o.letter_distribution, '')::text AS letter_distribution
FROM games g
LEFT JOIN ongoing_games o ON o.game_uuid = g.uuid
INNER JOIN users u0 ON g.player0_id = u0.id
INNER JOIN users u1 ON g.player1_id = u1.id
LEFT JOIN game_players gp0 ON g.uuid = gp0.game_uuid AND gp0.player_index = 0
LEFT JOIN game_players gp1 ON g.uuid = gp1.game_uuid AND gp1.player_index = 1
WHERE g.league_division_id = @division_id::uuid
  AND g.game_end_reason NOT IN (5, 7); -- ABORTED, CANCELLED

-- name: GetGameLeagueInfo :one
SELECT
    g.league_division_id,
    g.season_id,
    g.league_id,
    g.player0_id,
    g.player1_id,
    gp0.score as player0_score,
    gp1.score as player1_score,
    gp0.won as player0_won,
    gp1.won as player1_won,
    gp0.game_end_reason
FROM games g
LEFT JOIN game_players gp0 ON g.uuid = gp0.game_uuid AND gp0.player_index = 0
LEFT JOIN game_players gp1 ON g.uuid = gp1.game_uuid AND gp1.player_index = 1
WHERE g.uuid = $1;

-- name: GetPlayerSeasonGames :many
-- Get finished games for a specific player in a season with scores from game_players table
-- Optimized to use idx_game_players_player_league_season composite index
SELECT
    gp_player.game_uuid,
    g.created_at,
    g.updated_at,
    gp_player.player_id,
    gp_player.score as player_score,
    gp_player.opponent_score,
    gp_player.won,
    gp_player.game_end_reason,
    u_opponent.uuid as opponent_uuid,
    u_opponent.username as opponent_username,
    -- This player's mistake index from the latest completed analysis of the
    -- game, picking the right playerSummaries entry by this player's slot.
    -- has_mistake_index is false when the game has not been analyzed yet, which
    -- lets the caller tell "unanalyzed" apart from a genuine 0 (a perfect game).
    (mi.mistake_index IS NOT NULL)::boolean AS has_mistake_index,
    COALESCE(mi.mistake_index, 0) AS player_mistake_index,
    -- The opponent's, from the same kind of lookup by the opponent's slot.
    (omi.mistake_index IS NOT NULL)::boolean AS has_opponent_mistake_index,
    COALESCE(omi.mistake_index, 0) AS opponent_mistake_index
FROM game_players gp_player
INNER JOIN games g ON gp_player.game_uuid = g.uuid
INNER JOIN users u_opponent ON gp_player.opponent_id = u_opponent.id
LEFT JOIN LATERAL (
    SELECT (CASE gp_player.player_index WHEN 0 THEN aj.player0_mistake_index
                                        ELSE aj.player1_mistake_index END)::DOUBLE PRECISION AS mistake_index
    FROM analysis_jobs aj
    WHERE aj.game_id = gp_player.game_uuid
      AND aj.status = 'completed'
      AND CASE gp_player.player_index WHEN 0 THEN aj.player0_mistake_index
                                      ELSE aj.player1_mistake_index END IS NOT NULL
    ORDER BY aj.completed_at DESC
    LIMIT 1
) mi ON true
LEFT JOIN LATERAL (
    SELECT (CASE gp_player.player_index WHEN 0 THEN aj.player1_mistake_index
                                        ELSE aj.player0_mistake_index END)::DOUBLE PRECISION AS mistake_index
    FROM analysis_jobs aj
    WHERE aj.game_id = gp_player.game_uuid
      AND aj.status = 'completed'
      AND CASE gp_player.player_index WHEN 0 THEN aj.player1_mistake_index
                                      ELSE aj.player0_mistake_index END IS NOT NULL
    ORDER BY aj.completed_at DESC
    LIMIT 1
) omi ON true
WHERE gp_player.player_id = (SELECT id FROM users WHERE users.uuid = @user_uuid)
  AND gp_player.league_season_id = @season_id
ORDER BY gp_player.created_at DESC;

-- name: GetPlayerSeasonInProgressGames :many
-- Get in-progress games for a specific player in a season
SELECT
    g.uuid as game_uuid,
    g.created_at,
    g.updated_at,
    g.player0_id,
    g.player1_id,
    u_player0.uuid as player0_uuid,
    u_player0.username as player0_username,
    u_player1.uuid as player1_uuid,
    u_player1.username as player1_username,
    g.player_on_turn,
    -- The running scores and tiles, from the ongoing row; the turn rows only
    -- for a game whose row doesn't have them yet.
    o.score0, o.score1, o.tiles_played0, o.tiles_played1, o.tiles_unplayed,
    (CASE WHEN o.score0 IS NULL THEN (SELECT array_agg(COALESCE(t.event_bin, convert_to(t.event::text, 'UTF8')) ORDER BY t.turn_idx) FROM game_turns t WHERE t.game_uuid = g.uuid) END)::bytea[] AS turn_events,
    o.letter_distribution,
    g.timers,
    g.game_request
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
INNER JOIN users u_player0 ON g.player0_id = u_player0.id
INNER JOIN users u_player1 ON g.player1_id = u_player1.id
WHERE o.season_id = @season_id
  -- On ongoing_games' player indexes, so only this player's games are joined.
  AND (o.player0_id = (SELECT id FROM users WHERE users.uuid = @user_uuid::text)
       OR o.player1_id = (SELECT id FROM users WHERE users.uuid = @user_uuid::text))
ORDER BY g.created_at DESC;

-- name: GetPlayerSeasonOpponents :many
-- Get distinct opponents for a player in a season (from games table)
SELECT DISTINCT
    (CASE
        WHEN u_player0.uuid = @user_uuid THEN u_player1.username
        ELSE u_player0.username
    END)::text as opponent_username
FROM games g
INNER JOIN users u_player0 ON g.player0_id = u_player0.id
INNER JOIN users u_player1 ON g.player1_id = u_player1.id
WHERE g.season_id = @season_id
  AND (u_player0.uuid = @user_uuid OR u_player1.uuid = @user_uuid)
ORDER BY opponent_username;

-- name: GetDivisionTimeBankStatus :many
-- Get time bank status for all players with active games in a division
-- Returns users who have at least one game where it's their turn and their
-- effective time bank (accounting for deficit from main time) is below threshold
-- Effective time bank = stored_tb + MIN(effective_tr, 0)
-- This matches the adjudicator's calculation in timeRanOut()
SELECT
    u.id as user_id,
    u.uuid as user_uuid,
    u.username,
    COUNT(*) as low_timebank_game_count
FROM ongoing_games o
JOIN games g ON g.uuid = o.game_uuid
JOIN users u ON (
    (o.on_turn = 0 AND u.id = o.player0_id) OR
    (o.on_turn = 1 AND u.id = o.player1_id)
)
WHERE o.league_division_id = @division_id
  AND g.timers->'tb' IS NOT NULL
  AND jsonb_array_length(g.timers->'tb') = 2
  AND (
    -- Effective time bank = stored_tb + MIN(effective_tr, 0)
    (g.timers->'tb'->(g.player_on_turn))::bigint +
    LEAST(
        (g.timers->'tr'->(g.player_on_turn))::bigint -
        (sqlc.arg(now_ms)::bigint - (g.timers->>'lu')::bigint),
        0
    )
  ) < sqlc.arg(threshold_ms)::bigint
GROUP BY u.id, u.uuid, u.username;

-- name: AddTimeBankSinglePlayer :one
-- Add time bank to only the specified player's side in their in-progress games
-- The ongoing_games row gets the same timers in the same statement: it must
-- not disagree with games, and the correspondence adjudicator reads its timers.
-- Returns the number of games updated, as :execrows did.
WITH updated AS (
    UPDATE games g
    SET timers = jsonb_set(
        g.timers,
        -- text[]: jsonb_set takes a path array, and a CASE of bare literals is
        -- text, which made this query fail every time before the cast.
        (CASE WHEN o.player0_id = @player_id THEN '{tb,0}' ELSE '{tb,1}' END)::text[],
        to_jsonb((g.timers->'tb'->(CASE WHEN o.player0_id = @player_id THEN 0 ELSE 1 END))::bigint + @additional_ms::bigint)
    ),
    updated_at = NOW()
    FROM ongoing_games o
    WHERE o.game_uuid = g.uuid
      AND o.season_id = @season_id
      AND (o.player0_id = @player_id OR o.player1_id = @player_id)
      AND g.timers->'tb' IS NOT NULL
      AND jsonb_array_length(g.timers->'tb') = 2
    RETURNING g.uuid, g.timers
), ongoing AS (
    UPDATE ongoing_games o
    SET timers = updated.timers
    FROM updated
    WHERE o.game_uuid = updated.uuid
)
SELECT COUNT(*)::bigint FROM updated;

-- name: AddTimeBankPlayerAndOpponent :one
-- Add time bank to both sides of a player's in-progress games
-- The ongoing_games row gets the same timers in the same statement: it must
-- not disagree with games, and the correspondence adjudicator reads its timers.
-- Returns the number of games updated, as :execrows did.
WITH updated AS (
    UPDATE games g
    SET timers = jsonb_set(
        jsonb_set(g.timers, '{tb,0}', to_jsonb((g.timers->'tb'->0)::bigint + @additional_ms::bigint)),
        '{tb,1}',
        to_jsonb((g.timers->'tb'->1)::bigint + @additional_ms::bigint)
    ),
    updated_at = NOW()
    FROM ongoing_games o
    WHERE o.game_uuid = g.uuid
      AND o.season_id = @season_id
      AND (o.player0_id = @player_id OR o.player1_id = @player_id)
      AND g.timers->'tb' IS NOT NULL
      AND jsonb_array_length(g.timers->'tb') = 2
    RETURNING g.uuid, g.timers
), ongoing AS (
    UPDATE ongoing_games o
    SET timers = updated.timers
    FROM updated
    WHERE o.game_uuid = updated.uuid
)
SELECT COUNT(*)::bigint FROM updated;

-- name: AddTimeBankAllPlayers :one
-- Add time bank to all in-progress games in a season
-- The ongoing_games row gets the same timers in the same statement: it must
-- not disagree with games, and the correspondence adjudicator reads its timers.
-- Returns the number of games updated, as :execrows did.
WITH updated AS (
    UPDATE games g
    SET timers = jsonb_set(
        jsonb_set(g.timers, '{tb,0}', to_jsonb((g.timers->'tb'->0)::bigint + @additional_ms::bigint)),
        '{tb,1}',
        to_jsonb((g.timers->'tb'->1)::bigint + @additional_ms::bigint)
    ),
    updated_at = NOW()
    FROM ongoing_games o
    WHERE o.game_uuid = g.uuid
      AND o.season_id = @season_id
      AND g.timers->'tb' IS NOT NULL
      AND jsonb_array_length(g.timers->'tb') = 2
    RETURNING g.uuid, g.timers
), ongoing AS (
    UPDATE ongoing_games o
    SET timers = updated.timers
    FROM updated
    WHERE o.game_uuid = updated.uuid
)
SELECT COUNT(*)::bigint FROM updated;

-- name: GetPlayerUnfinishedSeasonGames :many
-- Get all unfinished (ongoing) games for a specific player in a season.
-- Used when cancelling a cheater's results to find games that need to be force-forfeited.
SELECT o.game_uuid as game_id, o.player0_id, o.player1_id
FROM ongoing_games o
WHERE o.season_id = @season_id
  AND (o.player0_id = @player_id OR o.player1_id = @player_id);

-- name: GetPlayerLeagueH2H :many
-- Get head-to-head records for a player against all opponents across all seasons of a league.
-- Uses idx_game_players_player_league_season partial index for efficient lookups.
SELECT
    u_opp.uuid as opponent_uuid,
    u_opp.username as opponent_username,
    SUM(CASE WHEN gp.won = true THEN 1 ELSE 0 END)::int as wins,
    SUM(CASE WHEN gp.won = false THEN 1 ELSE 0 END)::int as losses,
    SUM(CASE WHEN gp.won IS NULL THEN 1 ELSE 0 END)::int as draws,
    SUM(gp.score - gp.opponent_score)::int as spread
FROM game_players gp
JOIN league_seasons ls ON gp.league_season_id = ls.uuid
JOIN users u_opp ON gp.opponent_id = u_opp.id
WHERE gp.player_id = (SELECT id FROM users WHERE users.uuid = @user_uuid)
  AND ls.league_id = @league_id
  AND gp.game_end_reason NOT IN (0, 5, 7)
GROUP BY u_opp.uuid, u_opp.username;

-- name: GetPlayerLeagueH2HPerSeason :many
-- Get per-season head-to-head game details for a player across all seasons of a league.
-- Returns one row per game (not aggregated), with season number and game-level detail.
SELECT
    u_opp.uuid as opponent_uuid,
    ls.season_number,
    gp.won,
    gp.score as player_score,
    gp.opponent_score,
    gp.game_end_reason
FROM game_players gp
JOIN league_seasons ls ON gp.league_season_id = ls.uuid
JOIN users u_opp ON gp.opponent_id = u_opp.id
WHERE gp.player_id = (SELECT id FROM users WHERE users.uuid = @user_uuid)
  AND ls.league_id = @league_id
  AND gp.game_end_reason NOT IN (0, 5, 7)
ORDER BY ls.season_number, u_opp.uuid;

-- name: PenalizePlayerSeasonGames :execrows
-- Penalize a cheater's games in a season:
-- Lower the cheater's score to (opponent_score - 100), keeping the honest player's score.
-- Only applies to games where the cheater didn't already lose by >= 100 points.
-- Updates game_players rows for both the cheater and their opponents,
-- and updates the games table winner_idx/loser_idx for flipped results.
WITH games_to_penalize AS (
    SELECT gp_src.game_uuid
    FROM game_players gp_src
    WHERE gp_src.player_id = @cheater_id
      AND gp_src.league_season_id = @season_id
      AND gp_src.game_end_reason NOT IN (0, 5, 7)
      AND (gp_src.won IS DISTINCT FROM false OR (gp_src.opponent_score - gp_src.score) < 100)
),
cheater_update AS (
    UPDATE game_players gp
    SET score = gp.opponent_score - 100,
        won = false,
        updated_at = NOW()
    FROM games_to_penalize gtp
    WHERE gp.game_uuid = gtp.game_uuid
      AND gp.player_id = @cheater_id
    RETURNING gp.game_uuid
),
opponent_update AS (
    UPDATE game_players gp
    SET opponent_score = gp.score - 100,
        won = true,
        updated_at = NOW()
    FROM games_to_penalize gtp
    WHERE gp.game_uuid = gtp.game_uuid
      AND gp.opponent_id = @cheater_id
    RETURNING gp.game_uuid
),
-- Their stats are exported again, with the result changed
-- (pkg/finishedgames).
requeue AS (
    INSERT INTO finished_games (game_uuid)
    SELECT game_uuid FROM games_to_penalize
    ON CONFLICT (game_uuid) DO UPDATE
       SET queued_at = NOW(), exported_at = NULL, attempts = 0,
           last_error = '', next_attempt_at = NOW()
)
-- games.updated_at stays when the game ended: the stats database dates the
-- game by it, and the re-export the penalty queues must match the first.
UPDATE games g
SET winner_idx = CASE WHEN g.player0_id = @cheater_id THEN 1 ELSE 0 END,
    loser_idx = CASE WHEN g.player0_id = @cheater_id THEN 0 ELSE 1 END
FROM games_to_penalize gtp
WHERE g.uuid = gtp.game_uuid;

-- name: GetDivisionGamePlayers :many
-- Every game in a division, with its players and whether it started, for a
-- season start carrying on after being cut off.
SELECT uuid, player0_id, player1_id, started FROM games
WHERE league_division_id = $1;
