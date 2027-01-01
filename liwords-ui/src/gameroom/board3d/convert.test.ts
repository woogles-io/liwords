import { expect, it } from "vitest";
import {
  Alphabet,
  OMGNumsAlphabet,
  runesToMachineWord,
  StandardEnglishAlphabet,
} from "../../constants/alphabets";
import { GameState } from "../../store/reducers/game_reducer";
import { convertGameStateTo3DData } from "./convert";

const convert = (alphabet: Alphabet, tiles: string, pool = {}) => {
  const letters = runesToMachineWord(tiles, alphabet);
  return convertGameStateTo3DData(
    {
      board: { dim: letters.length, letters, gridLayout: [] },
      players: [],
      onturn: 0,
      pool,
      turns: [],
    } as unknown as GameState,
    alphabet,
  );
};

it("scores a + as its own tile, not as a choice tile played as one", () => {
  const { boardArray } = convert(OMGNumsAlphabet, "+⊕5?5.");
  expect(boardArray[0]).toEqual([
    { face: "+", score: 2, isBlank: false },
    { face: "+", score: 1, isBlank: false },
    { face: "5", score: 2, isBlank: false },
    { face: "5", score: 0, isBlank: true },
    null,
  ]);
});

it("keeps a word game's blanks and unseen tiles", () => {
  const { boardArray, remainingTiles } = convert(
    StandardEnglishAlphabet,
    "Qq",
    { 0: 2, 1: 9, 2: 0 },
  );
  expect(boardArray[0]).toEqual([
    { face: "Q", score: 10, isBlank: false },
    { face: "Q", score: 0, isBlank: true },
  ]);
  expect(remainingTiles).toEqual([
    { tile: { face: "?", score: 0, isBlank: false }, count: 2 },
    { tile: { face: "A", score: 1, isBlank: false }, count: 9 },
  ]);
});
