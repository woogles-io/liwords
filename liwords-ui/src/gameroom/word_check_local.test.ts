import {
  machineWordToRunes,
  StandardCatalanAlphabet,
  StandardEnglishAlphabet,
  StandardSpanishAlphabet,
} from "../constants/alphabets";
import { tilesByLabel } from "./word_check_local";

// read back by each tile's own label, as the server answers
const read = (word: string, alphabet = StandardEnglishAlphabet) => {
  const mw = tilesByLabel(word, alphabet);
  return mw && machineWordToRunes(mw, alphabet);
};

// the cases of TestCheckWord and TestCheckWordReadsTiles in
// pkg/gameplay/word_check_test.go, which the page must read alike
it("reads a word's letters in either case, as the server does", () => {
  expect(read("qi")).toBe("QI");
  expect(read("NAIAD")).toBe("NAIAD");
  for (const w of ["Q1", "", "Q?", "?", "QI.", "QI ZA", "Q I"]) {
    expect(read(w)).toBeNull();
  }
});

it("reads a tile of several letters by its label only", () => {
  expect(read("[CH]ICO", StandardSpanishAlphabet)).toBe("[CH]ICO");
  expect(read("[ch]ico", StandardSpanishAlphabet)).toBe("[CH]ICO");
  // a C and an H, another spelling
  expect(read("chico", StandardSpanishAlphabet)).toBe("CHICO");
  // never in other case
  expect(read("[Ch]ICO", StandardSpanishAlphabet)).toBeNull();
  expect(read("col·legi", StandardCatalanAlphabet)).toBe("COL·LEGI");
  expect(read("anys", StandardCatalanAlphabet)).toBe("ANYS");
  expect(tilesByLabel("QUATRE", StandardCatalanAlphabet)).toHaveLength(5);
  expect(tilesByLabel("LLIBRE", StandardCatalanAlphabet)).toHaveLength(6);
  // a period is a gap, not the dot
  expect(read("col.legi", StandardCatalanAlphabet)).toBeNull();
});
