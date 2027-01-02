-- For picking a random puzzle of a lexicon. The table is small (about 20,000
-- rows), so this doesn't need to be built concurrently.
CREATE INDEX IF NOT EXISTS idx_puzzles_lexicon_valid ON public.puzzles (lexicon, id) WHERE valid;
