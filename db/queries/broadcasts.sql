-- name: CreateBroadcast :one
-- Makes a broadcast of an event, with its first feed, and its creator as a
-- director. Returns no rows if there is no such event.
WITH e AS (
    SELECT irl_events.id FROM irl_events
    WHERE irl_events.uuid = @event_uuid AND merged_into IS NULL
    FOR SHARE
), b AS (
    INSERT INTO broadcasts (uuid, slug, name, description, creator_id, event_id)
    SELECT @uuid, @slug, @name, @description, @creator_id::int, e.id
    FROM e
    RETURNING id, uuid, created_at, creator_id
), d AS (
    INSERT INTO broadcast_directors (broadcast_id, user_id) SELECT b.id, b.creator_id FROM b
), f AS (
    INSERT INTO broadcast_feeds (broadcast_id, url, url_format, poll_interval_seconds,
        poll_start_time, poll_end_time, lexicon, letter_distribution, challenge_rule)
    SELECT b.id, @url, @url_format, @poll_interval_seconds,
        @poll_start_time, @poll_end_time, @lexicon, @letter_distribution, @challenge_rule
    FROM b
    RETURNING id
)
SELECT b.id, b.uuid, b.created_at, f.id AS feed_id FROM b, f;

-- name: GetEventToBroadcast :one
SELECT e.slug, e.name, EXISTS (SELECT 1 FROM broadcasts b WHERE b.event_id = e.id) AS has_broadcast,
       EXISTS (SELECT 1 FROM irl_event_sources s
               WHERE s.event_id = e.id AND s.source = 'woogles_tournament') AS has_tournament
FROM irl_events e
WHERE e.uuid = @uuid AND e.merged_into IS NULL;

-- name: DeleteBroadcast :exec
-- Its slots, stored feed, directors, annotators and submissions go with it. The
-- games it shows are only taken off it: they stay in its event.
DELETE FROM broadcasts WHERE id = @id;

-- name: GetBroadcastBySlug :one
-- Also by the slug of a broadcast since combined into it.
SELECT b.id, b.uuid, b.slug, b.name, b.description, b.board_layout,
       b.creator_id, b.active, b.created_at, b.updated_at,
       u.username as creator_username
FROM broadcasts b
JOIN users u ON b.creator_id = u.id
WHERE b.id = broadcast_id_of_slug(@slug);

-- name: GetBroadcastByUUID :one
SELECT b.id, b.uuid, b.slug, b.name, b.description, b.board_layout,
       b.creator_id, b.active, b.created_at, b.updated_at,
       u.username as creator_username
FROM broadcasts b
JOIN users u ON b.creator_id = u.id
WHERE b.uuid = $1;

-- name: UpdateBroadcast :exec
UPDATE broadcasts
SET name = @name, description = @description, active = @active, updated_at = NOW()
WHERE id = @id;

-- name: ListBroadcastFeeds :many
-- A broadcast's feeds, the first one first. One is over if its time is up or
-- its tournament here has finished.
SELECT f.id, f.broadcast_id, f.label, f.url, f.url_format,
       f.poll_interval_seconds, f.poll_start_time, f.poll_end_time,
       f.lexicon, f.letter_distribution, f.challenge_rule,
       f.content_hash, f.current_round, f.fetched_at,
       f.last_error, f.last_error_at, f.consecutive_failures,
       (COALESCE(f.poll_end_time < NOW(), FALSE)
        OR EXISTS (SELECT 1 FROM tournaments t
                   WHERE f.url_format = 'woogles_tournament'
                     AND t.uuid = f.url AND t.is_finished))::boolean AS is_over
FROM broadcast_feeds f
WHERE f.broadcast_id = $1
ORDER BY f.id;

-- name: AddBroadcastFeed :one
INSERT INTO broadcast_feeds (broadcast_id, label, url, url_format, poll_interval_seconds,
    poll_start_time, poll_end_time, lexicon, letter_distribution, challenge_rule)
VALUES (@broadcast_id, @label, @url, @url_format, @poll_interval_seconds,
    @poll_start_time, @poll_end_time, @lexicon, @letter_distribution, @challenge_rule)
RETURNING id;

-- name: LabelBroadcastFeed :exec
UPDATE broadcast_feeds SET label = @label WHERE id = @id;

-- name: UpdateBroadcastFeed :exec
UPDATE broadcast_feeds
SET label = @label, url = @url, url_format = @url_format,
    poll_interval_seconds = @poll_interval_seconds,
    poll_start_time = @poll_start_time, poll_end_time = @poll_end_time,
    lexicon = @lexicon, letter_distribution = @letter_distribution,
    challenge_rule = @challenge_rule,
    -- Poll a new address, format or interval within the poller's next tick.
    next_poll_at = CASE
        WHEN url <> @url OR url_format <> @url_format
          OR poll_interval_seconds <> @poll_interval_seconds
        THEN NULL ELSE next_poll_at END
WHERE id = @id;

-- name: RemoveBroadcastFeed :execrows
-- Returns 0 rows if it has games, slots or submissions waiting, or is the
-- broadcast's only one.
DELETE FROM broadcast_feeds f
WHERE f.id = @id
  AND EXISTS (SELECT 1 FROM broadcast_feeds o WHERE o.broadcast_id = f.broadcast_id AND o.id <> f.id)
  AND NOT EXISTS (SELECT 1 FROM broadcast_games g WHERE g.feed_id = f.id)
  AND NOT EXISTS (SELECT 1 FROM broadcast_slots s WHERE s.feed_id = f.id)
  AND NOT EXISTS (SELECT 1 FROM broadcast_submissions m WHERE m.feed_id = f.id AND NOT m.declined);

-- name: ListDivisionSettings :many
SELECT d.* FROM broadcast_division_settings d
JOIN broadcast_feeds f ON f.id = d.feed_id
WHERE f.broadcast_id = $1
ORDER BY d.feed_id, d.division;

-- name: SaveDivisionSettings :exec
INSERT INTO broadcast_division_settings (feed_id, division, lexicon, letter_distribution, challenge_rule)
VALUES (@feed_id, @division, @lexicon, @letter_distribution, @challenge_rule)
ON CONFLICT (feed_id, division) DO UPDATE
SET lexicon = EXCLUDED.lexicon, letter_distribution = EXCLUDED.letter_distribution,
    challenge_rule = EXCLUDED.challenge_rule;

-- name: DeleteDivisionSettings :exec
DELETE FROM broadcast_division_settings WHERE feed_id = @feed_id AND division = @division;

-- name: GetActiveBroadcasts :many
-- With what the listings show of its first feed, and every lexicon in use.
SELECT b.id, b.uuid, b.slug, b.name, b.description, b.board_layout,
       b.creator_id, b.active, b.created_at, b.updated_at,
       u.username as creator_username,
       f.url, f.url_format, f.poll_interval_seconds, f.poll_start_time, f.poll_end_time,
       f.lexicon, f.letter_distribution, f.challenge_rule,
       f.current_round AS feed_current_round,
       ARRAY(SELECT x.lexicon FROM (
                 SELECT o.lexicon FROM broadcast_feeds o WHERE o.broadcast_id = b.id
                 UNION
                 SELECT d.lexicon FROM broadcast_division_settings d
                 JOIN broadcast_feeds o ON o.id = d.feed_id WHERE o.broadcast_id = b.id
             ) x ORDER BY x.lexicon)::text[] AS lexicons,
       EXISTS (SELECT 1 FROM user_roles ur
               JOIN role_permissions rp ON rp.role_id = ur.role_id
               JOIN permissions p ON p.id = rp.permission_id
               WHERE ur.user_id = b.creator_id
                 AND p.code IN ('can_create_broadcasts', 'admin_all_access')) AS announced
FROM broadcasts b
JOIN users u ON b.creator_id = u.id
JOIN broadcast_feeds f
    ON f.id = (SELECT MIN(o.id) FROM broadcast_feeds o WHERE o.broadcast_id = b.id)
WHERE b.active = true
ORDER BY b.created_at DESC;

-- name: GetAllBroadcasts :many
-- With what the listings show of its first feed, and every lexicon in use.
SELECT b.id, b.uuid, b.slug, b.name, b.description, b.board_layout,
       b.creator_id, b.active, b.created_at, b.updated_at,
       u.username as creator_username,
       f.url, f.url_format, f.poll_interval_seconds, f.poll_start_time, f.poll_end_time,
       f.lexicon, f.letter_distribution, f.challenge_rule,
       f.current_round AS feed_current_round,
       ARRAY(SELECT x.lexicon FROM (
                 SELECT o.lexicon FROM broadcast_feeds o WHERE o.broadcast_id = b.id
                 UNION
                 SELECT d.lexicon FROM broadcast_division_settings d
                 JOIN broadcast_feeds o ON o.id = d.feed_id WHERE o.broadcast_id = b.id
             ) x ORDER BY x.lexicon)::text[] AS lexicons,
       EXISTS (SELECT 1 FROM user_roles ur
               JOIN role_permissions rp ON rp.role_id = ur.role_id
               JOIN permissions p ON p.id = rp.permission_id
               WHERE ur.user_id = b.creator_id
                 AND p.code IN ('can_create_broadcasts', 'admin_all_access')) AS announced
FROM broadcasts b
JOIN users u ON b.creator_id = u.id
JOIN broadcast_feeds f
    ON f.id = (SELECT MIN(o.id) FROM broadcast_feeds o WHERE o.broadcast_id = b.id)
ORDER BY b.active DESC, b.created_at DESC;

-- name: ClaimFeedForPolling :one
-- Claims the feed most overdue for a poll, moving its next_poll_at on, so that
-- with several servers each feed is polled once per interval. Returns no rows
-- when nothing is due.
UPDATE broadcast_feeds f
SET next_poll_at = NOW() + make_interval(secs => GREATEST(f.poll_interval_seconds, 30))
FROM broadcasts b
WHERE b.id = f.broadcast_id AND f.id = (
    SELECT due.id FROM broadcast_feeds due
    JOIN broadcasts of_b ON of_b.id = due.broadcast_id
    WHERE of_b.active
      AND (due.poll_start_time IS NULL OR due.poll_start_time <= NOW())
      AND (due.poll_end_time IS NULL OR due.poll_end_time >= NOW())
      AND (due.next_poll_at IS NULL OR due.next_poll_at <= NOW())
    ORDER BY due.next_poll_at NULLS FIRST
    LIMIT 1
    FOR UPDATE OF due SKIP LOCKED
)
RETURNING f.id, f.url, f.url_format, b.uuid AS broadcast_uuid, b.slug;

-- name: GetBroadcastOfTournament :one
-- The broadcast that a tournament here feeds.
SELECT b.id, b.slug
FROM broadcast_feeds f JOIN broadcasts b ON b.id = f.broadcast_id
WHERE f.url_format = 'woogles_tournament' AND f.url = @tournament_id;

-- name: GetEventOfTournament :one
-- The event of a tournament here, or else the one its broadcast is in.
SELECT e.slug, (SELECT COUNT(*) FROM irl_event_games g WHERE g.event_id = e.id)::int AS games
FROM irl_events e
WHERE e.id = COALESCE(
    (SELECT s.event_id FROM irl_event_sources s
     WHERE s.source = 'woogles_tournament' AND s.external_id = @tournament_id),
    (SELECT b.event_id FROM broadcast_feeds f JOIN broadcasts b ON b.id = f.broadcast_id
     WHERE f.url_format = 'woogles_tournament' AND f.url = @tournament_id));

-- name: BroadcastEnded :one
-- Whether it was switched off, or all its feeds are over (see
-- ListBroadcastFeeds).
SELECT (NOT b.active OR NOT EXISTS (
    SELECT 1 FROM broadcast_feeds f
    WHERE f.broadcast_id = b.id AND NOT (
        COALESCE(f.poll_end_time < NOW(), FALSE)
        OR EXISTS (SELECT 1 FROM tournaments t
                   WHERE f.url_format = 'woogles_tournament'
                     AND t.uuid = f.url AND t.is_finished))
))::boolean AS ended
FROM broadcasts b
WHERE b.id = @id;

-- name: PollFeedOfTournament :exec
-- Makes the feed of a tournament here due, now that it has changed.
UPDATE broadcast_feeds SET next_poll_at = NULL
WHERE url_format = 'woogles_tournament' AND url = @tournament_id
  AND next_poll_at IS NOT NULL;

-- name: GetBroadcastVersion :one
-- What a broadcast's cached responses depend on: the stored feeds, and the
-- claims, slots and annotations (games_version). The id tells a broadcast from
-- a deleted one that had its slug.
SELECT b.id, b.games_version,
       ARRAY(SELECT f.id FROM broadcast_feeds f WHERE f.broadcast_id = b.id ORDER BY f.id)::int[] AS feed_ids,
       ARRAY(SELECT f.content_hash FROM broadcast_feeds f WHERE f.broadcast_id = b.id ORDER BY f.id)::text[] AS feed_hashes
FROM broadcasts b
WHERE b.id = broadcast_id_of_slug(@slug);

-- name: GetFeedHash :one
SELECT content_hash FROM broadcast_feeds WHERE id = $1;

-- name: GetStoredFeed :one
SELECT format, raw_gz, content_hash FROM broadcast_feeds
WHERE id = $1 AND raw_gz IS NOT NULL;

-- name: MarkFeedUnchanged :execrows
-- Records a successful poll that fetched what is already stored. Returns 0
-- rows when the stored feed differs (or there is none), and the caller saves.
UPDATE broadcast_feeds
SET fetched_at = NOW(), last_error = '', consecutive_failures = 0
WHERE id = $1 AND content_hash = $2;

-- name: SaveFeed :execrows
-- Returns 0 rows if its address was changed while it was being fetched.
UPDATE broadcast_feeds
SET format = @format, raw_gz = @raw_gz, content_hash = @content_hash,
    current_round = @current_round,
    fetched_at = NOW(), changed_at = NOW(),
    last_error = '', consecutive_failures = 0
WHERE id = @id AND url = @url AND url_format = @format;

-- name: RecordFeedError :exec
-- Keeps the stored feed: pages go on serving it.
UPDATE broadcast_feeds
SET last_error = @last_error, last_error_at = NOW(),
    consecutive_failures = consecutive_failures + 1
WHERE id = @id;

-- name: BumpBroadcastGamesVersion :exec
UPDATE broadcasts SET games_version = games_version + 1 WHERE id = $1;

-- name: AddBroadcastDirector :exec
INSERT INTO broadcast_directors (broadcast_id, user_id)
VALUES ($1, $2)
ON CONFLICT DO NOTHING;

-- name: RemoveBroadcastDirector :exec
DELETE FROM broadcast_directors
WHERE broadcast_id = $1 AND user_id = $2;

-- name: GetBroadcastDirectors :many
-- Its own directors, and the full directors of the tournaments here that feed
-- it.
SELECT u.username, bool_or(d.of_tournament)::boolean AS of_tournament
FROM (
    SELECT bd.user_id, false AS of_tournament FROM broadcast_directors bd WHERE bd.broadcast_id = @broadcast_id
    UNION ALL
    SELECT td.user_id, true FROM broadcast_feeds f
    JOIN tournaments t ON t.uuid = f.url
    JOIN tournament_directors td ON td.tournament_id = t.id AND td.role = 'director'
    WHERE f.broadcast_id = @broadcast_id AND f.url_format = 'woogles_tournament'
) d
JOIN users u ON u.id = d.user_id
GROUP BY u.id, u.username
ORDER BY u.username;

-- name: IsBroadcastDirector :one
-- As GetBroadcastDirectors.
SELECT (EXISTS(
    SELECT 1 FROM broadcast_directors bd
    WHERE bd.broadcast_id = @broadcast_id AND bd.user_id = @user_id
) OR EXISTS(
    SELECT 1 FROM broadcast_feeds f
    JOIN tournaments t ON t.uuid = f.url
    JOIN tournament_directors td ON td.tournament_id = t.id AND td.role = 'director'
    WHERE f.broadcast_id = @broadcast_id AND f.url_format = 'woogles_tournament'
      AND td.user_id = @user_id
))::boolean AS is_director;

-- name: AddBroadcastAnnotator :exec
INSERT INTO broadcast_annotators (broadcast_id, user_id)
VALUES ($1, $2)
ON CONFLICT DO NOTHING;

-- name: RemoveBroadcastAnnotator :exec
DELETE FROM broadcast_annotators
WHERE broadcast_id = $1 AND user_id = $2;

-- name: GetBroadcastAnnotators :many
SELECT u.uuid, u.username
FROM broadcast_annotators ba
JOIN users u ON ba.user_id = u.id
WHERE ba.broadcast_id = $1;

-- name: IsBroadcastAnnotator :one
SELECT EXISTS(
    SELECT 1 FROM broadcast_annotators
    WHERE broadcast_id = $1 AND user_id = $2
) as is_annotator;

-- name: CreateBroadcastGame :one
INSERT INTO broadcast_games (broadcast_id, game_uuid, division, round, table_number,
    annotator_user_id, claimed_at, feed_id)
VALUES ($1, $2, $3, $4, $5, $6, NOW(), $7)
RETURNING id;

-- name: GetBroadcastGamesForRound :many
SELECT bg.id, bg.broadcast_id, bg.feed_id, bg.game_uuid, bg.division, bg.round, bg.table_number,
       bg.annotator_user_id, bg.claimed_at, bg.created_at,
       bg.stats, bg.stats_computed_at, bg.completed_at,
       u.username AS annotator_username, bg.origin,
       COALESCE(NULLIF(bg.feed_player1, ''), gd.document->'players'->0->>'realName', '')::text AS player1_name,
       COALESCE(NULLIF(bg.feed_player2, ''), gd.document->'players'->1->>'realName', '')::text AS player2_name
FROM broadcast_games bg
LEFT JOIN users u ON bg.annotator_user_id = u.id
LEFT JOIN game_documents gd ON gd.game_id = bg.game_uuid
WHERE bg.feed_id = $1 AND bg.division = $2 AND bg.round = $3
ORDER BY bg.table_number;

-- name: GetBroadcastGameByTableRound :one
SELECT bg.id, bg.broadcast_id, bg.feed_id, bg.game_uuid, bg.division, bg.round, bg.table_number,
       bg.annotator_user_id, bg.claimed_at, bg.created_at,
       bg.stats, bg.stats_computed_at, bg.completed_at,
       u.username as annotator_username
FROM broadcast_games bg
LEFT JOIN users u ON bg.annotator_user_id = u.id
WHERE bg.feed_id = $1 AND bg.division = $2 AND bg.round = $3 AND bg.table_number = $4;

-- name: TakeGameOffBroadcast :execrows
-- By game, not by table, as the table may have come to show another.
DELETE FROM broadcast_games WHERE broadcast_id = @broadcast_id AND game_uuid = @game_uuid;

-- name: GetBroadcastGameAnnotatorInfo :one
SELECT annotator_user_id, game_uuid, origin
FROM broadcast_games
WHERE feed_id = $1 AND division = $2 AND round = $3 AND table_number = $4;

-- name: GetMyClaimedGames :many
SELECT bg.id, bg.broadcast_id, bg.feed_id, bg.game_uuid, bg.division, bg.round, bg.table_number,
       bg.annotator_user_id, bg.claimed_at, bg.created_at,
       bg.stats, bg.stats_computed_at, bg.completed_at,
       u.username AS annotator_username,
       COALESCE(NULLIF(bg.feed_player1, ''), gd.document->'players'->0->>'realName', '')::text AS player1_name,
       COALESCE(NULLIF(bg.feed_player2, ''), gd.document->'players'->1->>'realName', '')::text AS player2_name
FROM broadcast_games bg
LEFT JOIN users u ON bg.annotator_user_id = u.id
LEFT JOIN game_documents gd ON gd.game_id = bg.game_uuid
WHERE bg.broadcast_id = $1 AND bg.annotator_user_id = $2
ORDER BY bg.claimed_at DESC
LIMIT $3;

-- name: GetBroadcastGameByUUID :one
SELECT bg.id, bg.broadcast_id, bg.feed_id, bg.game_uuid, bg.division, bg.round, bg.table_number,
       bg.annotator_user_id, bg.claimed_at, bg.created_at,
       bg.stats, bg.stats_computed_at, bg.completed_at,
       b.uuid as broadcast_uuid, b.slug as broadcast_slug, b.name as broadcast_name,
       (SELECT f.label FROM broadcast_feeds f WHERE f.id = bg.feed_id) AS feed_label,
       bg.origin, bg.feed_player1, bg.feed_player2
FROM broadcast_games bg
JOIN broadcasts b ON bg.broadcast_id = b.id
WHERE bg.game_uuid = $1;

-- name: GetBroadcastGameStatsBySlug :many
-- Returns all broadcast_games for a slug, ordered by completed_at desc (NULLs last = in-progress first).
-- Player names are read from the game_document JSON (source of truth).
SELECT bg.id, bg.broadcast_id, bg.feed_id, bg.game_uuid, bg.division, bg.round, bg.table_number,
       bg.annotator_user_id, bg.claimed_at, bg.created_at,
       bg.stats, bg.stats_computed_at, bg.completed_at,
       COALESCE(NULLIF(bg.feed_player1, ''), gd.document->'players'->0->>'realName', '')::text AS player1_name,
       COALESCE(NULLIF(bg.feed_player2, ''), gd.document->'players'->1->>'realName', '')::text AS player2_name
FROM broadcast_games bg
LEFT JOIN game_documents gd ON gd.game_id = bg.game_uuid
JOIN broadcasts b ON bg.broadcast_id = b.id
WHERE b.id = broadcast_id_of_slug(@slug)
ORDER BY bg.completed_at DESC NULLS LAST;

-- name: UpdateBroadcastGameStats :exec
UPDATE broadcast_games
SET stats             = $2,
    stats_computed_at = NOW(),
    completed_at      = $3
WHERE game_uuid = $1;

-- name: CreateBroadcastSlot :exec
INSERT INTO broadcast_slots (broadcast_id, slot_name, division, round, table_number, feed_id)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT DO NOTHING;

-- name: ListBroadcastSlots :many
-- stream_slot_count is how many user stream slots currently mirror this slot;
-- the UI warns before deleting a slot somebody is streaming from.
SELECT bs.slot_name, bs.feed_id, bs.division, bs.round, bs.table_number, bs.updated_at,
       (SELECT COUNT(*) FROM user_obs_slots us
         WHERE us.target_broadcast_id = bs.broadcast_id
           AND us.target_slot_name    = bs.slot_name) AS stream_slot_count
FROM broadcast_slots bs
WHERE bs.broadcast_id = $1
ORDER BY bs.slot_name;

-- name: UpdateBroadcastSlotTarget :exec
UPDATE broadcast_slots
SET division = $3, round = $4, table_number = $5, feed_id = $6, updated_at = NOW()
WHERE broadcast_id = $1 AND slot_name = $2;

-- name: DeleteBroadcastSlot :exec
DELETE FROM broadcast_slots
WHERE broadcast_id = $1 AND slot_name = $2;

-- name: GetSlotCurrentGame :one
-- Resolves (slug, slot_name) → current game with player names, for UI confirmation warnings.
-- Player names are read from the game_document JSON (source of truth); empty string when unclaimed.
SELECT
    bs.feed_id,
    bs.division,
    bs.round,
    bs.table_number,
    COALESCE(bg.game_uuid, '')                              AS game_uuid,
    COALESCE(NULLIF(bg.feed_player1, ''), gd.document->'players'->0->>'realName', '')::text   AS player1_name,
    COALESCE(NULLIF(bg.feed_player2, ''), gd.document->'players'->1->>'realName', '')::text   AS player2_name
FROM broadcast_slots bs
JOIN broadcasts b ON bs.broadcast_id = b.id
LEFT JOIN broadcast_games bg
    ON  bg.feed_id       = bs.feed_id
    AND bg.division      = bs.division
    AND bg.round         = bs.round
    AND bg.table_number  = bs.table_number
LEFT JOIN game_documents gd ON gd.game_id = bg.game_uuid
WHERE b.id = broadcast_id_of_slug(@slug) AND bs.slot_name = sqlc.arg(slot_name);

-- name: GetBroadcastSlotGame :one
-- Resolves (slug, slot_name) → current game at that (div, round, table), if any.
SELECT
    bs.feed_id,
    bs.division,
    bs.round,
    bs.table_number,
    bg.game_uuid,
    b.uuid  AS broadcast_uuid,
    b.id    AS broadcast_id,
    b.name  AS broadcast_name
FROM broadcast_slots bs
JOIN broadcasts b ON bs.broadcast_id = b.id
LEFT JOIN broadcast_games bg
    ON  bg.feed_id       = bs.feed_id
    AND bg.division      = bs.division
    AND bg.round         = bs.round
    AND bg.table_number  = bs.table_number
WHERE b.id = broadcast_id_of_slug(@slug) AND bs.slot_name = sqlc.arg(slot_name);

-- name: GetSlotsByGame :many
-- Returns all slots currently pointing at a given game's (div, round, table).
SELECT bs.slot_name, b.slug, b.uuid AS broadcast_uuid
FROM broadcast_slots bs
JOIN broadcasts b ON bs.broadcast_id = b.id
JOIN broadcast_games bg
    ON  bg.feed_id       = bs.feed_id
    AND bg.division      = bs.division
    AND bg.round         = bs.round
    AND bg.table_number  = bs.table_number
WHERE bg.game_uuid = $1;

-- ---------------------------------------------------------------------------
-- Stream slots (user_obs_slots): user-owned pointers at a broadcast slot.
-- Every column of the target chain is LEFT JOINed and COALESCEd, because a
-- stream slot is legitimately unpointed, or pointed at a broadcast slot that
-- has since been renamed/deleted. Those resolve to zero values, which the OBS
-- handler renders as the "(no game assigned)" placeholder rather than a 404.
-- ---------------------------------------------------------------------------

-- name: GetUserSlotGame :one
-- Resolves (username, slot_name) → target broadcast + current game, in one trip.
-- Only meaningful for target_kind = 'broadcast_slot'; the caller branches on
-- target_kind and uses GetLatestAnnotationForUser for the other kind.
SELECT
    u.uuid::text                                          AS user_uuid,
    us.target_kind,
    COALESCE(b.uuid::text, '')::text                      AS broadcast_uuid,
    COALESCE(b.slug, '')                                  AS broadcast_slug,
    COALESCE(b.name, '')                                  AS broadcast_name,
    COALESCE(bs.feed_id, 0)::int                          AS feed_id,
    COALESCE(us.target_slot_name, '')                     AS target_slot_name,
    COALESCE(bs.division, '')                             AS division,
    COALESCE(bs.round, 0)::int                            AS round,
    COALESCE(bs.table_number, 0)::int                     AS table_number,
    COALESCE(bg.game_uuid, '')                            AS game_uuid
FROM user_obs_slots us
JOIN users u ON u.id = us.user_id
LEFT JOIN broadcasts b ON b.id = us.target_broadcast_id
LEFT JOIN broadcast_slots bs
    ON  bs.broadcast_id = us.target_broadcast_id
    AND bs.slot_name    = us.target_slot_name
LEFT JOIN broadcast_games bg
    ON  bg.feed_id       = bs.feed_id
    AND bg.division      = bs.division
    AND bg.round         = bs.round
    AND bg.table_number  = bs.table_number
WHERE lower(u.username) = lower(@username) AND us.slot_name = @slot_name;

-- name: ListUserObsSlots :many
-- Same resolution as GetUserSlotGame, for every slot the user owns, plus player
-- names so the management UI can show what each slot is currently pointed at.
SELECT
    us.slot_name,
    us.target_kind,
    COALESCE(b.slug, '')                                  AS broadcast_slug,
    COALESCE(b.name, '')                                  AS broadcast_name,
    COALESCE(us.target_slot_name, '')                     AS target_slot_name,
    COALESCE(bs.division, '')                             AS division,
    COALESCE(bs.round, 0)::int                            AS round,
    COALESCE(bs.table_number, 0)::int                     AS table_number,
    COALESCE(bg.game_uuid, '')                            AS game_uuid,
    COALESCE(NULLIF(bg.feed_player1, ''), gd.document->'players'->0->>'realName', '')::text  AS player1_name,
    COALESCE(NULLIF(bg.feed_player2, ''), gd.document->'players'->1->>'realName', '')::text  AS player2_name
FROM user_obs_slots us
LEFT JOIN broadcasts b ON b.id = us.target_broadcast_id
LEFT JOIN broadcast_slots bs
    ON  bs.broadcast_id = us.target_broadcast_id
    AND bs.slot_name    = us.target_slot_name
LEFT JOIN broadcast_games bg
    ON  bg.feed_id       = bs.feed_id
    AND bg.division      = bs.division
    AND bg.round         = bs.round
    AND bg.table_number  = bs.table_number
LEFT JOIN game_documents gd ON gd.game_id = bg.game_uuid
WHERE us.user_id = $1
ORDER BY us.slot_name;

-- name: GetLatestAnnotationForUser :one
-- Resolution for target_kind = 'latest_annotation': the user's most recently
-- started annotated game, plus its broadcast context when it happens to belong
-- to one. That LEFT JOIN is what lets the standings fields work for someone
-- annotating a broadcast game without owning a stream slot pointed at it —
-- when the game is a plain annotated game the columns come back empty and the
-- standings fields fall back to the placeholder.
--
-- "Started", not "edited": this orders by games.updated_at, and playing a move
-- does not touch it. SendGameEvent only upserts game_documents; games.updated_at
-- moves on creation, on a player-name/metadata patch, and when an annotation is
-- marked done. So returning to an older game does not make it the latest again.
-- Fixing that means giving game_documents its own updated_at (it has no
-- timestamp at all today) and ordering by that instead.
SELECT
    COALESCE(agm.game_uuid, '')                           AS game_uuid,
    COALESCE(b.uuid::text, '')::text                      AS broadcast_uuid,
    COALESCE(b.slug, '')                                  AS broadcast_slug,
    COALESCE(b.name, '')                                  AS broadcast_name,
    COALESCE(bg.feed_id, 0)::int                          AS feed_id,
    COALESCE(bg.division, '')                             AS division,
    COALESCE(bg.round, 0)::int                            AS round,
    COALESCE(bg.table_number, 0)::int                     AS table_number
FROM annotated_game_metadata agm
JOIN games g ON g.uuid = agm.game_uuid
LEFT JOIN broadcast_games bg ON bg.game_uuid = agm.game_uuid
LEFT JOIN broadcasts b ON b.id = bg.broadcast_id
WHERE agm.creator_uuid = (SELECT uuid FROM users WHERE lower(username) = lower(@username))
ORDER BY g.updated_at DESC
LIMIT 1;

-- name: CreateUserObsSlot :execrows
-- Returns 0 rows when the user already has a slot by that name.
INSERT INTO user_obs_slots (user_id, slot_name)
VALUES ($1, $2)
ON CONFLICT DO NOTHING;

-- name: UpdateUserObsSlotTarget :execrows
-- Returns 0 rows when the slot doesn't exist. Callers pass a NULL broadcast and
-- an empty slot name for the 'none' and 'latest_annotation' kinds.
UPDATE user_obs_slots
SET target_kind         = @target_kind,
    target_broadcast_id = sqlc.narg('target_broadcast_id'),
    target_slot_name    = @target_slot_name,
    updated_at          = NOW()
WHERE user_id = @user_id AND slot_name = @slot_name;

-- name: DeleteUserObsSlot :execrows
DELETE FROM user_obs_slots
WHERE user_id = $1 AND slot_name = $2;

-- name: CountUserObsSlots :one
SELECT COUNT(*) FROM user_obs_slots WHERE user_id = $1;

-- ---------------------------------------------------------------------------
-- Games that their annotators submit to a broadcast.
-- ---------------------------------------------------------------------------

-- name: GetBroadcastsForGame :many
-- The broadcasts of the event a game is in.
SELECT b.id, b.slug, b.name
FROM irl_event_games eg JOIN broadcasts b ON b.event_id = eg.event_id
WHERE eg.game_uuid = @game_uuid
ORDER BY b.active DESC, b.created_at DESC, b.id;

-- name: AcceptSubmittedGame :one
-- Shows a game at a table that has none. Returns 0 if the table has one.
WITH shown AS (
    INSERT INTO broadcast_games (broadcast_id, feed_id, game_uuid, division, round, table_number,
        annotator_user_id, claimed_at, origin, feed_player1, feed_player2)
    VALUES (@broadcast_id, @feed_id, @game_uuid, @division, @round, @table_number,
        @submitted_by::int, NOW(), 'submitted', @feed_player1, @feed_player2)
    ON CONFLICT DO NOTHING
    RETURNING game_uuid
), gone AS (
    DELETE FROM broadcast_submissions s USING shown WHERE s.game_uuid = shown.game_uuid
)
SELECT COUNT(*) FROM shown;

-- name: SaveBroadcastSubmission :execrows
-- Leaves a game for the directors to look at, unless a broadcast shows it.
INSERT INTO broadcast_submissions (game_uuid, broadcast_id, feed_id, division, round, table_number, submitted_by, reason)
SELECT @game_uuid::text, @broadcast_id::int, @feed_id::int, @division::text, @round::int, @table_number::int, @submitted_by::int, @reason::text
WHERE NOT EXISTS (SELECT 1 FROM broadcast_games bg WHERE bg.game_uuid = @game_uuid::text)
ON CONFLICT (game_uuid) DO UPDATE
SET broadcast_id = EXCLUDED.broadcast_id, feed_id = EXCLUDED.feed_id, division = EXCLUDED.division, round = EXCLUDED.round,
    table_number = EXCLUDED.table_number, submitted_by = EXCLUDED.submitted_by,
    reason = EXCLUDED.reason, declined = FALSE, created_at = NOW();

-- name: GetBroadcastSubmission :one
SELECT s.*, b.slug AS broadcast_slug, b.name AS broadcast_name
FROM broadcast_submissions s JOIN broadcasts b ON b.id = s.broadcast_id
WHERE s.game_uuid = @game_uuid;

-- name: ListBroadcastSubmissions :many
-- Those waiting for a director, the oldest first, with the game now shown at
-- each one's table.
SELECT s.*, u.username AS submitter,
       COALESCE(gd.document->'players'->0->>'realName', gd.document->'players'->0->>'nickname', '')::text AS player1_name,
       COALESCE(gd.document->'players'->1->>'realName', gd.document->'players'->1->>'nickname', '')::text AS player2_name,
       COALESCE((gd.document->'currentScores'->>0)::int, 0)::int AS player1_score,
       COALESCE((gd.document->'currentScores'->>1)::int, 0)::int AS player2_score,
       COALESCE(bg.game_uuid, '')::text AS shown_game_uuid,
       COALESCE(su.username, '')::text AS shown_annotator
FROM broadcast_submissions s
JOIN users u ON u.id = s.submitted_by
JOIN game_documents gd ON gd.game_id = s.game_uuid
LEFT JOIN broadcast_games bg
    ON  bg.feed_id      = s.feed_id
    AND bg.division     = s.division
    AND bg.round        = s.round
    AND bg.table_number = s.table_number
LEFT JOIN users su ON su.id = bg.annotator_user_id
WHERE s.broadcast_id = @broadcast_id AND NOT s.declined
ORDER BY s.created_at, s.game_uuid;

-- name: ApproveBroadcastSubmission :execrows
-- Shows a waiting game at its table, in place of the one the director saw
-- there ('' for none). Changes nothing if that is no longer so. The game that
-- was shown stays its annotator's.
WITH shown AS (
    INSERT INTO broadcast_games AS bg (broadcast_id, feed_id, game_uuid, division, round, table_number,
        annotator_user_id, claimed_at, origin, feed_player1, feed_player2)
    SELECT s.broadcast_id, s.feed_id, s.game_uuid, s.division, s.round, s.table_number,
        s.submitted_by, NOW(), 'submitted', @feed_player1::text, @feed_player2::text
    FROM broadcast_submissions s
    WHERE s.game_uuid = @game_uuid AND s.broadcast_id = @broadcast_id AND s.feed_id = @feed_id AND s.division = @division
      AND s.round = @round AND s.table_number = @table_number AND NOT s.declined
    ON CONFLICT (feed_id, division, round, table_number) DO UPDATE
    SET game_uuid = EXCLUDED.game_uuid, annotator_user_id = EXCLUDED.annotator_user_id,
        claimed_at = NOW(), origin = EXCLUDED.origin,
        feed_player1 = EXCLUDED.feed_player1, feed_player2 = EXCLUDED.feed_player2,
        stats = NULL, stats_computed_at = NULL, completed_at = NULL
    WHERE bg.game_uuid = @replaces::text
    RETURNING bg.game_uuid
)
DELETE FROM broadcast_submissions d USING shown WHERE d.game_uuid = shown.game_uuid;

-- name: DeclineBroadcastSubmission :execrows
UPDATE broadcast_submissions SET declined = TRUE
WHERE game_uuid = @game_uuid AND broadcast_id = @broadcast_id AND NOT declined;

-- name: WithdrawBroadcastSubmission :execrows
DELETE FROM broadcast_submissions WHERE game_uuid = @game_uuid AND submitted_by = @submitted_by;
