-- name: GetCommentsForGame :many
SELECT game_comments.id, games.uuid as game_uuid, users.uuid as user_uuid, 
    users.username, event_number, edited_at, comment
from game_comments
join games on game_comments.game_id = games.id
join users on game_comments.author_id = users.id
where games.uuid = $1
ORDER BY game_comments.created_at ASC;

-- name: AddComment :one
INSERT INTO game_comments (
    id, game_id, author_id, event_number, comment
) SELECT gen_random_uuid(), games.id, $2, $3, $4
FROM games WHERE games.uuid = $1
RETURNING game_comments.id;

-- name: DeleteComment :exec
DELETE FROM game_comments
WHERE id = $1 and author_id = $2;

-- name: DeleteCommentNoAuthorSpecified :exec
DELETE FROM game_comments WHERE id = $1;

-- name: UpdateComment :exec
UPDATE game_comments SET comment = $1, edited_at = now()
WHERE id = $2 and author_id = $3;

-- name: GetCommentsForAllGames :many
SELECT game_comments.id, games.uuid as game_uuid, users.uuid as user_uuid,
    users.username, event_number, edited_at, comment,
    -- The players' names: an annotated game's from its document (real
    -- names where it has them), a played game's usernames.
    COALESCE(NULLIF(gd.document->'players'->0->>'realName', ''), gd.document->'players'->0->>'nickname', p0.username, '')::text AS player0_name,
    COALESCE(NULLIF(gd.document->'players'->1->>'realName', ''), gd.document->'players'->1->>'nickname', p1.username, '')::text AS player1_name
FROM game_comments
JOIN games on game_comments.game_id = games.id
JOIN users on game_comments.author_id = users.id
LEFT JOIN users p0 ON p0.id = games.player0_id
LEFT JOIN users p1 ON p1.id = games.player1_id
LEFT JOIN game_documents gd ON games.type = 1 AND gd.game_id = games.uuid
ORDER BY game_comments.created_at DESC
LIMIT $1 OFFSET $2;

-- name: GetCommentsForCollectionGames :many
SELECT game_comments.id, games.uuid as game_uuid, users.uuid as user_uuid,
    users.username, event_number, edited_at, comment,
    -- The players' names: an annotated game's from its document (real
    -- names where it has them), a played game's usernames.
    COALESCE(NULLIF(gd.document->'players'->0->>'realName', ''), gd.document->'players'->0->>'nickname', p0.username, '')::text AS player0_name,
    COALESCE(NULLIF(gd.document->'players'->1->>'realName', ''), gd.document->'players'->1->>'nickname', p1.username, '')::text AS player1_name
FROM game_comments
JOIN games on game_comments.game_id = games.id
JOIN users on game_comments.author_id = users.id
LEFT JOIN users p0 ON p0.id = games.player0_id
LEFT JOIN users p1 ON p1.id = games.player1_id
LEFT JOIN game_documents gd ON games.type = 1 AND gd.game_id = games.uuid
JOIN collection_games cg on games.uuid = cg.game_id
JOIN collections c on cg.collection_id = c.id
WHERE c.uuid = $1
ORDER BY game_comments.created_at DESC
LIMIT $2 OFFSET $3;