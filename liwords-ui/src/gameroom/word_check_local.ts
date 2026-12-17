import { Alphabet, machineWordToRunes } from "../constants/alphabets";
import { MachineWord } from "../utils/cwgame/common";
import { getLeaveKey, getLexiconKey, getWolges } from "../wasm/loader";
import { wasmRulesFor } from "../wasm/rules";

// A word checked by the page itself, as the server would read and answer it.
export type LocalAnswer = { word: string; valid: boolean };

// The page's own word check for a game: the lexicon the analyzer loads,
// answering without the round trip to the server. The server still answers
// every word, and its answer is the one that stands (word_check.tsx).
export type LocalWordCheck = {
  // starts loading the game's lexicon, so the first word is answered at once
  warm: () => void;
  // the answer, or null for a word the page leaves to the server: one it
  // cannot read, of a single tile, or longer than the board
  check: (word: string) => Promise<LocalAnswer | null>;
};

// tilesByLabel reads word as tiles of alphabet by their labels, as the server
// does (tilesByLabel in pkg/gameplay/word_check.go): each tile's own label
// ("[CH]"), or the one it takes on a blank, its own in lowercase ("[ch]"),
// read as the tile itself; the longest label that fits first. Nothing else is
// read, and case is never changed.
export const tilesByLabel = (
  word: string,
  alphabet: Alphabet,
): MachineWord | null => {
  const labels = new Map<string, number>();
  let longest = 0;
  alphabet.letters.forEach(({ rune }, ml) => {
    if (ml !== 0) {
      labels.set(rune, ml);
      longest = Math.max(longest, Array.from(rune).length);
    }
  });
  alphabet.letters.forEach(({ rune }, ml) => {
    const onBlank = rune.toLowerCase();
    if (ml !== 0 && !labels.has(onBlank)) {
      labels.set(onBlank, ml);
    }
  });
  const runes = Array.from(word);
  const mw: MachineWord = [];
  for (let i = 0; i < runes.length; ) {
    let read = false;
    for (let j = Math.min(runes.length, i + longest); j > i; j--) {
      const ml = labels.get(runes.slice(i, j).join(""));
      if (ml !== undefined) {
        mw.push(ml);
        i = j;
        read = true;
        break;
      }
    }
    if (!read) return null;
  }
  return mw.length > 0 ? mw : null;
};

// The word is played through the centre of an empty board, its tiles the
// rack, and the wasm says whether the one word it makes is valid: in the
// lexicon, or for WordSmog an anagram of a word in it.
export const localWordChecker = (
  lexicon: string,
  variant: string | undefined,
  alphabet: Alphabet,
  dim: number,
): LocalWordCheck => {
  const { loadableKey, rules } = wasmRulesFor(lexicon, variant);
  const centre = Math.floor((dim - 1) / 2);
  return {
    warm: () => {
      getWolges(loadableKey).catch((e) => console.error("word check", e));
    },
    check: async (word: string) => {
      const mw = tilesByLabel(word.trim(), alphabet);
      if (!mw || mw.length < 2 || mw.length > dim) return null;
      const wolges = await getWolges(loadableKey);
      const scored = JSON.parse(
        await wolges.play_score(
          JSON.stringify({
            rack: mw,
            board: Array.from({ length: dim }, () => Array(dim).fill(0)),
            lexicon: getLexiconKey(loadableKey),
            leave: getLeaveKey(loadableKey),
            rules,
            plays: [
              {
                action: "play",
                down: false,
                lane: centre,
                idx: Math.max(0, centre - mw.length + 1),
                word: mw,
                score: 0,
              },
            ],
          }),
        ),
      )[0];
      if (scored?.result !== "scored") return null;
      return {
        word: machineWordToRunes(mw, alphabet),
        valid: scored.valid === true,
      };
    },
  };
};
