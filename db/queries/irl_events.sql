-- name: InsertIRLEvent :one
-- Returns no rows if the slug is taken.
INSERT INTO irl_events (slug, name, kind, start_date, end_date, location, lexicon, description, added_by)
VALUES (@slug, @name, @kind, @start_date, @end_date, @location, @lexicon, @description, @added_by)
ON CONFLICT DO NOTHING
RETURNING id, uuid, slug;

-- name: GetIRLEventBySlug :one
-- The event at a slug. A merged event leads to what it was merged into.
SELECT * FROM irl_events
WHERE id = (SELECT COALESCE(s.merged_into, s.id) FROM irl_events s WHERE lower(s.slug) = lower(sqlc.arg(slug)));

-- name: GetBroadcastUUIDOfEvent :one
-- That of the event at a slug, which can have been merged into another.
SELECT b.uuid FROM irl_events e
JOIN broadcasts b ON b.event_id = COALESCE(e.merged_into, e.id)
WHERE lower(e.slug) = lower(@slug);

-- name: LockIRLEventByUUID :one
SELECT * FROM irl_events WHERE uuid = @uuid AND merged_into IS NULL FOR UPDATE;

-- name: LockIRLEvent :one
SELECT * FROM irl_events WHERE id = @id FOR UPDATE;

-- name: GetIRLEvent :one
SELECT * FROM irl_events WHERE id = @id;

-- name: CountRecentHandmadeIRLEvents :one
-- Those that turned out to be on a site, or were merged, don't count.
SELECT COUNT(*) FROM irl_events e
WHERE e.added_by = @added_by::bigint AND e.created_at > @since AND e.merged_into IS NULL
  AND NOT EXISTS (SELECT 1 FROM irl_event_sources s WHERE s.event_id = e.id);

-- name: SetIRLEventDescription :exec
UPDATE irl_events SET description = @description WHERE id = @id;

-- name: SetIRLEventDetails :exec
UPDATE irl_events
SET name = @name, kind = @kind, start_date = @start_date, end_date = @end_date,
    location = @location, lexicon = @lexicon, updated_at = NOW()
WHERE id = @id;

-- name: ListIRLEvents :many
-- Events whose name has all the words (in lowercase), on any of the days, the
-- latest first.
SELECT e.*,
       (SELECT COUNT(*) FROM irl_event_games g WHERE g.event_id = e.id)::int AS game_count,
       COALESCE((SELECT s.source FROM irl_event_sources s WHERE s.event_id = e.id AND s.is_primary), '')::text AS source
FROM irl_events e
WHERE e.merged_into IS NULL
  AND NOT EXISTS (SELECT 1 FROM unnest(@words::text[]) w WHERE strpos(lower(e.name), w) = 0)
  AND (sqlc.narg(from_date)::date IS NULL OR e.end_date >= sqlc.narg(from_date)::date)
  AND (sqlc.narg(until_date)::date IS NULL OR e.start_date <= sqlc.narg(until_date)::date)
ORDER BY e.start_date DESC, e.id DESC
LIMIT @lim OFFSET @off;

-- name: FindIRLEventsByDate :many
SELECT e.*,
       (SELECT COUNT(*) FROM irl_event_games g WHERE g.event_id = e.id)::int AS game_count,
       COALESCE((SELECT s.source FROM irl_event_sources s WHERE s.event_id = e.id AND s.is_primary), '')::text AS source
FROM irl_events e
WHERE e.merged_into IS NULL
  AND e.start_date <= @until_date::date AND e.end_date >= @from_date::date
ORDER BY e.start_date, e.id
LIMIT 200;

-- name: FindIRLTournamentsByDate :many
-- Over-the-board tournaments run on Woogles, up to but not on before_date. One without a schedule goes by the
-- day it was made.
SELECT uuid, name, slug,
       COALESCE(scheduled_start_time, created_at)::timestamptz AS starts,
       COALESCE(scheduled_end_time, scheduled_start_time, created_at)::timestamptz AS ends
FROM tournaments
WHERE COALESCE(scheduled_start_time, created_at) < @before_date::date
  AND COALESCE(scheduled_end_time, scheduled_start_time, created_at) >= @from_date::date
  AND COALESCE((extra_meta->>'irlMode')::boolean, false)
  AND uuid IS NOT NULL
ORDER BY starts, uuid
LIMIT 200;

-- name: GetIRLTournamentListing :one
SELECT uuid, name, slug,
       COALESCE(scheduled_start_time, created_at)::timestamptz AS starts,
       COALESCE(scheduled_end_time, scheduled_start_time, created_at)::timestamptz AS ends
FROM tournaments
WHERE uuid = @uuid AND COALESCE((extra_meta->>'irlMode')::boolean, false);

-- name: GetIRLTournamentUUIDBySlug :one
SELECT uuid FROM tournaments
WHERE lower(slug) = lower(@slug) AND uuid IS NOT NULL
  AND COALESCE((extra_meta->>'irlMode')::boolean, false);

-- name: InsertIRLEventSource :execrows
-- Returns 0 rows if the source already has an event.
INSERT INTO irl_event_sources (event_id, source, external_id, url, is_primary, data)
VALUES (@event_id, @source, @external_id, @url, @is_primary, @data)
ON CONFLICT (source, external_id) DO NOTHING;

-- name: GetIRLEventSources :many
SELECT * FROM irl_event_sources WHERE event_id = @event_id ORDER BY is_primary DESC, id;

-- name: GetIRLEventIDBySource :one
SELECT event_id FROM irl_event_sources WHERE source = @source AND external_id = @external_id;

-- name: GetIRLEventIDsBySources :many
-- The keys (source:external_id) of those that already have events.
SELECT (source || ':' || external_id)::text AS key, event_id
FROM irl_event_sources
WHERE source || ':' || external_id = ANY(@keys::text[]);

-- name: ClearIRLEventPrimarySource :exec
UPDATE irl_event_sources SET is_primary = FALSE WHERE event_id = @event_id AND is_primary;

-- name: SaveIRLEventSource :exec
UPDATE irl_event_sources
SET url = @url, data = @data, synced_at = NOW(), last_error = ''
WHERE source = @source AND external_id = @external_id;

-- name: RecordIRLEventSourceError :exec
UPDATE irl_event_sources SET last_error = @last_error, synced_at = NOW() WHERE id = @id;

-- name: IRLEventSourcesToSync :many
-- The primary sources of recent and coming events, those read longest ago
-- first.
SELECT s.* FROM irl_event_sources s
JOIN irl_events e ON e.id = s.event_id
WHERE s.is_primary AND e.merged_into IS NULL
  AND e.end_date >= CURRENT_DATE - 30
  AND s.synced_at < NOW() - INTERVAL '20 hours'
ORDER BY s.synced_at
LIMIT @lim;

-- name: MoveIRLEventSources :exec
UPDATE irl_event_sources SET event_id = @to_id, is_primary = (is_primary AND @keep_primary::boolean)
WHERE event_id = @from_id;

-- name: MoveIRLEventGames :exec
UPDATE irl_event_games SET event_id = @to_id WHERE event_id = @from_id;

-- name: GetBroadcastIDOfEvent :one
SELECT id FROM broadcasts WHERE event_id = @event_id;

-- name: MoveIRLEventCollections :exec
UPDATE collections SET event_id = @to_id WHERE event_id = @from_id;

-- name: MarkIRLEventMerged :exec
-- Those merged into it before now lead to the same one, so a slug is never
-- more than one step from its event.
UPDATE irl_events SET merged_into = @to_id, updated_at = NOW()
WHERE id = @from_id OR merged_into = @from_id;

-- name: CountAnnotatedGamesOwned :one
SELECT COUNT(*) FROM annotated_game_metadata
WHERE game_uuid = ANY(@game_uuids::text[]) AND creator_uuid = @creator_uuid;

-- name: CountGamesInOtherEventsBroadcasts :one
-- Games shown by a broadcast of another event, which must stay in it.
SELECT COUNT(*) FROM broadcast_games bg
JOIN broadcasts b ON b.id = bg.broadcast_id
WHERE bg.game_uuid = ANY(@game_uuids::text[])
  AND b.event_id <> @event_id::bigint;

-- name: IsGameInEventBroadcast :one
SELECT EXISTS (
    SELECT 1 FROM broadcast_games bg JOIN broadcasts b ON b.id = bg.broadcast_id
    WHERE bg.game_uuid = @game_uuid
);

-- name: PutIRLEventGame :exec
INSERT INTO irl_event_games (game_uuid, event_id, division, round, table_number, added_by)
VALUES (@game_uuid, @event_id, @division, sqlc.narg('round'), sqlc.narg('table_number'), @added_by)
ON CONFLICT (game_uuid) DO UPDATE
SET event_id = EXCLUDED.event_id, division = EXCLUDED.division,
    round = EXCLUDED.round, table_number = EXCLUDED.table_number;

-- name: RemoveIRLEventGame :exec
DELETE FROM irl_event_games WHERE game_uuid = @game_uuid;

-- name: AddBroadcastGamesToEvent :exec
-- Puts a broadcast's games in its event.
INSERT INTO irl_event_games (game_uuid, event_id, division, round, table_number, added_by)
SELECT bg.game_uuid, b.event_id, bg.division, bg.round, bg.table_number, bg.annotator_user_id
FROM broadcast_games bg
JOIN broadcasts b ON b.id = bg.broadcast_id
WHERE b.id = @broadcast_id
ON CONFLICT (game_uuid) DO UPDATE
SET event_id = EXCLUDED.event_id, division = EXCLUDED.division,
    round = EXCLUDED.round, table_number = EXCLUDED.table_number;

-- name: AddBroadcastGameToEvent :exec
-- Puts a game just claimed on a broadcast in its event.
INSERT INTO irl_event_games (game_uuid, event_id, division, round, table_number, added_by)
SELECT bg.game_uuid, b.event_id, bg.division, bg.round, bg.table_number, bg.annotator_user_id
FROM broadcast_games bg
JOIN broadcasts b ON b.id = bg.broadcast_id
WHERE bg.game_uuid = @game_uuid;

-- name: DeleteEmptyIRLEvent :execrows
-- Deletes a locked handmade event that nothing is in, and the slugs that lead to
-- it. Returns 0 rows if something is.
WITH empty AS (
    SELECT e.id FROM irl_events e
    WHERE e.id = @id
      AND NOT EXISTS (SELECT 1 FROM irl_event_games g WHERE g.event_id = e.id)
      AND NOT EXISTS (SELECT 1 FROM broadcasts b WHERE b.event_id = e.id)
      AND NOT EXISTS (SELECT 1 FROM collections c WHERE c.event_id = e.id)
      AND NOT EXISTS (SELECT 1 FROM irl_event_sources s WHERE s.event_id = e.id)
)
DELETE FROM irl_events x USING empty WHERE x.id = empty.id OR x.merged_into = empty.id;

-- name: CountOtherBroadcastsOfEvent :one
SELECT COUNT(*) FROM broadcasts WHERE event_id = @event_id AND id <> @broadcast_id;

-- name: SetBroadcastEvent :exec
UPDATE broadcasts SET event_id = @event_id, updated_at = NOW() WHERE id = @id;

-- name: SetCollectionEvent :execrows
UPDATE collections SET event_id = sqlc.narg('event_id'), updated_at = NOW()
WHERE uuid = @uuid AND creator_id = @creator_id;

-- name: GetIRLEventOfGame :one
SELECT e.uuid, e.slug, e.name, eg.division, eg.round, eg.table_number
FROM irl_event_games eg JOIN irl_events e ON e.id = eg.event_id
WHERE eg.game_uuid = @game_uuid;

-- name: GetIRLEventOfCollection :one
SELECT e.uuid, e.slug, e.name
FROM collections c JOIN irl_events e ON e.id = c.event_id
WHERE c.uuid = @uuid;

-- name: GetIRLEventOfBroadcast :one
SELECT e.uuid, e.slug, e.name
FROM broadcasts b JOIN irl_events e ON e.id = b.event_id
WHERE lower(b.slug) = lower(@slug);

-- name: GetIRLEventGames :many
SELECT eg.game_uuid, eg.division, eg.round, eg.table_number,
       u.uuid AS annotator_uuid, u.username AS annotator_username, agm.done,
       COALESCE(gd.document->'players'->0->>'realName', gd.document->'players'->0->>'nickname', '')::text AS player1_name,
       COALESCE(gd.document->'players'->1->>'realName', gd.document->'players'->1->>'nickname', '')::text AS player2_name,
       COALESCE((gd.document->'currentScores'->>0)::int, 0)::int AS player1_score,
       COALESCE((gd.document->'currentScores'->>1)::int, 0)::int AS player2_score,
       COALESCE(gd.document->>'lexicon', '')::text AS lexicon,
       EXISTS (SELECT 1 FROM broadcast_games bg WHERE bg.game_uuid = eg.game_uuid) AS in_broadcast
FROM irl_event_games eg
JOIN annotated_game_metadata agm ON agm.game_uuid = eg.game_uuid
JOIN users u ON u.uuid = agm.creator_uuid
JOIN game_documents gd ON gd.game_id = eg.game_uuid
WHERE eg.event_id = @event_id
ORDER BY eg.division, eg.round NULLS LAST, eg.table_number NULLS LAST, eg.created_at;

-- name: GetIRLEventBroadcasts :many
SELECT slug, name, active FROM broadcasts WHERE event_id = @event_id::bigint ORDER BY created_at;

-- name: GetIRLEventCollections :many
SELECT c.uuid, c.title, u.username AS creator_username
FROM collections c JOIN users u ON u.id = c.creator_id
WHERE c.event_id = @event_id::bigint AND c.public
ORDER BY c.created_at;

-- name: SetIRLEventPrimarySource :exec
UPDATE irl_event_sources SET is_primary = TRUE
WHERE event_id = @event_id AND source = @source AND external_id = @external_id;

-- name: GetUsernameByID :one
SELECT username FROM users WHERE id = @id;

-- name: GetOwnCollectionGames :many
SELECT cg.game_id, cg.chapter_number, COALESCE(cg.chapter_title, '')::text AS chapter_title,
       COALESCE(gd.document->'players'->0->>'realName', gd.document->'players'->0->>'nickname', '')::text AS player1_name,
       COALESCE(gd.document->'players'->1->>'realName', gd.document->'players'->1->>'nickname', '')::text AS player2_name,
       COALESCE(e.uuid::text, '')::text AS event_uuid, COALESCE(e.name, '')::text AS event_name,
       COALESCE(eg.division, '')::text AS division, COALESCE(eg.round, 0)::int AS round,
       EXISTS (SELECT 1 FROM broadcast_games bg WHERE bg.game_uuid = cg.game_id) AS in_broadcast
FROM collections c
JOIN collection_games cg ON cg.collection_id = c.id
JOIN annotated_game_metadata agm ON agm.game_uuid = cg.game_id AND agm.creator_uuid = @creator_uuid
JOIN game_documents gd ON gd.game_id = cg.game_id
LEFT JOIN irl_event_games eg ON eg.game_uuid = cg.game_id
LEFT JOIN irl_events e ON e.id = eg.event_id
WHERE c.uuid = @collection_uuid
ORDER BY cg.chapter_number;
