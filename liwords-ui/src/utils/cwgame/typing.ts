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
// shortcut's, as it always was, not a tile's.
export const isAltTileKey = (key: string, alphabet: Alphabet) =>
  !/^[a-z]$/i.test(key) && isTileKey(key, alphabet);
