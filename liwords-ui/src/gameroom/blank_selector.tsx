import React from "react";
import Tile from "./tile";
import { Alphabet, blankLetters, choicesOf } from "../constants/alphabets";
import { BlankMachineLetter, MachineLetter } from "../utils/cwgame/common";

type Props = {
  tileColorId: number;
  handleSelection: (letter: MachineLetter) => void;
  alphabet: Alphabet;
  // the tile to choose for: the blank, or a choice tile (OMGNums' ±)
  tile?: MachineLetter;
};

export const BlankSelector = (props: Props) => {
  const { alphabet, tile = BlankMachineLetter } = props;
  const letters =
    tile === BlankMachineLetter
      ? blankLetters(alphabet)
      : choicesOf(tile, alphabet);
  return (
    <div className="blank-selector">
      {letters.map((ml) => (
        <Tile
          lastPlayed={false}
          playerOfTile={props.tileColorId}
          alphabet={alphabet}
          letter={ml}
          value={0}
          grabbable={false}
          key={`blank_${alphabet.letters[ml].rune}`}
          onClick={() => {
            props.handleSelection(ml);
          }}
        />
      ))}
    </div>
  );
};
