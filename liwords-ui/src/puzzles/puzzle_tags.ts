// What players see for the tags on a puzzle (macondo's PuzzleTag names).

const categoryLabels: Record<string, string> = {
  EQUITY: "Equity puzzle",
};

// In the order they're shown. NON_BINGO and CEL_PLUS_TWOS are left out: they
// don't tell a player much.
const descriptiveLabels: [tag: string, label: string][] = [
  ["BINGO", "Bingo"],
  ["ONLY_BINGO", "Only bingo"],
  ["BLANK_BINGO", "Bingo with a blank"],
  ["BINGO_NINE_OR_ABOVE", "9+ letter bingo"],
  ["POWER_TILE", "Power tile"],
  ["POINTS", "Top-scoring play"],
  ["CEL_ONLY", "Common words"],
];

const specificBingos = ["ONLY_BINGO", "BLANK_BINGO", "BINGO_NINE_OR_ABOVE"];

export const puzzleCategoryLabel = (tags: string[]) =>
  tags
    .map((t) => categoryLabels[t])
    .filter(Boolean)
    .join(", ");

export const puzzleTagLabels = (tags: string[]) => {
  const shown = new Set(tags);
  // "Bingo" adds nothing to a label that says which kind.
  if (specificBingos.some((t) => shown.has(t))) {
    shown.delete("BINGO");
  }
  return descriptiveLabels
    .filter(([tag]) => shown.has(tag))
    .map(([, label]) => label);
};
