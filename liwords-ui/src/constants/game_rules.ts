import { Alphabet, isOMGNums } from "./alphabets";

// The rules that differ between the games played here, as the server's
// xwordgame.Rules has them. A game's tiles say which it is.
export type TileRules = {
  rackSize: number;
  // what playing a full rack of tiles earns
  bingoBonus: number;
  // the fewest tiles in the bag that allow an exchange (Spanish has its own,
  // by lexicon)
  exchangeLimit: number;
};

const CrosswordGameRules: TileRules = {
  rackSize: 7,
  bingoBonus: 50,
  exchangeLimit: 7,
};

const OMGNumsRules: TileRules = {
  rackSize: 8,
  bingoBonus: 40,
  exchangeLimit: 5,
};

export const tileRules = (alphabet: Alphabet): TileRules =>
  isOMGNums(alphabet) ? OMGNumsRules : CrosswordGameRules;
