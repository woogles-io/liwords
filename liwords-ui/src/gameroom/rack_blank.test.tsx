import { act, cleanup, fireEvent, render } from "@testing-library/react";
import { DndProvider } from "react-dnd";
import { TouchBackend } from "react-dnd-touch-backend";
import { BUBBLE_MS, Rack } from "./rack";
import { HOLD_MS, REPEAT_MS } from "./blank_stepper";
import { StandardEnglishAlphabet } from "../constants/alphabets";

beforeEach(() => {
  vi.useFakeTimers();
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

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

const slot = (container: HTMLElement, n: number) =>
  container.querySelector(`[data-rack-slot="${n}"]`)!;

// a finger (or a button) going down on an element and coming up anywhere
const down = (el: Element | Window, pointerId = 1, button = 0) =>
  fireEvent.pointerDown(el, { pointerId, button, clientX: 10, clientY: 10 });
const up = (pointerId = 1) =>
  fireEvent.pointerUp(window, { pointerId, clientX: 10, clientY: 10 });
const wait = (ms: number) => act(() => vi.advanceTimersByTime(ms));

it("steps a blank's letter on a tap and back on a right-click", () => {
  const onBlankStep = vi.fn();
  const { container } = renderRack(onBlankStep);
  down(slot(container, 1));
  up();
  expect(onBlankStep).toHaveBeenCalledTimes(1);
  expect(onBlankStep).toHaveBeenLastCalledWith(1, 1);
  down(slot(container, 1), 1, 2);
  up();
  expect(onBlankStep).toHaveBeenLastCalledWith(1, -1);
  // the page's menu does not open
  expect(
    fireEvent.contextMenu(slot(container, 1).querySelector(".tile")!),
  ).toBe(false);
  expect(onBlankStep).toHaveBeenCalledTimes(2);
});

it("steps back once on a tap with two fingers", () => {
  const onBlankStep = vi.fn();
  const { container } = renderRack(onBlankStep);
  down(slot(container, 1), 1);
  down(window, 2);
  up(1);
  up(2);
  expect(onBlankStep).toHaveBeenCalledTimes(1);
  expect(onBlankStep).toHaveBeenLastCalledWith(1, -1);
});

it("keeps stepping while held, on with one finger, back with two", () => {
  const onBlankStep = vi.fn();
  const { container } = renderRack(onBlankStep);
  down(slot(container, 1), 1);
  wait(HOLD_MS - 1);
  expect(onBlankStep).not.toHaveBeenCalled();
  wait(1);
  expect(onBlankStep).toHaveBeenCalledTimes(1);
  wait(REPEAT_MS);
  expect(onBlankStep).toHaveBeenCalledTimes(2);
  expect(onBlankStep).toHaveBeenLastCalledWith(1, 1);
  // a second finger turns it round
  down(window, 2);
  wait(REPEAT_MS);
  expect(onBlankStep).toHaveBeenLastCalledWith(1, -1);
  // letting go stops it, and steps no more
  up(2);
  up(1);
  wait(REPEAT_MS * 3);
  expect(onBlankStep).toHaveBeenCalledTimes(3);
});

it("steps nothing on a press that moves, as a drag", () => {
  const onBlankStep = vi.fn();
  const { container } = renderRack(onBlankStep);
  down(slot(container, 1));
  fireEvent.pointerMove(window, { pointerId: 1, clientX: 30, clientY: 10 });
  wait(HOLD_MS * 2);
  up();
  expect(onBlankStep).not.toHaveBeenCalled();
});

it("leaves other tiles, and a blank that may not be stepped, alone", () => {
  const onBlankStep = vi.fn();
  const { container } = renderRack(onBlankStep);
  down(slot(container, 0));
  up();
  expect(onBlankStep).not.toHaveBeenCalled();
  cleanup();
  const { container: still } = renderRack(undefined);
  expect(fireEvent.contextMenu(slot(still, 1).querySelector(".tile")!)).toBe(
    true,
  );
});

it("shows the blank's letter above it while stepped, then not", () => {
  const { container } = renderRack(() => {});
  expect(container.querySelector(".blank-bubble")).toBeNull();
  down(slot(container, 1));
  up();
  expect(
    slot(container, 1).querySelector(".blank-bubble .tile"),
  ).not.toBeNull();
  wait(BUBBLE_MS);
  expect(container.querySelector(".blank-bubble")).toBeNull();
});
