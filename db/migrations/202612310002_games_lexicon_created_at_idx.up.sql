-- For the puzzle candidate queries, which filter by lexicon and date range.
-- Already on production, made there with CREATE INDEX CONCURRENTLY (which
-- can't run in a migration's transaction), so this does nothing there.
CREATE INDEX IF NOT EXISTS idx_games_lexicon_created_at
ON games ((game_request->>'lexicon'), created_at DESC);
