import { StandardEnglishAlphabet } from "../constants/alphabets";
import { renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { useTilePlacement } from "./useTilePlacement";
import {
  EmptyRackSpaceMachineLetter,
  EphemeralTile,
  MachineLetter,
} from "../utils/cwgame/common";
import { Board } from "../utils/cwgame/board";

describe("useTilePlacement recall", () => {
  const gap = EmptyRackSpaceMachineLetter;
  // R A T E I S N, as the server has the rack: A E I N R S T
  const [A, E, I, N, R, S, T] = [1, 5, 9, 14, 18, 19, 20];
  const server = [A, E, I, N, R, S, T];
  const at = (letter: number, row: number, col: number) => ({
    row,
    col,
    letter,
  });

  // TRAINS placed across row 7, E left on the rack.
  const placed = new Set<EphemeralTile>([
    at(T, 7, 5),
    at(R, 7, 6),
    at(A, 7, 7),
    at(I, 7, 8),
    at(N, 7, 9),
    at(S, 7, 10),
  ]);
  const shown = [gap, gap, gap, E, gap, gap, gap];

  const recall = (submitted: Set<EphemeralTile> | null, keepOrder = true) => {
    const setDisplayedRack = vi.fn<(rack: Array<MachineLetter>) => void>();
    const { result } = renderHook(() =>
      useTilePlacement({
        alphabet: StandardEnglishAlphabet,
        arrowProperties: { row: 0, col: 0, horizontal: true, show: false },
        setArrowProperties: () => {},
        placedTiles: placed,
        setPlacedTiles: () => {},
        setPlacedTilesTempScore: () => {},
        displayedRack: shown,
        setDisplayedRack,
        board: new Board(),
        currentRack: server,
        submittedTiles: { current: submitted },
        keepOrder,
      }),
    );
    result.current.recallTiles();
    return setDisplayedRack.mock.calls[0][0];
  };

  it("brings the tiles back in the order they read when never sent", () => {
    expect(recall(null)).toEqual([E, T, R, A, I, N, S]);
  });

  it("puts the rack in its own order when the very tiles sent were refused", () => {
    expect(recall(placed)).toEqual(server);
  });

  it("keeps the order they read once the tiles on the board have changed", () => {
    expect(recall(new Set(placed))).toEqual([E, T, R, A, I, N, S]);
  });

  it("puts the rack in its own order with New tiles apart off", () => {
    expect(recall(null, false)).toEqual(server);
  });
});
