/** @fileoverview This should subsume most of the files in this directory.
 * Whilst there is a case to be made for fetching most of this stuff from
 * the backend, it is significantly simpler to deal with this in the frontend
 * for now.
 */

import {
  Blank,
  EmptyRackSpaceMachineLetter,
  EmptySpace,
  MachineLetter,
  MachineWord,
} from "../utils/cwgame/common";
import { ThroughTileMarker } from "../utils/cwgame/game_event";

type AlphabetLetter = {
  rune: string; // the character that's on the tile
  score: number;
  count: number; // how many of these there are in the bag
  vowel: boolean;
  category: number; // for detailed view, we split letters into groups.
  bnjyable?: boolean; // whether this letter is bnjyable
  shortcut?: string; // a character that can be used to enter this rune.
  // for example:  'AEIOU,DGLNRT,BCFHMPVWY,JKQXZS?'
  tileDisplay?: string; // in cases like Spanish, this is what actually gets displayed to the user in a tile
  // The rune of the rack tile this one is played from, if that is another: in
  // OMGNums the ± tile is played as a ⊕ or a ⊖, which are only on the board.
  rackTile?: string;
};

export type Alphabet = {
  // Order of letters should be in the desired sorting order for that lexicon.
  letters: Array<AlphabetLetter>;
  // letterMap creates a structure that is faster to access than a list
  letterMap: { [key: string]: AlphabetLetter };
  machineLetterMap: { [key: string]: number };
  shortcutMap: { [key: string]: number };
  // For Catalan we will have L·L, NY, etc. Spanish also has a couple of two-
  // character tiles.
  longestPossibleTileRune: number;
  name: string;
};

export const StandardEnglishAlphabet: Alphabet = {
  letters: [
    { rune: Blank, score: 0, count: 2, vowel: false, category: 3 },
    { rune: "A", score: 1, count: 9, vowel: true, category: 0 },
    { rune: "B", score: 3, count: 2, vowel: false, category: 2 },
    { rune: "C", score: 3, count: 2, vowel: false, category: 2 },
    { rune: "D", score: 2, count: 4, vowel: false, category: 1 },
    { rune: "E", score: 1, count: 12, vowel: true, category: 0 },
    { rune: "F", score: 4, count: 2, vowel: false, category: 2 },
    { rune: "G", score: 2, count: 3, vowel: false, category: 1 },
    {
      rune: "H",
      score: 4,
      count: 2,
      vowel: false,
      category: 2,
      bnjyable: true,
    },
    { rune: "I", score: 1, count: 9, vowel: true, category: 0, bnjyable: true },
    { rune: "J", score: 8, count: 1, vowel: false, category: 3 },
    { rune: "K", score: 5, count: 1, vowel: false, category: 3 },
    { rune: "L", score: 1, count: 4, vowel: false, category: 1 },
    { rune: "M", score: 3, count: 2, vowel: false, category: 2 },
    {
      rune: "N",
      score: 1,
      count: 6,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "O", score: 1, count: 8, vowel: true, category: 0, bnjyable: true },
    { rune: "P", score: 3, count: 2, vowel: false, category: 2 },
    { rune: "Q", score: 10, count: 1, vowel: false, category: 3 },
    { rune: "R", score: 1, count: 6, vowel: false, category: 1 },
    {
      rune: "S",
      score: 1,
      count: 4,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    { rune: "T", score: 1, count: 6, vowel: false, category: 1 },
    { rune: "U", score: 1, count: 4, vowel: true, category: 0 },
    { rune: "V", score: 4, count: 2, vowel: false, category: 2 },
    { rune: "W", score: 4, count: 2, vowel: false, category: 2 },
    {
      rune: "X",
      score: 8,
      count: 1,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    { rune: "Y", score: 4, count: 2, vowel: false, category: 2 },
    {
      rune: "Z",
      score: 10,
      count: 1,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
  ],
  letterMap: {},
  machineLetterMap: {},
  shortcutMap: {},
  longestPossibleTileRune: 1,
  name: "english",
};

export const StandardGermanAlphabet: Alphabet = {
  letters: [
    { rune: Blank, score: 0, count: 2, vowel: false, category: 3 },
    { rune: "A", score: 1, count: 5, vowel: true, category: 0 },
    { rune: "Ä", score: 6, count: 1, vowel: true, category: 3 },
    { rune: "B", score: 3, count: 2, vowel: false, category: 2 },
    { rune: "C", score: 4, count: 2, vowel: false, category: 2 },
    { rune: "D", score: 1, count: 4, vowel: false, category: 1 },
    { rune: "E", score: 1, count: 15, vowel: true, category: 0 },
    { rune: "F", score: 4, count: 2, vowel: false, category: 2 },
    { rune: "G", score: 2, count: 3, vowel: false, category: 1 },
    {
      rune: "H",
      score: 2,
      count: 4,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "I", score: 1, count: 6, vowel: true, category: 0, bnjyable: true },
    { rune: "J", score: 6, count: 1, vowel: false, category: 3 },
    { rune: "K", score: 4, count: 2, vowel: false, category: 2 },
    { rune: "L", score: 2, count: 3, vowel: false, category: 1 },
    { rune: "M", score: 3, count: 4, vowel: false, category: 2 },
    {
      rune: "N",
      score: 1,
      count: 9,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "O", score: 2, count: 3, vowel: true, category: 0, bnjyable: true },
    { rune: "Ö", score: 8, count: 1, vowel: true, category: 3 },
    { rune: "P", score: 4, count: 1, vowel: false, category: 2 },
    { rune: "Q", score: 10, count: 1, vowel: false, category: 3 },
    { rune: "R", score: 1, count: 6, vowel: false, category: 1 },
    {
      rune: "S",
      score: 1,
      count: 7,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "T", score: 1, count: 6, vowel: false, category: 1 },
    { rune: "U", score: 1, count: 6, vowel: true, category: 0 },
    { rune: "Ü", score: 6, count: 1, vowel: true, category: 3 },
    { rune: "V", score: 6, count: 1, vowel: false, category: 3 },
    { rune: "W", score: 3, count: 1, vowel: false, category: 2 },
    {
      rune: "X",
      score: 8,
      count: 1,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    { rune: "Y", score: 10, count: 1, vowel: false, category: 3 },
    {
      rune: "Z",
      score: 3,
      count: 1,
      vowel: false,
      category: 2,
      bnjyable: true,
    },
  ],
  letterMap: {},
  machineLetterMap: {},
  shortcutMap: {},
  longestPossibleTileRune: 1,
  name: "german",
};

export const SuperGermanAlphabet: Alphabet = {
  letters: [
    { rune: Blank, score: 0, count: 4, vowel: false, category: 3 },
    { rune: "A", score: 1, count: 10, vowel: true, category: 0 },
    { rune: "Ä", score: 6, count: 2, vowel: true, category: 3 },
    { rune: "B", score: 3, count: 4, vowel: false, category: 2 },
    { rune: "C", score: 4, count: 4, vowel: false, category: 2 },
    { rune: "D", score: 1, count: 8, vowel: false, category: 1 },
    { rune: "E", score: 1, count: 29, vowel: true, category: 0 },
    { rune: "F", score: 4, count: 4, vowel: false, category: 2 },
    { rune: "G", score: 2, count: 6, vowel: false, category: 1 },
    {
      rune: "H",
      score: 2,
      count: 8,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    {
      rune: "I",
      score: 1,
      count: 11,
      vowel: true,
      category: 0,
      bnjyable: true,
    },
    { rune: "J", score: 6, count: 2, vowel: false, category: 3 },
    { rune: "K", score: 4, count: 4, vowel: false, category: 2 },
    { rune: "L", score: 2, count: 6, vowel: false, category: 1 },
    { rune: "M", score: 3, count: 8, vowel: false, category: 2 },
    {
      rune: "N",
      score: 1,
      count: 17,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "O", score: 2, count: 6, vowel: true, category: 0, bnjyable: true },
    { rune: "Ö", score: 8, count: 2, vowel: true, category: 3 },
    { rune: "P", score: 4, count: 2, vowel: false, category: 2 },
    { rune: "Q", score: 10, count: 2, vowel: false, category: 3 },
    { rune: "R", score: 1, count: 11, vowel: false, category: 1 },
    {
      rune: "S",
      score: 1,
      count: 14,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "T", score: 1, count: 12, vowel: false, category: 1 },
    { rune: "U", score: 1, count: 12, vowel: true, category: 0 },
    { rune: "Ü", score: 6, count: 2, vowel: true, category: 3 },
    { rune: "V", score: 6, count: 2, vowel: false, category: 3 },
    { rune: "W", score: 3, count: 2, vowel: false, category: 2 },
    {
      rune: "X",
      score: 8,
      count: 2,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    { rune: "Y", score: 10, count: 2, vowel: false, category: 3 },
    {
      rune: "Z",
      score: 3,
      count: 2,
      vowel: false,
      category: 2,
      bnjyable: true,
    },
  ],
  letterMap: {},
  machineLetterMap: {},
  shortcutMap: {},
  longestPossibleTileRune: 1,
  name: "german_super",
};

export const StandardNorwegianAlphabet: Alphabet = {
  letters: [
    { rune: Blank, score: 0, count: 2, vowel: false, category: 3 },
    { rune: "A", score: 1, count: 7, vowel: true, category: 0 },
    { rune: "B", score: 4, count: 3, vowel: false, category: 2 },
    { rune: "C", score: 10, count: 1, vowel: false, category: 3 },
    { rune: "D", score: 1, count: 5, vowel: false, category: 1 },
    { rune: "E", score: 1, count: 9, vowel: true, category: 0 },
    { rune: "F", score: 2, count: 4, vowel: false, category: 1 },
    { rune: "G", score: 2, count: 4, vowel: false, category: 1 },
    {
      rune: "H",
      score: 3,
      count: 3,
      vowel: false,
      category: 2,
      bnjyable: true,
    },
    { rune: "I", score: 1, count: 5, vowel: true, category: 0, bnjyable: true },
    { rune: "J", score: 4, count: 2, vowel: false, category: 2 },
    { rune: "K", score: 2, count: 4, vowel: false, category: 1 },
    { rune: "L", score: 1, count: 5, vowel: false, category: 1 },
    { rune: "M", score: 2, count: 3, vowel: false, category: 1 },
    {
      rune: "N",
      score: 1,
      count: 6,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "O", score: 2, count: 4, vowel: true, category: 0, bnjyable: true },
    { rune: "P", score: 4, count: 2, vowel: false, category: 2 },
    { rune: "Q", score: 0, count: 0, vowel: false, category: -1 },
    { rune: "R", score: 1, count: 6, vowel: false, category: 1 },
    {
      rune: "S",
      score: 1,
      count: 6,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "T", score: 1, count: 6, vowel: false, category: 1 },
    { rune: "U", score: 4, count: 3, vowel: true, category: 0 },
    { rune: "V", score: 4, count: 3, vowel: false, category: 2 },
    { rune: "W", score: 8, count: 1, vowel: false, category: 3 },
    {
      rune: "X",
      score: 0,
      count: 0,
      vowel: false,
      category: -1,
      bnjyable: true,
    },
    { rune: "Y", score: 6, count: 1, vowel: false, category: 3 },
    { rune: "Ü", score: 0, count: 0, vowel: true, category: -1 },
    {
      rune: "Z",
      score: 0,
      count: 0,
      vowel: false,
      category: -1,
      bnjyable: true,
    },
    { rune: "Æ", score: 6, count: 1, vowel: true, category: 3 },
    // Norwegian has several letters in its alphabet that there are zero of
    // (we need to show them here for the blank designation panel)
    { rune: "Ä", score: 0, count: 0, vowel: true, category: -1 },
    { rune: "Ø", score: 5, count: 2, vowel: true, category: 3, bnjyable: true },
    { rune: "Ö", score: 0, count: 0, vowel: true, category: -1 },
    { rune: "Å", score: 4, count: 2, vowel: true, category: 2 },
  ],
  letterMap: {},
  machineLetterMap: {},
  shortcutMap: {},
  longestPossibleTileRune: 1,
  name: "norwegian",
};

export const StandardFrenchAlphabet: Alphabet = {
  letters: [
    { rune: Blank, score: 0, count: 2, vowel: false, category: 3 },
    { rune: "A", score: 1, count: 9, vowel: true, category: 0 },
    { rune: "B", score: 3, count: 2, vowel: false, category: 2 },
    { rune: "C", score: 3, count: 2, vowel: false, category: 2 },
    { rune: "D", score: 2, count: 3, vowel: false, category: 1 },
    { rune: "E", score: 1, count: 15, vowel: true, category: 0 },
    { rune: "F", score: 4, count: 2, vowel: false, category: 2 },
    { rune: "G", score: 2, count: 2, vowel: false, category: 1 },
    {
      rune: "H",
      score: 4,
      count: 2,
      vowel: false,
      category: 2,
      bnjyable: true,
    },
    { rune: "I", score: 1, count: 8, vowel: true, category: 0, bnjyable: true },
    { rune: "J", score: 8, count: 1, vowel: false, category: 3 },
    { rune: "K", score: 10, count: 1, vowel: false, category: 3 },
    { rune: "L", score: 1, count: 5, vowel: false, category: 1 },
    { rune: "M", score: 2, count: 3, vowel: false, category: 1 },
    {
      rune: "N",
      score: 1,
      count: 6,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "O", score: 1, count: 6, vowel: true, category: 0, bnjyable: true },
    { rune: "P", score: 3, count: 2, vowel: false, category: 1 },
    { rune: "Q", score: 8, count: 1, vowel: false, category: 3 },
    { rune: "R", score: 1, count: 6, vowel: false, category: 1 },
    {
      rune: "S",
      score: 1,
      count: 6,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    { rune: "T", score: 1, count: 6, vowel: false, category: 1 },
    { rune: "U", score: 1, count: 6, vowel: true, category: 0 },
    { rune: "V", score: 4, count: 2, vowel: false, category: 2 },
    { rune: "W", score: 10, count: 1, vowel: false, category: 3 },
    {
      rune: "X",
      score: 10,
      count: 1,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    { rune: "Y", score: 10, count: 1, vowel: true, category: 3 },
    {
      rune: "Z",
      score: 10,
      count: 1,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
  ],
  letterMap: {},
  machineLetterMap: {},
  shortcutMap: {},
  longestPossibleTileRune: 1,
  name: "french",
};

export const SuperEnglishAlphabet: Alphabet = {
  letters: [
    { rune: Blank, score: 0, count: 4, vowel: false, category: 3 },
    { rune: "A", score: 1, count: 16, vowel: true, category: 0 },
    { rune: "B", score: 3, count: 4, vowel: false, category: 2 },
    { rune: "C", score: 3, count: 6, vowel: false, category: 2 },
    { rune: "D", score: 2, count: 8, vowel: false, category: 1 },
    { rune: "E", score: 1, count: 24, vowel: true, category: 0 },
    { rune: "F", score: 4, count: 4, vowel: false, category: 2 },
    { rune: "G", score: 2, count: 5, vowel: false, category: 1 },
    {
      rune: "H",
      score: 4,
      count: 5,
      vowel: false,
      category: 2,
      bnjyable: true,
    },
    {
      rune: "I",
      score: 1,
      count: 13,
      vowel: true,
      category: 0,
      bnjyable: true,
    },
    { rune: "J", score: 8, count: 2, vowel: false, category: 3 },
    { rune: "K", score: 5, count: 2, vowel: false, category: 3 },
    { rune: "L", score: 1, count: 7, vowel: false, category: 1 },
    { rune: "M", score: 3, count: 6, vowel: false, category: 2 },
    {
      rune: "N",
      score: 1,
      count: 13,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    {
      rune: "O",
      score: 1,
      count: 15,
      vowel: true,
      category: 0,
      bnjyable: true,
    },
    { rune: "P", score: 3, count: 4, vowel: false, category: 2 },
    { rune: "Q", score: 10, count: 2, vowel: false, category: 3 },
    { rune: "R", score: 1, count: 13, vowel: false, category: 1 },
    {
      rune: "S",
      score: 1,
      count: 10,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    { rune: "T", score: 1, count: 15, vowel: false, category: 1 },
    { rune: "U", score: 1, count: 7, vowel: true, category: 0 },
    { rune: "V", score: 4, count: 3, vowel: false, category: 2 },
    { rune: "W", score: 4, count: 4, vowel: false, category: 2 },
    {
      rune: "X",
      score: 8,
      count: 2,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    { rune: "Y", score: 4, count: 4, vowel: false, category: 2 },
    {
      rune: "Z",
      score: 10,
      count: 2,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
  ],
  letterMap: {},
  machineLetterMap: {},
  shortcutMap: {},
  longestPossibleTileRune: 1,
  name: "english_super",
};

export const StandardCatalanAlphabet: Alphabet = {
  letters: [
    { rune: Blank, score: 0, count: 2, vowel: false, category: 3 },
    { rune: "A", score: 1, count: 12, vowel: true, category: 0 },
    { rune: "B", score: 3, count: 2, vowel: false, category: 2 },
    { rune: "C", score: 2, count: 3, vowel: false, category: 2 },
    {
      rune: "Ç",
      score: 10,
      count: 1,
      vowel: false,
      category: 3,
      shortcut: "K",
    },
    { rune: "D", score: 2, count: 3, vowel: false, category: 1 },
    { rune: "E", score: 1, count: 13, vowel: true, category: 0 },
    { rune: "F", score: 4, count: 1, vowel: false, category: 2 },
    { rune: "G", score: 3, count: 2, vowel: false, category: 1 },
    {
      rune: "H",
      score: 8,
      count: 1,
      vowel: false,
      category: 2,
      bnjyable: true,
    },
    { rune: "I", score: 1, count: 8, vowel: true, category: 0, bnjyable: true },
    { rune: "J", score: 8, count: 1, vowel: false, category: 3 },
    { rune: "L", score: 1, count: 4, vowel: false, category: 1 },
    {
      rune: "L·L",
      score: 10,
      count: 1,
      vowel: false,
      category: 3,
      shortcut: "W",
    },
    { rune: "M", score: 2, count: 3, vowel: false, category: 2 },
    {
      rune: "N",
      score: 1,
      count: 6,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    {
      rune: "NY",
      score: 10,
      count: 1,
      vowel: false,
      category: 3,
      shortcut: "Y",
    },
    { rune: "O", score: 1, count: 5, vowel: true, category: 0, bnjyable: true },
    { rune: "P", score: 3, count: 2, vowel: false, category: 2 },
    {
      rune: "QU",
      score: 8,
      count: 1,
      vowel: false,
      category: 3,
      shortcut: "Q",
    },
    { rune: "R", score: 1, count: 8, vowel: false, category: 1 },
    {
      rune: "S",
      score: 1,
      count: 8,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    { rune: "T", score: 1, count: 5, vowel: false, category: 1 },
    { rune: "U", score: 1, count: 4, vowel: true, category: 0 },
    { rune: "V", score: 4, count: 1, vowel: false, category: 2 },
    {
      rune: "X",
      score: 10,
      count: 1,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    {
      rune: "Z",
      score: 8,
      count: 1,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
  ],
  letterMap: {},
  machineLetterMap: {},
  shortcutMap: {},
  longestPossibleTileRune: 3,
  name: "catalan",
};

export const SuperCatalanAlphabet: Alphabet = {
  letters: [
    { rune: Blank, score: 0, count: 5, vowel: false, category: 3 },
    { rune: "A", score: 1, count: 25, vowel: true, category: 0 },
    { rune: "B", score: 3, count: 3, vowel: false, category: 2 },
    { rune: "C", score: 2, count: 5, vowel: false, category: 2 },
    {
      rune: "Ç",
      score: 12,
      count: 2,
      vowel: false,
      category: 3,
      shortcut: "K",
    },
    { rune: "D", score: 2, count: 5, vowel: false, category: 1 },
    { rune: "E", score: 1, count: 27, vowel: true, category: 0 },
    { rune: "F", score: 4, count: 2, vowel: false, category: 2 },
    { rune: "G", score: 3, count: 3, vowel: false, category: 1 },
    {
      rune: "H",
      score: 8,
      count: 2,
      vowel: false,
      category: 2,
      bnjyable: true,
    },
    {
      rune: "I",
      score: 1,
      count: 17,
      vowel: true,
      category: 0,
      bnjyable: true,
    },
    { rune: "J", score: 8, count: 2, vowel: false, category: 3 },
    { rune: "L", score: 1, count: 8, vowel: false, category: 1 },
    {
      rune: "L·L",
      score: 15,
      count: 1,
      vowel: false,
      category: 3,
      shortcut: "W",
    },
    { rune: "M", score: 2, count: 7, vowel: false, category: 2 },
    {
      rune: "N",
      score: 1,
      count: 12,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    {
      rune: "NY",
      score: 10,
      count: 2,
      vowel: false,
      category: 3,
      shortcut: "Y",
    },
    {
      rune: "O",
      score: 1,
      count: 10,
      vowel: true,
      category: 0,
      bnjyable: true,
    },
    { rune: "P", score: 3, count: 3, vowel: false, category: 2 },
    {
      rune: "QU",
      score: 8,
      count: 2,
      vowel: false,
      category: 3,
      shortcut: "Q",
    },
    { rune: "R", score: 1, count: 16, vowel: false, category: 1 },
    {
      rune: "S",
      score: 1,
      count: 19,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    { rune: "T", score: 1, count: 10, vowel: false, category: 1 },
    { rune: "U", score: 1, count: 6, vowel: true, category: 0 },
    { rune: "V", score: 4, count: 2, vowel: false, category: 2 },
    {
      rune: "X",
      score: 10,
      count: 2,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    {
      rune: "Z",
      score: 8,
      count: 2,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
  ],
  letterMap: {},
  machineLetterMap: {},
  shortcutMap: {},
  longestPossibleTileRune: 3,
  name: "catalan_super",
};

export const StandardSpanishAlphabet: Alphabet = {
  letters: [
    { rune: Blank, score: 0, count: 2, vowel: false, category: 3 },
    { rune: "A", score: 1, count: 12, vowel: true, category: 0 },
    { rune: "B", score: 3, count: 2, vowel: false, category: 2 },
    { rune: "C", score: 3, count: 4, vowel: false, category: 2 },
    {
      rune: "[CH]", // In Spanish the multichar runes are defined as having the [ ] brackets.
      score: 5,
      count: 1,
      vowel: false,
      category: 3,
      shortcut: "K",
      tileDisplay: "CH",
    },
    { rune: "D", score: 2, count: 5, vowel: false, category: 1 },
    { rune: "E", score: 1, count: 12, vowel: true, category: 0 },
    { rune: "F", score: 4, count: 1, vowel: false, category: 2 },
    { rune: "G", score: 2, count: 2, vowel: false, category: 1 },
    {
      rune: "H",
      score: 4,
      count: 2,
      vowel: false,
      category: 2,
      bnjyable: true,
    },
    { rune: "I", score: 1, count: 6, vowel: true, category: 0, bnjyable: true },
    { rune: "J", score: 8, count: 1, vowel: false, category: 3 },
    { rune: "L", score: 1, count: 4, vowel: false, category: 1 },
    {
      rune: "[LL]",
      score: 8,
      count: 1,
      vowel: false,
      category: 3,
      tileDisplay: "LL",
      shortcut: "[",
    },
    { rune: "M", score: 3, count: 2, vowel: false, category: 2 },
    {
      rune: "N",
      score: 1,
      count: 5,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    {
      rune: "Ñ",
      score: 8,
      count: 1,
      vowel: false,
      category: 3,
    },
    { rune: "O", score: 1, count: 9, vowel: true, category: 0, bnjyable: true },
    { rune: "P", score: 3, count: 2, vowel: false, category: 2 },
    {
      rune: "Q",
      score: 5,
      count: 1,
      vowel: false,
      category: 3,
    },
    { rune: "R", score: 1, count: 5, vowel: false, category: 1 },
    {
      rune: "[RR]",
      score: 8,
      count: 1,
      vowel: false,
      category: 3,
      tileDisplay: "RR",
      shortcut: "W",
    },
    {
      rune: "S",
      score: 1,
      count: 6,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    { rune: "T", score: 1, count: 4, vowel: false, category: 1 },
    { rune: "U", score: 1, count: 5, vowel: true, category: 0 },
    { rune: "V", score: 4, count: 1, vowel: false, category: 2 },
    {
      rune: "X",
      score: 8,
      count: 1,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    {
      rune: "Y",
      score: 4,
      count: 1,
      vowel: false,
      category: 2,
    },
    {
      rune: "Z",
      score: 10,
      count: 1,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
  ],
  letterMap: {},
  machineLetterMap: {},
  shortcutMap: {},
  longestPossibleTileRune: 4,
  name: "spanish",
};

export const StandardPolishAlphabet: Alphabet = {
  letters: [
    { rune: Blank, score: 0, count: 2, vowel: false, category: 3 },
    { rune: "A", score: 1, count: 9, vowel: true, category: 0 },
    { rune: "Ą", score: 5, count: 1, vowel: true, category: 2 },
    { rune: "B", score: 3, count: 2, vowel: false, category: 1 },
    { rune: "C", score: 2, count: 3, vowel: false, category: 1 },
    { rune: "Ć", score: 6, count: 1, vowel: false, category: 3 },
    { rune: "D", score: 2, count: 3, vowel: false, category: 1 },
    { rune: "E", score: 1, count: 7, vowel: true, category: 0 },
    { rune: "Ę", score: 5, count: 1, vowel: true, category: 2 },
    { rune: "F", score: 5, count: 1, vowel: false, category: 2 },
    { rune: "G", score: 3, count: 2, vowel: false, category: 1 },
    {
      rune: "H",
      score: 3,
      count: 2,
      vowel: false,
      category: 0,
      bnjyable: true,
    },
    { rune: "I", score: 1, count: 8, vowel: true, category: 0, bnjyable: true },
    { rune: "J", score: 3, count: 2, vowel: false, category: 1 },
    { rune: "K", score: 2, count: 3, vowel: false, category: 1 },
    { rune: "L", score: 2, count: 3, vowel: false, category: 1 },
    { rune: "Ł", score: 3, count: 2, vowel: false, category: 1 },
    { rune: "M", score: 2, count: 3, vowel: false, category: 1 },
    {
      rune: "N",
      score: 1,
      count: 5,
      vowel: false,
      category: 0,
      bnjyable: true,
    },
    { rune: "Ń", score: 7, count: 1, vowel: false, category: 3 },
    { rune: "O", score: 1, count: 6, vowel: true, category: 0, bnjyable: true },
    { rune: "Ó", score: 5, count: 1, vowel: true, category: 2 },
    { rune: "P", score: 2, count: 3, vowel: false, category: 1 },
    { rune: "R", score: 1, count: 4, vowel: false, category: 1 },
    {
      rune: "S",
      score: 1,
      count: 4,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "Ś", score: 5, count: 1, vowel: false, category: 2 },
    { rune: "T", score: 2, count: 3, vowel: false, category: 1 },
    { rune: "U", score: 3, count: 2, vowel: true, category: 0 },
    { rune: "W", score: 1, count: 4, vowel: false, category: 1 },
    { rune: "Y", score: 2, count: 4, vowel: true, category: 1 },
    {
      rune: "Z",
      score: 1,
      count: 5,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "Ź", score: 9, count: 1, vowel: false, category: 3 },
    { rune: "Ż", score: 5, count: 1, vowel: false, category: 2 },
  ],
  letterMap: {},
  machineLetterMap: {},
  shortcutMap: {},
  longestPossibleTileRune: 1,
  name: "polish",
};

export const StandardSloveneAlphabet: Alphabet = {
  letters: [
    { rune: Blank, score: 0, count: 2, vowel: false, category: 3 },
    { rune: "A", score: 1, count: 10, vowel: true, category: 0 },
    { rune: "B", score: 4, count: 2, vowel: false, category: 2 },
    { rune: "C", score: 8, count: 1, vowel: false, category: 3 },
    { rune: "Č", score: 5, count: 1, vowel: false, category: 3 },
    { rune: "D", score: 2, count: 4, vowel: false, category: 1 },
    { rune: "E", score: 1, count: 11, vowel: true, category: 0 },
    { rune: "F", score: 10, count: 1, vowel: false, category: 3 },
    { rune: "G", score: 4, count: 2, vowel: false, category: 2 },
    {
      rune: "H",
      score: 5,
      count: 1,
      vowel: false,
      category: 3,
      bnjyable: true,
    },
    { rune: "I", score: 1, count: 9, vowel: true, category: 0, bnjyable: true },
    { rune: "J", score: 1, count: 4, vowel: false, category: 1 },
    { rune: "K", score: 3, count: 3, vowel: false, category: 2 },
    { rune: "L", score: 1, count: 4, vowel: false, category: 1 },
    { rune: "M", score: 3, count: 2, vowel: false, category: 2 },
    {
      rune: "N",
      score: 1,
      count: 7,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "O", score: 1, count: 8, vowel: true, category: 0, bnjyable: true },
    { rune: "P", score: 3, count: 2, vowel: false, category: 2 },
    // Slovene has several letters in its alphabet that there are zero of
    // (we need to show them here for the blank designation panel)
    { rune: "Q", score: 0, count: 0, vowel: false, category: -1 },
    { rune: "R", score: 1, count: 6, vowel: false, category: 1 },
    {
      rune: "S",
      score: 1,
      count: 6,
      vowel: false,
      category: 1,
      bnjyable: true,
    },
    { rune: "Š", score: 6, count: 1, vowel: false, category: 3 },
    { rune: "T", score: 1, count: 4, vowel: false, category: 1 },
    { rune: "U", score: 3, count: 2, vowel: true, category: 0 },
    { rune: "V", score: 2, count: 4, vowel: false, category: 1 },
    { rune: "W", score: 0, count: 0, vowel: false, category: -1 },
    {
      rune: "X",
      score: 0,
      count: 0,
      vowel: false,
      category: -1,
      bnjyable: true,
    },
    { rune: "Y", score: 0, count: 0, vowel: false, category: -1 },
    {
      rune: "Z",
      score: 4,
      count: 2,
      vowel: false,
      category: 2,
      bnjyable: true,
    },
    { rune: "Ž", score: 10, count: 1, vowel: false, category: 3 },
  ],
  letterMap: {},
  machineLetterMap: {},
  shortcutMap: {},
  longestPossibleTileRune: 1,
  name: "slovene",
};

const omgNumsTile = (
  rune: string,
  score: number,
  count: number,
  category: number,
  extra: Partial<AlphabetLetter> = {},
): AlphabetLetter => ({ rune, score, count, vowel: false, category, ...extra });

// OMGNums, the crossword game of equations. The tiles, in the server's order
// (letterdistributions/omgnums): the digits, 10 to 20 on one tile each, the
// operators, the two choice tiles, and what those are played as.
export const OMGNumsAlphabet: Alphabet = {
  letters: [
    omgNumsTile(Blank, 0, 4, 3),
    ...[
      [1, 5],
      [1, 6],
      [1, 6],
      [1, 5],
      [2, 5],
      [2, 4],
      [2, 4],
      [2, 4],
      [2, 4],
      [2, 4],
    ].map(([score, count], n) => omgNumsTile(`${n}`, score, count, 0)),
    ...[
      [3, 2],
      [4, 1],
      [3, 2],
      [6, 1],
      [4, 1],
      [4, 1],
      [4, 1],
      [6, 1],
      [4, 1],
      [7, 1],
      [5, 1],
    ].map(([score, count], n) =>
      omgNumsTile(`[${n + 10}]`, score, count, 1, { tileDisplay: `${n + 10}` }),
    ),
    omgNumsTile("+", 2, 4, 2),
    omgNumsTile("−", 2, 4, 2),
    omgNumsTile("×", 2, 4, 2),
    omgNumsTile("÷", 2, 4, 2),
    omgNumsTile("=", 1, 11, 2),
    omgNumsTile("±", 1, 5, 2),
    omgNumsTile("[×÷]", 1, 4, 2, { tileDisplay: "×÷" }),
    omgNumsTile("⊕", 1, 0, -1, { tileDisplay: "+", rackTile: "±" }),
    omgNumsTile("⊖", 1, 0, -1, { tileDisplay: "−", rackTile: "±" }),
    omgNumsTile("⊗", 1, 0, -1, { tileDisplay: "×", rackTile: "[×÷]" }),
    omgNumsTile("⊘", 1, 0, -1, { tileDisplay: "÷", rackTile: "[×÷]" }),
  ],
  letterMap: {},
  machineLetterMap: {},
  shortcutMap: {},
  longestPossibleTileRune: 4,
  name: "omgnums",
};

// Create letter maps for faster access.
[
  StandardEnglishAlphabet,
  StandardGermanAlphabet,
  SuperGermanAlphabet,
  StandardNorwegianAlphabet,
  StandardFrenchAlphabet,
  SuperEnglishAlphabet,
  StandardCatalanAlphabet,
  SuperCatalanAlphabet,
  StandardSpanishAlphabet,
  StandardPolishAlphabet,
  StandardSloveneAlphabet,
  OMGNumsAlphabet,
].forEach((alph) => {
  alph.letters.forEach((letter, idx) => {
    alph.letterMap[letter.rune] = letter;
    alph.machineLetterMap[letter.rune] = idx;
    if (letter.shortcut) {
      alph.shortcutMap[letter.shortcut] = idx;
    }
  });
});

export const alphabetFromName = (
  letterDistribution: string | undefined,
): Alphabet => {
  switch (letterDistribution) {
    case "norwegian":
      return StandardNorwegianAlphabet;
    case "german":
      return StandardGermanAlphabet;
    case "german_super":
      return SuperGermanAlphabet;
    case "english":
      return StandardEnglishAlphabet;
    case "french":
      return StandardFrenchAlphabet;
    case "english_super":
      return SuperEnglishAlphabet;
    case "catalan":
      return StandardCatalanAlphabet;
    case "catalan_super":
      return SuperCatalanAlphabet;
    case "spanish":
      return StandardSpanishAlphabet;
    case "polish":
      return StandardPolishAlphabet;
    case "slovene":
      return StandardSloveneAlphabet;
    case "omgnums":
      return OMGNumsAlphabet;
    default:
      return StandardEnglishAlphabet;
  }
};

export const isOMGNums = (alphabet: Alphabet): boolean =>
  alphabet.name === OMGNumsAlphabet.name;

// The rack tile a tile on the board was played from: the blank for a blank
// given a letter, ± for a ⊕, else the tile itself.
export const rackTileOf = (
  ml: MachineLetter,
  alphabet: Alphabet,
): MachineLetter => {
  if (ml > EmptyRackSpaceMachineLetter) {
    return 0;
  }
  const rackTile = alphabet.letters[ml]?.rackTile;
  return rackTile === undefined ? ml : alphabet.machineLetterMap[rackTile];
};

// A tile taken off the board, as the rack shows it: a blank keeps showing the
// letter it had (see isRackBlank), a ⊕ is the ± again.
export const asShownOnRack = (
  ml: MachineLetter,
  alphabet: Alphabet,
): MachineLetter =>
  ml > EmptyRackSpaceMachineLetter ? ml : rackTileOf(ml, alphabet);

// The tiles a choice tile can be played as (⊕ and ⊖ for ±); none for any
// other tile.
export const choicesOf = (
  ml: MachineLetter,
  alphabet: Alphabet,
): Array<MachineLetter> => {
  const rune = alphabet.letters[ml]?.rune;
  if (ml === 0 || rune === undefined) {
    return [];
  }
  return alphabet.letters.flatMap((l, idx) =>
    l.rackTile === rune ? [idx] : [],
  );
};

// Whether a tile placed on the board still has to be told what it is: a blank
// with no letter, or a choice tile.
export const isUndecided = (ml: MachineLetter, alphabet: Alphabet): boolean =>
  ml === 0 || choicesOf(ml, alphabet).length > 0;

// The letters a blank can be: any but a choice tile, or one played from one.
// They come first in an alphabet, so there are as many steps through them.
export const blankLetters = (alphabet: Alphabet): Array<MachineLetter> =>
  alphabet.letters.flatMap((l, idx) =>
    idx > 0 && l.rackTile === undefined && !choicesOf(idx, alphabet).length
      ? [idx]
      : [],
  );

// A letter as a blank played as it is written: in lowercase, or, where it has
// none (OMGNums' 5), after a "?".
const onBlank = (rune: string): string => {
  const lower = rune.toLowerCase();
  return lower === rune ? `${Blank}${rune}` : lower;
};

export const scoreFor = (
  alphabet: Alphabet,
  ml: MachineLetter | null,
): number => {
  if (ml == null) {
    return 0;
  }
  if (alphabet.letters[ml]) {
    return alphabet.letters[ml].score;
  }
  return 0;
};

export const machineLetterToDisplayedTile = (
  i: MachineLetter,
  alphabet: Alphabet,
): string => {
  if (i === 0) {
    return Blank;
  }
  let rn = "";

  const isBlank = i > 0x80;
  const unblanked = i & 0x07f;

  if (isBlank) {
    const rawML = alphabet.letters[unblanked];
    if (rawML != undefined) {
      if (rawML.tileDisplay) {
        rn = rawML.tileDisplay.toLowerCase();
      } else {
        rn = rawML.rune.toLowerCase();
      }
    }
  } else {
    const rawML = alphabet.letters[i];
    if (rawML != undefined) {
      if (rawML.tileDisplay) {
        rn = rawML.tileDisplay;
      } else {
        rn = rawML.rune;
      }
    }
  }
  return rn;
};

export const machineLetterToRune = (
  i: MachineLetter,
  alphabet: Alphabet,
  usePlaythrough?: boolean,
  useBracketsForMultichar?: boolean,
): string => {
  if (i === 0) {
    return usePlaythrough ? ThroughTileMarker : Blank;
  }
  if (i === EmptyRackSpaceMachineLetter) {
    return " ";
  }
  let rn = "";

  const isBlank = i > 0x80;
  const unblanked = i & 0x07f;

  rn = alphabet.letters[isBlank ? unblanked : i]?.rune ?? "";
  if (useBracketsForMultichar && rn.length > 1 && rn[0] !== "[") {
    rn = `[${rn}]`;
  }
  return isBlank && rn !== "" ? onBlank(rn) : rn;
};

export const machineWordToRunes = (
  arr: Array<MachineLetter>,
  alphabet: Alphabet,
  usePlaythrough?: boolean,
  useBracketsForMultichar?: boolean,
): string => {
  let s = "";
  arr.forEach((v) => {
    s += machineLetterToRune(
      v,
      alphabet,
      usePlaythrough,
      useBracketsForMultichar,
    );
  });
  return s;
};

export const machineWordToRuneArray = (
  arr: Array<MachineLetter>,
  alphabet: Alphabet,
  usePlaythrough?: boolean,
): string[] => {
  const s: string[] = [];
  arr.forEach((v) => {
    s.push(machineLetterToRune(v, alphabet, usePlaythrough));
  });
  return s;
};

// runesToMachineWord reads tiles as the board has them, where a "?" before a
// letter without a lowercase is a blank played as it (OMGNums' "?5").
export const runesToMachineWord = (
  runes: string,
  alphabet: Alphabet,
): MachineWord => readRunes(runes, alphabet, true);

// rackToMachineWord reads tiles as a rack or an exchange has them, where a "?"
// is always a blank by itself: "?5" is a blank and a 5.
export const rackToMachineWord = (
  runes: string,
  alphabet: Alphabet,
): MachineWord => readRunes(runes, alphabet, false);

const readRunes = (
  runes: string,
  alphabet: Alphabet,
  onBoard: boolean,
): MachineWord => {
  const bts: Array<MachineLetter> = [];
  const chars = Array.from(runes);
  let i = 0;
  let match;
  while (i < chars.length) {
    match = false;
    if (onBoard && chars[i] === Blank) {
      for (let j = i + 1 + alphabet.longestPossibleTileRune; j > i + 1; j--) {
        const rune = chars.slice(i + 1, j).join("");
        const ml = alphabet.machineLetterMap[rune];
        if (j <= chars.length && ml > 0 && rune.toLowerCase() === rune) {
          bts.push(0x80 | ml);
          i = j;
          match = true;
          break;
        }
      }
      if (match) {
        continue;
      }
    }
    for (let j = i + alphabet.longestPossibleTileRune; j > i; j--) {
      if (j > chars.length) {
        continue;
      }
      const rune = chars.slice(i, j).join("");
      if (rune === ThroughTileMarker) {
        bts.push(0);
        i = j;
        match = true;
        break;
      } else if (alphabet.machineLetterMap[rune] != undefined) {
        bts.push(alphabet.machineLetterMap[rune]);
        i = j;
        match = true;
        break;
      } else if (alphabet.machineLetterMap[rune.toUpperCase()] != undefined) {
        bts.push(0x80 | alphabet.machineLetterMap[rune.toUpperCase()]);
        i = j;
        match = true;
        break;
      }
    }
    if (!match) {
      // Check if it's a through play.
      // This is not very clean.
      if (chars[i] === ThroughTileMarker) {
        bts.push(0);
        i++;
      } else if (chars[i] === EmptySpace) {
        bts.push(EmptyRackSpaceMachineLetter);
        i++;
      } else {
        throw new Error("cannot convert " + runes + " to uint8array");
      }
    }
  }

  return bts;
};

// playedTilesToMachineWord reads the tiles of a move as an analysis writes
// them. Since macondo v1.0.4 the letters a play goes through are named in
// parentheses, "TA(B)OURIN"; analyses saved before dot them, "TA.OURIN".
// Either way each played-through square is a 0, as runesToMachineWord gives
// for a dot.
export const playedTilesToMachineWord = (
  tiles: string,
  alphabet: Alphabet,
): MachineWord => {
  const bts: MachineWord = [];
  let last = 0;
  for (const m of tiles.matchAll(/\(([^)]*)\)/g)) {
    bts.push(...runesToMachineWord(tiles.slice(last, m.index), alphabet));
    const through = runesToMachineWord(m[1], alphabet).length;
    for (let k = 0; k < through; k++) {
      bts.push(0);
    }
    last = m.index + m[0].length;
  }
  bts.push(...runesToMachineWord(tiles.slice(last), alphabet));
  return bts;
};

export const runesToRuneArray = (
  runes: string,
  alphabet: Alphabet,
): string[] => {
  const arr = [];
  const chars = Array.from(runes);
  let i = 0;
  let match;
  while (i < chars.length) {
    match = false;
    for (let j = i + alphabet.longestPossibleTileRune; j > i; j--) {
      if (j > chars.length) {
        continue;
      }
      const rune = chars.slice(i, j).join("");
      if (
        rune === ThroughTileMarker ||
        alphabet.machineLetterMap[rune] != undefined ||
        alphabet.machineLetterMap[rune.toUpperCase()] != undefined
      ) {
        arr.push(rune);
        i = j;
        match = true;
        break;
      }
    }
    if (!match) {
      throw new Error("cannot convert " + runes + " to rune array");
    }
  }

  return arr;
};

// The labels a rack's tile is written with, as a map: each tile's own, and
// the one it takes on a blank (its own in lowercase, as a blank is written);
// "?" is the blank. What is typed is looked up as it is, never changed in
// case: a label is either in the map or names no tile.
const labelMaps = new WeakMap<Alphabet, Map<string, MachineLetter>>();
export const tileLabels = (alphabet: Alphabet): Map<string, MachineLetter> => {
  const known = labelMaps.get(alphabet);
  if (known) {
    return known;
  }
  const labels = new Map<string, MachineLetter>();
  alphabet.letters.forEach((letter, ml) => labels.set(letter.rune, ml));
  alphabet.letters.forEach((letter, ml) => {
    const onBlank = letter.rune.toLowerCase();
    if (!labels.has(onBlank)) {
      labels.set(onBlank, ml);
    }
  });
  labelMaps.set(alphabet, labels);
  return labels;
};

// The rack tiles text names, each by a label of tileLabels, the longest that
// fits first, a "." the blank and a space an empty slot, as runesToMachineWord
// reads them; null if some of it names no tile.
export const labelsToTiles = (
  text: string,
  alphabet: Alphabet,
): Array<MachineLetter> | null => {
  const labels = tileLabels(alphabet);
  const chars = Array.from(text);
  const tiles: Array<MachineLetter> = [];
  for (let i = 0; i < chars.length; ) {
    let read = false;
    for (
      let j = Math.min(chars.length, i + alphabet.longestPossibleTileRune);
      j > i;
      j--
    ) {
      const ml = labels.get(chars.slice(i, j).join(""));
      if (ml !== undefined) {
        tiles.push(ml);
        i = j;
        read = true;
        break;
      }
    }
    if (read) {
      continue;
    }
    if (chars[i] === ThroughTileMarker) {
      tiles.push(0);
    } else if (chars[i] === EmptySpace) {
      tiles.push(EmptyRackSpaceMachineLetter);
    } else {
      return null;
    }
    i++;
  }
  return tiles;
};

// used for keypresses: the rack tile a key names, by a label of tileLabels,
// or by the shortcut key the board types it with (a Spanish game's K for its
// CH), that one in either case as a letter's label is.
export const getMachineLetterForKey = (
  key: string,
  alphabet: Alphabet,
): MachineLetter | null => {
  const ml = tileLabels(alphabet).get(key);
  if (ml !== undefined) {
    return ml;
  }
  if (key in alphabet.shortcutMap) {
    return alphabet.shortcutMap[key];
  }
  for (const [shortcut, sml] of Object.entries(alphabet.shortcutMap)) {
    if (shortcut.toLowerCase() === key) {
      return sml;
    }
  }
  return null;
};

// this function is more of a helper function for tests.
export const englishLetterToML = (letter: string): MachineLetter => {
  const alphabet = StandardEnglishAlphabet;
  const arr = runesToMachineWord(letter, alphabet);
  return arr[0];
};
