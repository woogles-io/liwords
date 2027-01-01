BEGIN;

-- Macondo added a tenth PuzzleTag, CEL_PLUS_TWOS (enum value 9), which fires when
-- every word the answer forms is a common word or a two-letter word (CEL_ONLY
-- allows no two-letter word that is not common).
-- Puzzle tags are stored by name (see 202607300001_puzzle_tag_points): a tag
-- with no row here stops puzzle generation.
INSERT INTO puzzle_tag_titles (tag_title)
SELECT 'CEL_PLUS_TWOS'
WHERE NOT EXISTS (
    SELECT 1 FROM puzzle_tag_titles WHERE tag_title = 'CEL_PLUS_TWOS'
);

COMMIT;
