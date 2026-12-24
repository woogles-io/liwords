-- puzzle generation

-- name: GetPotentialPuzzleGamesAvoidBots :many
-- As GetPotentialPuzzleGames, without the games against bots.
SELECT games.id, games.uuid FROM games
LEFT JOIN puzzles on puzzles.game_id = games.id
WHERE puzzles.id IS NULL
    AND games.created_at BETWEEN @created_from AND @created_to
    AND games.id < @before_id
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

    ORDER BY games.id DESC
    LIMIT @max_games;


-- name: GetPotentialPuzzleGames :many
-- Finished classic games with no puzzles yet, newest first, a page at a time:
-- @before_id is the last id of the page before. Games with phonies are among
-- them; the generator leaves those out (pkg/puzzles).
SELECT games.id, games.uuid FROM games
LEFT JOIN puzzles on puzzles.game_id = games.id
WHERE puzzles.id IS NULL
    AND games.created_at BETWEEN @created_from AND @created_to
    AND games.id < @before_id
    AND games.game_request->>'lexicon' = @lexicon::text
    AND (
        games.game_request->'rules'->>'variant_name' = 'classic'
        OR games.game_request->'rules'->>'variant_name' IS NULL
        OR games.game_request->'rules'->>'variant_name' = ''
    )
    -- 0: none, 5: aborted, 7: canceled
    AND game_end_reason not in (0, 5, 7)
    AND type = 0

    ORDER BY games.id DESC
    LIMIT @max_games;

-- name: GetPuzzleDBIDFromUUID :one
SELECT id FROM puzzles WHERE uuid = @uuid;

-- name: CreatePuzzleGenerationLog :one
INSERT INTO puzzle_generation_logs (request, created_at) VALUES (@request, NOW()) RETURNING id;

-- name: UpdateGenerationLogStatus :execrows
UPDATE puzzle_generation_logs SET completed_at = NOW(), error_status = @error_status, fulfilled = @fulfilled WHERE id = @id;

-- name: UpsertPuzzleVote :execrows
INSERT INTO puzzle_votes (puzzle_id, user_id, vote) VALUES (@puzzle_id, @user_id, @vote)
ON CONFLICT (puzzle_id, user_id) DO UPDATE SET vote = @vote;
