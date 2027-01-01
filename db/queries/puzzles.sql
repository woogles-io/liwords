-- puzzle generation

-- name: GamesWithPuzzles :many
-- Which of these games have puzzles already.
SELECT DISTINCT games.uuid::text FROM games
JOIN puzzles ON puzzles.game_id = games.id
WHERE games.uuid = ANY(@uuids::text[]);

-- name: GetPuzzleDBIDFromUUID :one
SELECT id FROM puzzles WHERE uuid = @uuid;

-- name: GetPuzzleTagsByUUID :many
SELECT ptt.tag_title
FROM puzzle_tags pt
JOIN puzzle_tag_titles ptt ON pt.tag_id = ptt.id
JOIN puzzles p ON pt.puzzle_id = p.id
WHERE p.uuid = @uuid;

-- name: CreatePuzzleGenerationLog :one
INSERT INTO puzzle_generation_logs (request, created_at) VALUES (@request, NOW()) RETURNING id;

-- name: UpdateGenerationLogStatus :execrows
UPDATE puzzle_generation_logs SET completed_at = NOW(), error_status = @error_status, fulfilled = @fulfilled WHERE id = @id;

-- name: UpsertPuzzleVote :execrows
INSERT INTO puzzle_votes (puzzle_id, user_id, vote) VALUES (@puzzle_id, @user_id, @vote)
ON CONFLICT (puzzle_id, user_id) DO UPDATE SET vote = @vote;
