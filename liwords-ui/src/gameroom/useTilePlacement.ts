import { useCallback } from "react";
import {
  MachineLetter,
  EphemeralTile,
  EmptyBoardSpaceMachineLetter,
  EmptyRackSpaceMachineLetter,
} from "../utils/cwgame/common";
import { Board } from "../utils/cwgame/board";
import { Alphabet } from "../constants/alphabets";
import { placedAsRackTiles, recalledRack } from "./board_panel_utils";

type UseTilePlacementParams = {
  alphabet: Alphabet;
  arrowProperties: {
    row: number;
    col: number;
    horizontal: boolean;
    show: boolean;
  };
  setArrowProperties: (props: {
    row: number;
    col: number;
    horizontal: boolean;
    show: boolean;
  }) => void;
  placedTiles: Set<EphemeralTile>;
  setPlacedTiles: (tiles: Set<EphemeralTile>) => void;
  setPlacedTilesTempScore: (score: number | undefined) => void;
  displayedRack: Array<MachineLetter>;
  setDisplayedRack: (rack: Array<MachineLetter>) => void;
  board: Board;
  currentRack: Array<MachineLetter>;
  setPendingExchangeTiles?: (tiles: Array<MachineLetter> | null) => void;
  // The tiles last sent as a play. While the very same tiles are still on
  // the board, the play was refused (under VOID, a word not in the lexicon),
  // and Recall puts the rack back in its own order rather than keep the
  // order the tiles had on the board.
  submittedTiles?: { current: Set<EphemeralTile> | null };
  // New tiles apart: Recall keeps what is left on the rack as arranged and
  // brings the tiles back after it. Off, Recall puts the rack in its own
  // order.
  keepOrder?: boolean;
};

export function useTilePlacement(params: UseTilePlacementParams) {
  const {
    alphabet,
    arrowProperties,
    setArrowProperties,
    placedTiles,
    setPlacedTiles,
    setPlacedTilesTempScore,
    displayedRack,
    setDisplayedRack,
    board,
    currentRack,
    setPendingExchangeTiles,
    submittedTiles,
    keepOrder,
  } = params;

  // Recall all tiles to rack
  const recallTiles = useCallback(() => {
    if (arrowProperties.show) {
      let { row, col } = arrowProperties;
      const { horizontal } = arrowProperties;
      const matchesLocation = ({
        row: tentativeRow,
        col: tentativeCol,
      }: {
        row: number;
        col: number;
      }) => row === tentativeRow && col === tentativeCol;
      if (
        horizontal &&
        row >= 0 &&
        row < board.dim &&
        col > 0 &&
        col <= board.dim
      ) {
        const placedTilesArray = Array.from(placedTiles);
        let best = col;
        while (col > 0) {
          --col;
          if (
            board.letters[row * board.dim + col] !==
            EmptyBoardSpaceMachineLetter
          ) {
            // continue
          } else if (placedTilesArray.some(matchesLocation)) {
            best = col;
          } else {
            break;
          }
        }
        if (best !== arrowProperties.col) {
          setArrowProperties({ ...arrowProperties, col: best });
        }
      } else if (
        !horizontal &&
        col >= 0 &&
        col < board.dim &&
        row > 0 &&
        row <= board.dim
      ) {
        const placedTilesArray = Array.from(placedTiles);
        let best = row;
        while (row > 0) {
          --row;
          if (
            board.letters[row * board.dim + col] !==
            EmptyBoardSpaceMachineLetter
          ) {
            // continue
          } else if (placedTilesArray.some(matchesLocation)) {
            best = row;
          } else {
            break;
          }
        }
        if (best !== arrowProperties.row) {
          setArrowProperties({ ...arrowProperties, row: best });
        }
      }
    }

    setPlacedTilesTempScore(0);
    setPlacedTiles(new Set<EphemeralTile>());
    const refused = submittedTiles?.current === placedTiles;
    setDisplayedRack(
      recalledRack(
        displayedRack,
        placedAsRackTiles(placedTiles, alphabet),
        currentRack,
        !!keepOrder && !refused,
      ),
    );
    // Clear pending exchange tiles if present
    if (setPendingExchangeTiles) {
      setPendingExchangeTiles(null);
    }
  }, [
    alphabet,
    arrowProperties,
    placedTiles,
    board.dim,
    board.letters,
    currentRack,
    displayedRack,
    setPlacedTilesTempScore,
    setPlacedTiles,
    setDisplayedRack,
    setArrowProperties,
    setPendingExchangeTiles,
    submittedTiles,
    keepOrder,
  ]);

  // Shuffle the rack
  const shuffleTiles = useCallback(() => {
    // This assumes a shuffleLetters util is available in scope
    // You may need to import it if not already
    // setDisplayedRack(shuffleLetters(displayedRack));
    // For now, just randomize
    const alistWithGaps = [...displayedRack];
    const alist = alistWithGaps.filter(
      (x) => x !== EmptyRackSpaceMachineLetter,
    );
    const n = alist.length;

    let somethingChanged = false;
    for (let i = n - 1; i > 0; i--) {
      const j = Math.floor(Math.random() * (i + 1));
      if (alist[i] !== alist[j]) {
        somethingChanged = true;
        const tmp = alist[i];
        alist[i] = alist[j];
        alist[j] = tmp;
      }
    }

    if (!somethingChanged) {
      const j = Math.floor(Math.random() * n);
      const x = [];
      for (let i = 0; i < n; ++i) {
        if (alist[i] !== alist[j]) {
          x.push(i);
        }
      }

      if (x.length > 0) {
        const i = x[Math.floor(Math.random() * x.length)];
        const tmp = alist[i];
        alist[i] = alist[j];
        alist[j] = tmp;
      }
    }

    let r = 0;
    setDisplayedRack(
      alistWithGaps.map((x) =>
        x === EmptyRackSpaceMachineLetter ? x : alist[r++],
      ),
    );
  }, [displayedRack, setDisplayedRack]);

  // Replace the rack order wholesale, e.g. after a drag within the rack.
  const rearrangeRack = useCallback(
    (newRack: Array<MachineLetter>) => {
      setDisplayedRack(newRack);
    },
    [setDisplayedRack],
  );

  return {
    recallTiles,
    shuffleTiles,
    rearrangeRack,
  };
}
