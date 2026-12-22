import {
  asShownOnRack,
  blankLetters,
  choicesOf,
  machineLetterToDisplayedTile,
  machineWordToRunes,
  OMGNumsAlphabet as alphabet,
  rackToMachineWord,
  rackTileOf,
  runesToMachineWord,
} from "../../constants/alphabets";
import { OMGNumsGridLayout } from "../../constants/board_layout";
import { Board } from "./board";
import {
  EmptyRackSpaceMachineLetter,
  EphemeralTile,
  MachineWord,
} from "./common";
import { tilesetToMoveDisplay, tilesetToMoveEvent } from "./game_event";
import { calculateTemporaryScore } from "./scoring";
import {
  designateBlank,
  handleDroppedTile,
  handleKeyPress,
  returnTileToRack,
} from "./tile_placement";

const ml = (rune: string) => alphabet.machineLetterMap[rune];
const blank = (rune: string) => 0x80 | ml(rune);
const board = () => new Board(OMGNumsGridLayout);

// Types keys at the start of a row, as the board panel hands them on.
const type = (rack: string, keys: Array<string>, row = 7, col = 7) => {
  let arrow = { row, col, horizontal: true, show: true };
  let left: MachineWord = rackToMachineWord(rack, alphabet);
  let placed = new Set<EphemeralTile>();
  let score: number | undefined;
  for (const key of keys) {
    const ret = handleKeyPress(arrow, board(), key, left, placed, alphabet);
    if (ret === null) continue;
    arrow = ret.newArrow;
    left = ret.newDisplayedRack;
    placed = ret.newPlacedTiles;
    score = ret.playScore;
  }
  const word = Array.from(placed)
    .sort((a, b) => a.col - b.col)
    .map((t) => t.letter);
  return {
    word: machineWordToRunes(word, alphabet),
    left: machineWordToRunes(
      left.filter((t) => t !== EmptyRackSpaceMachineLetter),
      alphabet,
    ),
    placed,
    score,
    arrow,
  };
};

it("has the server's 100 tiles, in its order", () => {
  expect(alphabet.letters.reduce((n, l) => n + l.count, 0)).toBe(100);
  expect(alphabet.letters.length).toBe(33);
  expect(["0", "9", "[10]", "[20]", "+", "=", "±", "⊕", "⊘"].map(ml)).toEqual([
    1, 10, 11, 21, 22, 26, 27, 29, 32,
  ]);
});

it("reads a ? as the board has it, and as a rack has it", () => {
  const played = [ml("1"), blank("[17]"), 0, ml("⊕"), blank("5")];
  expect(runesToMachineWord("1?[17].⊕?5", alphabet)).toEqual(played);
  expect(machineWordToRunes(played, alphabet, true)).toBe("1?[17].⊕?5");
  expect(rackToMachineWord("??5[17][×÷]", alphabet)).toEqual([
    0,
    0,
    ml("5"),
    ml("[17]"),
    ml("[×÷]"),
  ]);
});

it("draws tiles by their faces", () => {
  const faces = [ml("[13]"), blank("[13]"), ml("⊖"), ml("[×÷]")].map((t) =>
    machineLetterToDisplayedTile(t, alphabet),
  );
  expect(faces).toEqual(["13", "13", "−", "×÷"]);
});

it("knows the tile each was played from", () => {
  expect(rackTileOf(ml("⊕"), alphabet)).toBe(ml("±"));
  expect(rackTileOf(blank("5"), alphabet)).toBe(0);
  expect(rackTileOf(ml("5"), alphabet)).toBe(ml("5"));
  expect(asShownOnRack(blank("5"), alphabet)).toBe(blank("5"));
  expect(choicesOf(ml("±"), alphabet)).toEqual([ml("⊕"), ml("⊖")]);
  expect(choicesOf(ml("+"), alphabet)).toEqual([]);
  // digits, 10 to 20, and + − × ÷ =
  expect(blankLetters(alphabet)).toEqual(
    Array.from({ length: 26 }, (_, i) => i + 1),
  );
});

it("scores as the server does", () => {
  // macondo's case: 8 tiles, 48 and the bingo of 40
  const placed = new Set(
    runesToMachineWord("1+2×?[17]=35", alphabet).map((letter, col) => ({
      row: 7,
      col,
      letter,
    })),
  );
  expect(calculateTemporaryScore(placed, board(), alphabet)).toBe(88);
});

it("types an equation with a keyboard's operators", () => {
  const t = type("5578−×÷=", ["5", "/", "5", "=", "8", "-", "7"]);
  expect(t.word).toBe("5÷5=8−7");
  expect(t.left).toBe("×");
  expect(t.score).toBe(19);
});

it("types a choice tile before a blank, and its own tile before that", () => {
  expect(type("?±+1", ["+"]).word).toBe("+");
  expect(type("?±1", ["+"])).toMatchObject({ word: "⊕", left: "?1" });
  expect(type("?[×÷]1", ["/"])).toMatchObject({ word: "⊘", left: "?1" });
  expect(type("?1", ["+"])).toMatchObject({ word: "?+", left: "1" });
  expect(type("1", ["+"]).word).toBe("");
});

it("types a tile of 10 to 20", () => {
  expect(type("[13]3", ["[13]"])).toMatchObject({ word: "[13]", left: "3" });
  // 1 then 3 joins into the 13 the rack holds, without a 3
  const joined = type("1[13]5", ["1", "3"]);
  expect(joined).toMatchObject({ word: "[13]", left: "15" });
  expect(joined.arrow.col).toBe(8);
  // but not when there is a 3
  expect(type("1[13]3", ["1", "3"])).toMatchObject({
    word: "13",
    left: "[13]",
  });
});

it("asks what a choice tile dropped on the board is", () => {
  const rack = rackToMachineWord("±1", alphabet);
  const dropped = handleDroppedTile(
    7,
    7,
    board(),
    rack,
    new Set(),
    0,
    -1,
    alphabet,
  )!;
  expect(dropped.isUndesignated).toBe(true);
  const one = { row: 7, col: 8, letter: ml("1") };
  const tiles = new Set([...dropped.newPlacedTiles, one]);
  expect(tilesetToMoveEvent(tiles, board(), "g", alphabet)).toBeNull();

  const chosen = designateBlank(
    board(),
    tiles,
    dropped.newDisplayedRack,
    ml("⊖"),
    alphabet,
  )!;
  const evt = tilesetToMoveEvent(chosen.newPlacedTiles, board(), "g", alphabet);
  expect(Array.from(evt!.machineLetters)).toEqual([ml("⊖"), ml("1")]);
  expect(tilesetToMoveDisplay(chosen.newPlacedTiles, board(), alphabet)).toBe(
    "8H ⊖1",
  );

  // back on the rack it is the ± again
  const back = returnTileToRack(
    board(),
    dropped.newDisplayedRack,
    chosen.newPlacedTiles,
    alphabet,
    0,
    707,
  )!;
  expect(back.newDisplayedRack).toEqual(rack);
});
