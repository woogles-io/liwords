import { cleanup, fireEvent, render } from "@testing-library/react";
import { DndProvider } from "react-dnd";
import { TouchBackend } from "react-dnd-touch-backend";
import { Rack } from "./rack";
import { StandardEnglishAlphabet } from "../constants/alphabets";

afterEach(cleanup);

// A, a blank showing E, B
const renderRack = (onBlankStep?: (idx: number, delta: number) => void) =>
  render(
    <DndProvider backend={TouchBackend}>
      <Rack
        tileColorId={0}
        letters={[1, 0x80 | 5, 2]}
        grabbable
        alphabet={StandardEnglishAlphabet}
        onBlankStep={onBlankStep}
      />
    </DndProvider>,
  );

const tileAt = (container: HTMLElement, n: number) =>
  container.querySelector(`[data-rack-slot="${n}"] .tile`)!;

it("steps a blank's letter on a click and back on a right-click", () => {
  const onBlankStep = vi.fn();
  const { container } = renderRack(onBlankStep);
  fireEvent.click(tileAt(container, 1));
  expect(onBlankStep).toHaveBeenLastCalledWith(1, 1);
  const menu = fireEvent.contextMenu(tileAt(container, 1));
  // the page's menu does not open
  expect(menu).toBe(false);
  expect(onBlankStep).toHaveBeenLastCalledWith(1, -1);
  // other tiles are not blanks
  fireEvent.click(tileAt(container, 0));
  expect(onBlankStep).toHaveBeenCalledTimes(2);
});

it("leaves the blank alone while it may not be stepped", () => {
  const { container } = renderRack(undefined);
  expect(fireEvent.contextMenu(tileAt(container, 1))).toBe(true);
});
