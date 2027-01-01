-- puzzle generation

-- name: GetPotentialPuzzleGamesAvoidBots :many
-- As GetPotentialPuzzleGames, without the games against bots.
SELECT games.uuid FROM games
LEFT JOIN puzzles on puzzles.game_id = games.id
WHERE puzzles.id IS NULL
    AND games.created_at BETWEEN @created_from AND @created_to
    AND (@after_uuid::text = ''
        OR md5(@seed::text || games.uuid) COLLATE "C" > md5(@seed::text || @after_uuid::text))
    AND games.game_request->>'lexicon' = @lexicon::text
    AND (
        games.game_request->'rules'->>'variant_name' = 'classic'
        OR games.game_request->'rules'->>'variant_name' IS NULL
        OR games.game_request->'rules'->>'variant_name' = ''
    )
    -- 0: none, 5: aborted, 7: canceled
    AND game_end_reason not in (0, 5, 7)
    AND NOT EXISTS (SELECT 1 FROM users u WHERE u.id IN (games.player0_id, games.player1_id) AND u.internal_bot)
    AND type = 0

    ORDER BY md5(@seed::text || games.uuid) COLLATE "C"
    LIMIT @max_games;


-- name: GetPotentialPuzzleGames :many
-- Finished classic games with no puzzles yet, a page at a time: @after_uuid is
-- the last uuid of the page before, or empty. They come shuffled, each @seed its
-- own way, so a job that stops early has sampled the whole date range, and the
-- next job doesn't start with the games this one passed over. Every page reads
-- and sorts the whole range: ask for big ones. Games with phonies are among
-- them; the generator leaves those out (pkg/puzzles).
SELECT games.uuid FROM games
LEFT JOIN puzzles on puzzles.game_id = games.id
WHERE puzzles.id IS NULL
    AND games.created_at BETWEEN @created_from AND @created_to
    AND (@after_uuid::text = ''
        OR md5(@seed::text || games.uuid) COLLATE "C" > md5(@seed::text || @after_uuid::text))
    AND games.game_request->>'lexicon' = @lexicon::text
    AND (
        games.game_request->'rules'->>'variant_name' = 'classic'
        OR games.game_request->'rules'->>'variant_name' IS NULL
        OR games.game_request->'rules'->>'variant_name' = ''
    )
    -- 0: none, 5: aborted, 7: canceled
    AND game_end_reason not in (0, 5, 7)
    AND type = 0

    ORDER BY md5(@seed::text || games.uuid) COLLATE "C"
    LIMIT @max_games;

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
