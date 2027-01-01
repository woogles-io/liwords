-- game_fingerprint identifies the version of an annotated game a job analyzed:
-- a hash of everything in the game that the analysis depends on, taken when a
-- worker claims the job (just before it downloads the game). Annotated games
-- can be edited after they are analyzed; when the game's fingerprint no longer
-- matches, the analysis describes a game that no longer exists. NULL for
-- native games, which cannot change once over, and for jobs claimed before
-- this column existed.
ALTER TABLE analysis_jobs ADD COLUMN game_fingerprint TEXT;
