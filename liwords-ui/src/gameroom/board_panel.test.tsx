import React from "react";
import { Store } from "../store/store";
import { cleanup, fireEvent, render } from "@testing-library/react";
import { BoardPanel } from "./board_panel";
import { ChallengeRule } from "../gen/api/proto/vendored/macondo/macondo_pb";
import { CrosswordGameGridLayout } from "../constants/board_layout";
import { Board } from "../utils/cwgame/board";
import { PlayerInfoSchema } from "../gen/api/proto/ipc/omgwords_pb";
import {
  Alphabet,
  OMGNumsAlphabet,
  runesToMachineWord,
  StandardEnglishAlphabet,
  StandardGermanAlphabet,
  StandardNorwegianAlphabet,
} from "../constants/alphabets";
import { BrowserRouter } from "react-router";
import { waitFor } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";

// every key the board hands to tile placement, as it was handed
const placed = vi.hoisted(() => [] as Array<string>);
vi.mock("../utils/cwgame/tile_placement", async (importOriginal) => {
  const actual =
    await importOriginal<typeof import("../utils/cwgame/tile_placement")>();
  return {
    ...actual,
    handleKeyPress: (...args: Parameters<typeof actual.handleKeyPress>) => {
      placed.push(args[2]);
      return actual.handleKeyPress(...args);
    },
  };
});

vi.mock("@connectrpc/connect-query", () => ({
  useQuery: () => ({ data: undefined }),
}));

function renderBoardPanel(
  boardEditingMode = false,
  alphabet: Alphabet = StandardEnglishAlphabet,
  rack: Array<number> = [0, 1, 5, 9, 14, 19, 20],
  // the app's store, which keeps the tiles placed, or nothing around it
  Wrapper: React.ComponentType<{ children: React.ReactNode }> = React.Fragment,
) {
  const dummyFunction = () => {};

  const board = new Board(CrosswordGameGridLayout);
  const playerInfo = [
    create(PlayerInfoSchema, {
      userId: "cesarid",
      nickname: "cesar",
      fullName: "cesar richards",
    }),
    create(PlayerInfoSchema, {
      userId: "oppid",
      nickname: "opp",
      fullName: "opp mcOppface",
    }),
  ];
  return render(
    <BrowserRouter>
      <Wrapper>
        <BoardPanel
          anonymousViewer={false}
          username="cesar"
          currentRack={rack}
          events={[]}
          gameID={"abcdef"}
          challengeRule={ChallengeRule.DOUBLE}
          board={board}
          sendSocketMsg={() => {}}
          sendGameplayEvent={() => {}}
          gameDone={false}
          playerMeta={playerInfo}
          lexicon="NWL20"
          alphabet={alphabet}
          handleAcceptRematch={dummyFunction}
          handleAcceptAbort={dummyFunction}
          vsBot={false}
          boardEditingMode={boardEditingMode}
        />
      </Wrapper>
    </BrowserRouter>,
  );
}

afterEach(() => {
  cleanup();
  placed.length = 0;
});

// skip because snapshot comparison isn't working anymore. it's failing due
// to the auto-generated CSS classes with antdesign.
it.skip("renders a game board panel", async () => {
  // Simplify by combining the rendering and waiting in one step
  const { container } = renderBoardPanel();

  // Wait for any async effects to complete
  await waitFor(() => {
    // Optional: Add a specific condition that indicates the component is fully rendered
    expect(container.querySelector(".board-container")).toBeInTheDocument();
  });

  // Take a single snapshot after the component is stable
  expect(container).toMatchSnapshot();
});

it("opens the rack editor on Space in board editing mode", () => {
  const { container } = renderBoardPanel(true);
  expect(document.querySelector("input.rack")).toBeNull();
  const panel = container.querySelector(".board-container")!;
  fireEvent.keyDown(panel, { key: " " });
  const input = document.querySelector("input.rack") as HTMLInputElement;
  expect(input).toBeTruthy();
  // No previous turn, so the editor opens empty.
  expect(input.value).toBe("");
});

it("does not open the rack editor on Space outside the editor", () => {
  const { container } = renderBoardPanel();
  fireEvent.keyDown(container.querySelector(".board-container")!, {
    key: " ",
  });
  expect(document.querySelector("input.rack")).toBeNull();
});

it("keeps Space advancing the placement arrow in board editing mode", () => {
  const { container } = renderBoardPanel(true);
  const spaces = () => Array.from(container.querySelectorAll(".board-space"));
  fireEvent.click(spaces()[0]);
  const selectedIndex = () =>
    spaces().findIndex((el) => el.classList.contains("selected"));
  expect(selectedIndex()).toBe(0);
  fireEvent.keyDown(container.querySelector(".board-container")!, {
    key: " ",
  });
  expect(document.querySelector("input.rack")).toBeNull();
  expect(selectedIndex()).toBeGreaterThan(0);
});

// Records each spin the board starts, as [from, to] in degrees.
// Records each spin the board starts, as [from, to] in degrees, and its
// duration in spinDurations; every spin reports the given state.
let spinDurations: Array<number> = [];
const mockSpins = (playState: AnimationPlayState) => {
  const spins: Array<[string, string]> = [];
  const durations: Array<number> = [];
  spinDurations = durations;
  const animate = vi.fn(
    (frames: Array<{ transform: string }>, opts: { duration: number }) => {
      spins.push([frames[0].transform, frames[1].transform]);
      durations.push(opts.duration);
      return { cancel: vi.fn(), playState } as unknown as Animation;
    },
  );
  Element.prototype.animate = animate as unknown as Element["animate"];
  return spins;
};

it("flips the board clockwise each way on the 6 key", () => {
  const spins = mockSpins("finished");
  const { container } = renderBoardPanel();
  const board = () => container.querySelector(".board")!;
  const press6 = () =>
    fireEvent.keyDown(container.querySelector(".board-container")!, {
      key: "6",
    });
  // Starts upright, with no spin on load.
  expect(board().classList.contains("board-flipped")).toBe(false);
  expect(spins).toEqual([]);
  press6();
  expect(board().classList.contains("board-flipped")).toBe(true);
  expect(spins).toEqual([["rotate(0deg)", "rotate(180deg)"]]);
  // The labels stay put and count from the far end.
  const firstLabels = () =>
    [".coord-labels.horiz", ".coord-labels.vert"].map(
      (sel) => container.querySelector(sel)!.firstElementChild!.textContent,
    );
  expect(firstLabels()).toEqual(["O", "15"]);
  press6();
  expect(board().classList.contains("board-flipped")).toBe(false);
  expect(spins[1]).toEqual(["rotate(180deg)", "rotate(360deg)"]);
  expect(firstLabels()).toEqual(["A", "1"]);
});

it("carries a flip that arrives mid-spin on round, clockwise", () => {
  const spins = mockSpins("running");
  let now = 1000;
  vi.spyOn(performance, "now").mockImplementation(() => now);
  const { container } = renderBoardPanel();
  const press6 = () =>
    fireEvent.keyDown(container.querySelector(".board-container")!, {
      key: "6",
    });
  press6();
  // Halfway through the time of the turn down, ease-out has done about
  // 68% of it (Chrome agrees: 0.6846), when the second flip arrives.
  now += 125;
  press6();
  vi.restoreAllMocks();
  const [from, to] = spins[1].map((t) => parseFloat(t.slice(7)));
  expect(from).toBeCloseTo(180 * 0.6846, 0);
  expect(to).toBeCloseTo(360);
  // Lands a full 0.25s after the second flip, however far it goes.
  expect(spinDurations).toEqual([250, 250]);
});

it("lets a flip with only a little way to go land quickly", () => {
  const spins = mockSpins("running");
  let now = 1000;
  vi.spyOn(performance, "now").mockImplementation(() => now);
  const { container } = renderBoardPanel();
  const press6 = () =>
    fireEvent.keyDown(container.querySelector(".board-container")!, {
      key: "6",
    });
  press6();
  // Turned back just after starting down, the board swings round toward
  // 360; still short of 180 on the way, a third flip has only a little
  // way to go to upside down.
  now += 10;
  press6();
  now += 60;
  press6();
  vi.restoreAllMocks();
  const [from, to] = spins[2].map((t) => parseFloat(t.slice(7)));
  expect(from).toBeLessThan(180);
  expect(to).toBeCloseTo(180);
  expect(spinDurations[2]).toBeCloseTo((250 * (to - from)) / 180);
  expect(spinDurations[2]).toBeLessThan(250);
});

it("flips the board on a double tap on the coordinate labels", () => {
  const spins = mockSpins("finished");
  const { container } = renderBoardPanel();
  const board = () => container.querySelector(".board")!;
  const label = container.querySelector(".coord-labels.horiz .coord-label")!;
  const tap = () => {
    fireEvent.pointerDown(label, { button: 0, clientX: 5, clientY: 5 });
    fireEvent.pointerUp(label, { button: 0, clientX: 5, clientY: 5 });
  };
  tap();
  expect(board().classList.contains("board-flipped")).toBe(false);
  tap();
  expect(board().classList.contains("board-flipped")).toBe(true);
  expect(spins).toEqual([["rotate(0deg)", "rotate(180deg)"]]);
});

// A board with its arrow on the first square, ready to be typed on.
const typeable = (
  alphabet: Alphabet,
  rack: string,
  Wrapper?: React.ComponentType<{ children: React.ReactNode }>,
) => {
  const rendered = renderBoardPanel(
    true,
    alphabet,
    runesToMachineWord(rack, alphabet),
    Wrapper,
  );
  fireEvent.click(rendered.container.querySelectorAll(".board-space")[0]);
  return rendered;
};

it("types a tile made with Alt/Opt as itself, where the game has it", () => {
  const { container } = typeable(StandardNorwegianAlphabet, "ÅEIOURS");
  fireEvent.keyDown(container.querySelector(".board-container")!, {
    key: "å",
    altKey: true,
  });
  expect(placed).toEqual(["å"]);
});

it("still ignores Alt/Opt keys that make no tile of the game", () => {
  const { container } = typeable(StandardEnglishAlphabet, "AEIOURS");
  const panel = container.querySelector(".board-container")!;
  fireEvent.keyDown(panel, { key: "å", altKey: true });
  fireEvent.keyDown(panel, { key: "a", altKey: true });
  fireEvent.keyDown(panel, { key: "3", altKey: true });
  expect(placed).toEqual([]);
});

it("types a character an input method made, from the typing field", () => {
  const { container } = typeable(StandardGermanAlphabet, "ÜEIOARS");
  const panel = container.querySelector(".board-container")!;
  // a dead key on the board moves its keys to the typing field
  fireEvent.keyDown(panel, { key: "Dead", altKey: true });
  const field = container.querySelector<HTMLInputElement>(
    ".board-typing-field",
  )!;
  expect(document.activeElement).toBe(field);
  // the next key makes the ü there, as an input method's composition
  fireEvent.keyDown(field, { key: "u", isComposing: true });
  expect(placed).toEqual([]);
  field.value = "ü";
  fireEvent.compositionEnd(field, { data: "ü" });
  fireEvent.input(field);
  expect(placed).toEqual(["ü"]);
  expect(field.value).toBe("");
});

it("does not type a plain key twice through the typing field", () => {
  const { container } = typeable(StandardEnglishAlphabet, "AEIOURS");
  const panel = container.querySelector(".board-container")!;
  fireEvent.keyDown(panel, { key: "a" });
  const field = container.querySelector<HTMLInputElement>(
    ".board-typing-field",
  )!;
  fireEvent.keyDown(field, { key: "e" });
  // the e the key leaves in the field is not typed again
  field.value = "e";
  fireEvent.input(field);
  expect(placed).toEqual(["a", "e"]);
});

it("never focuses the typing field from a tap or a click", () => {
  const { container } = typeable(StandardEnglishAlphabet, "AEIOURS");
  fireEvent.click(container.querySelectorAll(".board-space")[20]);
  expect(document.activeElement).not.toBe(
    container.querySelector(".board-typing-field"),
  );
});

it("types a composed letter under Caps Lock as a tile, not a blank", () => {
  const { container } = typeable(StandardGermanAlphabet, "ÜEIOARS");
  const panel = container.querySelector(".board-container")!;
  fireEvent.keyDown(panel, { key: "Dead", altKey: true });
  const field = container.querySelector<HTMLInputElement>(
    ".board-typing-field",
  )!;
  // Caps Lock makes the composed letter capital; no Shift was held
  fireEvent.keyDown(field, { key: "U", isComposing: true });
  field.value = "Ü";
  fireEvent.compositionEnd(field, { data: "Ü" });
  expect(placed).toEqual(["ü"]);
});

it("leaves the board's typing field named for a screen reader", () => {
  const { container } = typeable(StandardEnglishAlphabet, "AEIOURS");
  const field = container.querySelector(".board-typing-field")!;
  expect(field.getAttribute("aria-hidden")).toBeNull();
  expect(field.getAttribute("aria-label")).toBe("Board");
});

it("types OMGNums' digits as tiles, never as shortcuts", () => {
  const press = (container: HTMLElement, keys: Array<string>) =>
    keys.forEach((key) =>
      fireEvent.keyDown(container.querySelector(".board-container")!, { key }),
    );
  const onBoard = (container: HTMLElement) =>
    Array.from(container.querySelectorAll(".tiles .tile .rune")).map(
      (el) => el.textContent,
    );
  // in a word game, 6 flips the board
  mockSpins("finished");
  const english = typeable(StandardEnglishAlphabet, "AEIOURS").container;
  press(english, ["6"]);
  expect(english.querySelector(".board-flipped")).not.toBeNull();
  cleanup();

  const { container } = typeable(OMGNumsAlphabet, "246[13]±=[×÷]3", Store);
  // Shift is held for the 13's digits, as some keyboards need
  press(container, ["2", "*", "[", "Shift", "1", "Shift", "3"]);
  press(container, ["=", "6", "+", "4", "3"]);
  expect(onBoard(container)).toEqual(["2", "×", "13", "=", "6", "+", "4", "3"]);
  expect(container.querySelector(".board-flipped")).toBeNull();
  // the choice tiles say what they are
  expect(
    Array.from(container.querySelectorAll(".tiles .choice-mark")).map(
      (el) => el.textContent,
    ),
  ).toEqual(["×÷", "±"]);
});
