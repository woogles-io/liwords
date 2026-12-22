CREATE INDEX idx_games_lexicon_created_at ON games ((game_request ->> 'lexicon'), created_at DESC);
