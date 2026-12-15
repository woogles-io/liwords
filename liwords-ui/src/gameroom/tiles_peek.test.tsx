import { cleanup, fireEvent, render } from "@testing-library/react";
import { DndProvider } from "react-dnd";
import { TouchBackend } from "react-dnd-touch-backend";
import { afterEach, expect, it } from "vitest";
import { StandardEnglishAlphabet } from "../constants/alphabets";
import { EmptyBoardSpaceMachineLetter } from "../utils/cwgame/common";
import Tiles from "./tiles";

afterEach(cleanup);

// A 3x3 board with one played tile in the middle, on a double word square.
const renderTiles = () => {
  const layout = Array(9).fill(EmptyBoardSpaceMachineLetter);
  layout[4] = 1;
  return render(
    <DndProvider backend={TouchBackend}>
      <Tiles
        tileColorId={0}
        gridDim={3}
        gridLayout={["   ", " - ", "   "]}
        tilesLayout={layout}
        alphabet={StandardEnglishAlphabet}
        lastPlayedTiles={{}}
        playerOfTileAt={{}}
        onClick={() => {}}
        placementArrow={{ row: 0, col: 0, horizontal: true, show: false }}
        tentativeTiles={new Set()}
        tentativeTileScore={undefined}
      />
    </DndProvider>,
  );
};

it("marks the premium squares while a played tile is held down", () => {
  const { container } = renderTiles();
  const tiles = container.querySelector(".tiles")!;
  expect(tiles.className).not.toMatch(/\bpeeking\b/);
  const tile = container.querySelector(".tile")!;
  expect(tile.className).toMatch(/\bon-2WS\b/);
  fireEvent.pointerDown(tile);
  expect(tiles.className).toMatch(/\bpeeking\b/);
  fireEvent.pointerUp(window);
  expect(tiles.className).not.toMatch(/\bpeeking\b/);
});

it("stops marking when the press is canceled or the window loses focus", () => {
  const { container } = renderTiles();
  const tiles = container.querySelector(".tiles")!;
  fireEvent.pointerDown(container.querySelector(".tile")!);
  fireEvent.pointerCancel(window);
  expect(tiles.className).not.toMatch(/\bpeeking\b/);
  fireEvent.pointerDown(container.querySelector(".tile")!);
  fireEvent.blur(window);
  expect(tiles.className).not.toMatch(/\bpeeking\b/);
});

it("opens no menu on a long press of a played tile", () => {
  const { container } = renderTiles();
  const allowed = fireEvent.contextMenu(container.querySelector(".tile")!);
  expect(allowed).toBe(false);
});
