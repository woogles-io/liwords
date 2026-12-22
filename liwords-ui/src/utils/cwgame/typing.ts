import { Alphabet, isOMGNums } from "../../constants/alphabets";
import { Blank } from "./common";

// OMGNums' operators by the keys that type them.
const equationKeys: { [key: string]: string } = {
  "+": "+",
  "-": "−",
  "−": "−",
  "*": "×",
  x: "×",
  X: "×",
  "×": "×",
  "/": "÷",
  "÷": "÷",
  "=": "=",
};

// The tile a key names in an OMGNums game: a digit or an operator, or "[",
// after which two digits name a tile of 10 to 20. Null for any other key.
export const equationKey = (key: string): string | null => {
  if (/^[0-9[]$/.test(key)) return key;
  return Object.prototype.hasOwnProperty.call(equationKeys, key)
    ? equationKeys[key]
    : null;
};

const modifierKeys = new Set(["Shift", "Alt", "AltGraph", "CapsLock"]);

// Reads an OMGNums tile of 10 to 20 typed as "[" and two digits. typed is what
// has been typed of one so far, null for nothing. Returns the new typed, and
// the key to act on: the whole tile's name after the second digit, the key
// itself if it isn't part of one, or null if there's nothing to act on yet.
// Some keyboards need Shift for each digit, so a modifier key changes nothing.
export const typeNumberTile = (
  typed: string | null,
  key: string,
): { typed: string | null; key: string | null } => {
  if (modifierKeys.has(key)) return { typed, key: null };
  if (key === "[") return { typed: "", key: null };
  if (typed !== null && /^[0-9]$/.test(key)) {
    return typed === ""
      ? { typed: key, key: null }
      : { typed: null, key: `[${typed}${key}]` };
  }
  return { typed: null, key };
};

// Whether a character typed is one of the alphabet's tiles, in either case:
// in a Norwegian game "å" and "Å" are, in an English game neither is. The
// blank's "?" is not (it is typed for what it is elsewhere), nor is any key
// name ("Dead", "Enter") or digit.
export const isTileKey = (key: string, alphabet: Alphabet) => {
  if (!key || key === Blank) return false;
  if (isOMGNums(alphabet)) return equationKey(key) !== null;
  const upper = key.toUpperCase();
  return alphabet.letterMap[upper] !== undefined && upper !== Blank;
};

// Whether a key pressed with Alt/Opt made a tile of its own: a letter beyond
// a-z that is one of the alphabet's tiles (Opt+a's "å", AltGr+a's "ą"). Where
// Alt makes no character (Windows, Linux), Alt+a is still "a": that stays a
// shortcut's, as it always was, not a tile's. So do the digits and operators
// of an OMGNums game that have keys of their own: Alt+2 is the browser's.
export const isAltTileKey = (key: string, alphabet: Alphabet) =>
  !/^[a-z0-9+\-*/=]$/i.test(key) && isTileKey(key, alphabet);
