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
-- In the order they moved: game_players' player_index (the games row has
-- them the other way round in about half of the games before 2023).
LEFT JOIN game_players gp0 ON gp0.game_uuid = games.uuid AND gp0.player_index = 0
LEFT JOIN game_players gp1 ON gp1.game_uuid = games.uuid AND gp1.player_index = 1
LEFT JOIN users p0 ON p0.id = COALESCE(gp0.player_id, games.player0_id)
LEFT JOIN users p1 ON p1.id = COALESCE(gp1.player_id, games.player1_id)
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
-- In the order they moved: game_players' player_index (the games row has
-- them the other way round in about half of the games before 2023).
LEFT JOIN game_players gp0 ON gp0.game_uuid = games.uuid AND gp0.player_index = 0
LEFT JOIN game_players gp1 ON gp1.game_uuid = games.uuid AND gp1.player_index = 1
LEFT JOIN users p0 ON p0.id = COALESCE(gp0.player_id, games.player0_id)
LEFT JOIN users p1 ON p1.id = COALESCE(gp1.player_id, games.player1_id)
LEFT JOIN game_documents gd ON games.type = 1 AND gd.game_id = games.uuid
JOIN collection_games cg on games.uuid = cg.game_id
JOIN collections c on cg.collection_id = c.id
WHERE c.uuid = $1
ORDER BY game_comments.created_at DESC
LIMIT $2 OFFSET $3;