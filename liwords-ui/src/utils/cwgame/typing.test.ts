import { expect, it } from "vitest";
import {
  OMGNumsAlphabet,
  StandardEnglishAlphabet,
  StandardGermanAlphabet,
  StandardNorwegianAlphabet,
} from "../../constants/alphabets";
import { isAltTileKey, isTileKey, typeNumberTile } from "./typing";

it("knows a game's tiles typed in either case, and nothing else", () => {
  expect(isTileKey("å", StandardNorwegianAlphabet)).toBe(true);
  expect(isTileKey("Ø", StandardNorwegianAlphabet)).toBe(true);
  expect(isTileKey("å", StandardEnglishAlphabet)).toBe(false);
  expect(isTileKey("ü", StandardGermanAlphabet)).toBe(true);
  expect(isTileKey("a", StandardEnglishAlphabet)).toBe(true);
  for (const key of ["?", "3", "Dead", "Enter", "", "ß"]) {
    expect(isTileKey(key, StandardEnglishAlphabet)).toBe(false);
  }
});

it("takes only a letter beyond a-z as Alt/Opt's own tile", () => {
  expect(isAltTileKey("å", StandardNorwegianAlphabet)).toBe(true);
  // Alt+a where Alt makes no character: still a shortcut's key
  expect(isAltTileKey("a", StandardNorwegianAlphabet)).toBe(false);
  expect(isAltTileKey("A", StandardEnglishAlphabet)).toBe(false);
});

it("leaves Alt with an OMGNums digit or operator to the browser", () => {
  for (const key of ["2", "+", "-", "*", "/", "=", "x"]) {
    expect(isAltTileKey(key, OMGNumsAlphabet)).toBe(false);
  }
  // made with AltGr or Opt
  for (const key of ["[", "×", "÷"]) {
    expect(isAltTileKey(key, OMGNumsAlphabet)).toBe(true);
  }
});

it("reads [ and two digits as one tile, with Shift held or not", () => {
  const read = (keys: Array<string>) => {
    let typed: string | null = null;
    const acted: Array<string> = [];
    for (const k of keys) {
      const ret = typeNumberTile(typed, k);
      typed = ret.typed;
      if (ret.key !== null) acted.push(ret.key);
    }
    return acted;
  };
  expect(read(["[", "1", "3", "4"])).toEqual(["[13]", "4"]);
  expect(read(["[", "Shift", "1", "Shift", "3"])).toEqual(["[13]"]);
  expect(read(["[", "+", "1", "3"])).toEqual(["+", "1", "3"]);
  expect(read(["[", "1", "[", "1", "3"])).toEqual(["[13]"]);
});
