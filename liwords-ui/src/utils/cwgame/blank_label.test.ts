import { someTileLayout } from "./scoring.test";
import {
  handleKeyPress,
  handleTileDeletion,
  returnTileToRack,
} from "./tile_placement";
import { Board } from "./board";
import {
  isRackBlank,
  keepBlankLabels,
  plainRackTile,
  stepBlankLabel,
  uniqueTileIdx,
} from "./common";
import { StandardEnglishAlphabet } from "../../constants/alphabets";

// English: the blank and A to Z
const numLetters = StandardEnglishAlphabet.letters.length;

it("steps a blank's letter on and back, round through no letter", () => {
  expect(stepBlankLabel(0, 1, numLetters)).toBe(0x80 | 1); // A
  expect(stepBlankLabel(0x80 | 1, 1, numLetters)).toBe(0x80 | 2); // B
  expect(stepBlankLabel(0x80 | 26, 1, numLetters)).toBe(0); // Z, then none
  expect(stepBlankLabel(0, -1, numLetters)).toBe(0x80 | 26); // back to Z
  expect(stepBlankLabel(0x80 | 1, -1, numLetters)).toBe(0); // A, back to none
});

it("counts a blank showing a letter as a blank, and the gap as neither", () => {
  expect(isRackBlank(0)).toBe(true);
  expect(isRackBlank(0x80 | 5)).toBe(true);
  expect(isRackBlank(0x80)).toBe(false);
  expect(isRackBlank(5)).toBe(false);
  expect(plainRackTile(0x80 | 5)).toBe(0);
  expect(plainRackTile(0x80)).toBe(0x80);
  expect(plainRackTile(5)).toBe(5);
});

it("plays a blank showing a letter as the blank it is", () => {
  const board = new Board();
  board.setTileLayout(someTileLayout);
  const arrow = { row: 7, col: 8, horizontal: true, show: true };
  // the blank shows E; L is typed as a blank
  const resp = handleKeyPress(
    arrow,
    board,
    "L",
    [0x80, 0x80, 15, 0x80 | 5, 20, 21, 22],
    new Set(),
    StandardEnglishAlphabet,
  );
  expect(resp?.newPlacedTiles).toStrictEqual(
    new Set([{ row: 7, col: 8, letter: 12 | 0x80 }]),
  );
  expect(resp?.newDisplayedRack).toStrictEqual([
    0x80, 0x80, 15, 0x80, 20, 21, 22,
  ]);
});

it("keeps the letters the blanks on the rack show, from the left", () => {
  // shown: a gap, a blank showing E, A, a blank showing S; the rack has
  // its blanks first
  expect(
    keepBlankLabels([0x80, 0x80 | 5, 1, 0x80 | 19], [0, 0, 1, 12]),
  ).toStrictEqual([0x80 | 5, 0x80 | 19, 1, 12]);
  // a blank that was played comes back as a blank
  expect(keepBlankLabels([0x80, 1], [0, 1])).toStrictEqual([0, 1]);
});

it("takes a blank back from the board showing the letter it had", () => {
  const board = new Board();
  board.setTileLayout(someTileLayout);
  // a blank placed as L at the arrow; backspace takes it back
  const arrow = { row: 7, col: 8, horizontal: true, show: true };
  const placed = new Set([{ row: 7, col: 8, letter: 0x80 | 12 }]);
  const deleted = handleTileDeletion(
    arrow,
    [0x80, 15, 20],
    placed,
    board,
    StandardEnglishAlphabet,
  );
  expect(deleted.newDisplayedRack).toStrictEqual([0x80 | 12, 15, 20]);
  // dragged back to the rack instead
  const returned = returnTileToRack(
    board,
    [0x80, 15, 20],
    placed,
    StandardEnglishAlphabet,
    -1,
    uniqueTileIdx(7, 8),
  );
  // (where it lands is stableInsertRack's business)
  expect(returned?.newDisplayedRack).toContain(0x80 | 12);
});
