import variables from "../../base.module.scss";
const { screenSizeLaptop, screenSizeTablet } = variables;

export type MachineLetter = number;
export type MachineWord = Array<MachineLetter>;

export type EphemeralTile = {
  // ephemeron <3 you are missed
  row: number;
  col: number;
  letter: MachineLetter;
};

// An EmptyRackSpaceMachineLetter is an empty space on a rack. We don't make it
// a 0 because that is a blank. 0x80 would be a "lowercase blank", which
// doesn't exist. This is a good "gap" letter.
export const EmptyRackSpaceMachineLetter: MachineLetter = 0x80;
export const EmptySpace = " ";
export const EmptyBoardSpaceMachineLetter: MachineLetter = 0;
export const BlankMachineLetter: MachineLetter = 0;
export const Blank = "?";

// On the rack, a blank may show a letter the player gave it while trying
// words (0x80 | letter, as a blank on the board shows its letter). It is
// only a reminder: the tile is still a blank, and is played, exchanged and
// counted as one. The rack's gap is 0x80 itself, with no letter.
export const isRackBlank = (ml: MachineLetter): boolean =>
  ml === BlankMachineLetter || ml > EmptyRackSpaceMachineLetter;

export const plainRackTile = (ml: MachineLetter): MachineLetter =>
  ml > EmptyRackSpaceMachineLetter ? BlankMachineLetter : ml;

// The rack given, with the letters shown on the blanks of the rack shown
// (see isRackBlank) put on its blanks, in order from the left.
export const keepBlankLabels = (
  shown: Array<MachineLetter>,
  rack: Array<MachineLetter>,
): Array<MachineLetter> => {
  const labels = shown.filter((ml) => ml > EmptyRackSpaceMachineLetter);
  let next = 0;
  return rack.map((ml) =>
    ml === BlankMachineLetter && next < labels.length ? labels[next++] : ml,
  );
};

// The blank's letter one step on (delta 1) or back (delta -1), in the
// alphabet's order, numLetters counting the blank: no letter, then each
// letter, then no letter again.
export const stepBlankLabel = (
  ml: MachineLetter,
  delta: number,
  numLetters: number,
): MachineLetter => {
  const at = ml > EmptyRackSpaceMachineLetter ? ml & 0x7f : 0;
  const next = (((at + delta) % numLetters) + numLetters) % numLetters;
  return next === 0 ? BlankMachineLetter : 0x80 | next;
};
// PlayedTiles is made for quick indexing of a recently placed tile.
export type PlayedTiles = { [tilecoords: string]: boolean };

// PlayerOfTiles maps to onturn. May continue to map challenged-off squares.
export type PlayerOfTiles = { [tilecoords: string]: number };

export enum Direction {
  Horizontal,
  Vertical,
}

// True when the main input is a finger rather than a mouse and keyboard,
// unlike isTouchDevice, which also matches touchscreen laptops.
export const hasTouchPrimaryInput = () =>
  window.matchMedia?.("(hover: none) and (pointer: coarse)").matches ?? false;

export const isTouchDevice = () => {
  const userAgent = navigator.userAgent || navigator.vendor;
  if (/android/i.test(userAgent) || /iPad|iPhone|iPod/.test(userAgent)) {
    return true;
  }
  return !!("ontouchstart" in window);
};

export const isMac = () => {
  const userAgent = navigator.userAgent || navigator.vendor;
  return /Mac/i.test(userAgent);
};

export const isWindows = () => {
  const userAgent = navigator.userAgent || navigator.vendor;
  return /Win/i.test(userAgent);
};

export const uniqueTileIdx = (row: number, col: number): number => {
  // Just a unique number to identify a row,col coordinate.
  return row * 100 + col;
};

export const isBlank = (letter: string): boolean => {
  return letter.toLowerCase() === letter;
};

export const isDesignatedBlankMachineLetter = (ml: MachineLetter): boolean => {
  return (ml & 0x80) !== 0;
};

export const makeBlank = (ml: MachineLetter): MachineLetter => {
  return ml | 0x80;
};

export const getVW = () =>
  Math.max(document.documentElement.clientWidth || 0, window.innerWidth || 0);

export const isMobile = () => getVW() < parseInt(screenSizeTablet, 10);

export const isTablet = () =>
  getVW() >= parseInt(screenSizeTablet, 10) &&
  getVW() < parseInt(screenSizeLaptop, 10);

export const isDesignatedBlank = (letter: string): boolean => {
  return letter.toLowerCase() === letter && letter.toUpperCase() !== letter;
};

// String.charAt implementation that handles surrogate pairs
// modified from:
// https://developer.mozilla.org/en-US/docs/Web/JavaScript/Reference/Global_Objects/String/charAt#Fixing_charAt()_to_support_non-Basic-Multilingual-Plane_(BMP)_characters
export const fixedCharAt = (
  string: string,
  startIndex: number,
  length: number,
) => {
  const surrogatePairs = /[\uD800-\uDBFF][\uDC00-\uDFFF]/g;
  const end = string.length;
  let currentIndex = startIndex;
  let remainingChars = length;
  let ret = "";

  while (remainingChars > 0) {
    while (surrogatePairs.exec(string) != null) {
      const { lastIndex } = surrogatePairs;

      if (lastIndex - 2 < currentIndex) {
        currentIndex++;
      } else {
        break;
      }
    }

    if (currentIndex >= end || currentIndex < 0) {
      return ret;
    }

    ret += string.charAt(currentIndex);

    if (
      /[\uD800-\uDBFF]/.test(ret) &&
      /[\uDC00-\uDFFF]/.test(string.charAt(currentIndex + 1))
    ) {
      // Go one further, since one of the "characters" is part of a surrogate pair
      ret += string.charAt(++currentIndex);
    }

    currentIndex++;
    remainingChars--;
  }

  return ret;
};

export function typedKeys<T extends object>(obj: T): (keyof T)[] {
  return Object.keys(obj) as (keyof T)[];
}

export default fixedCharAt;
