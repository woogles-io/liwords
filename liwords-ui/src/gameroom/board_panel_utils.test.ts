import {
  FullResetInputs,
  carryBlankLabels,
  checkedRack,
  keptThenDrawn,
  needsFullReset,
  recalledRack,
} from "./board_panel_utils";
import {
  EmptyRackSpaceMachineLetter,
  EphemeralTile,
  MachineLetter,
} from "../utils/cwgame/common";

const dim = 15;

const emptyBoard = () => new Array<MachineLetter>(dim * dim).fill(0);

// Place a word on a copy of the given board, going across.
const withWord = (
  letters: Array<MachineLetter>,
  row: number,
  col: number,
  word: string,
) => {
  const newLetters = [...letters];
  for (let i = 0; i < word.length; ++i) {
    newLetters[row * dim + col + i] = word.charCodeAt(i) - 64;
  }
  return newLetters;
};

// CAT tentatively placed at the star, ESIN still on the rack.
const placedCat = () =>
  new Set<EphemeralTile>([
    { row: 7, col: 7, letter: 3 },
    { row: 7, col: 8, letter: 1 },
    { row: 7, col: 9, letter: 20 },
  ]);

const inputs = (overrides: Partial<FullResetInputs> = {}): FullResetInputs => ({
  lastLetters: emptyBoard(),
  letters: emptyBoard(),
  dim,
  currentRack: [3, 1, 20, 5, 19, 9, 14],
  displayedRack: [5, 19, 9, 14],
  placedTiles: placedCat(),
  arrowProperties: { row: 0, col: 0, show: false },
  isMyTurn: true,
  isExamining: false,
  puzzleMode: false,
  boardEditingMode: false,
  numEventsChanged: false,
  justCommitted: false,
  ...overrides,
});

it("resets on first load", () => {
  expect(needsFullReset(inputs({ lastLetters: undefined }))).toBe(true);
});

it("resets when the tiles do not add up to the rack", () => {
  expect(needsFullReset(inputs({ currentRack: [1, 2, 3, 4, 5, 6, 7] }))).toBe(
    true,
  );
});

it("keeps a blank showing a letter as the blank it is", () => {
  // the rack holds a blank; on the rack it shows E (0x80 | 5)
  expect(
    needsFullReset(
      inputs({
        currentRack: [3, 1, 20, 5, 19, 9, 0],
        displayedRack: [5, 19, 9, 0x85],
      }),
    ),
  ).toBe(false);
});

it("resets while examining", () => {
  expect(needsFullReset(inputs({ isExamining: true }))).toBe(true);
});

// A GameHistoryRefresher for a clock change adds no events and leaves the
// board alone, so a premove placed while off turn must survive it.
it("keeps placed tiles when clock time is added off turn", () => {
  expect(needsFullReset(inputs({ isMyTurn: false }))).toBe(false);
});

// Our play and the challenge that took it off can arrive in the same packet,
// leaving the board and the rack exactly as they were before we played.
it("resets when our play is challenged off without the board ever changing", () => {
  expect(
    needsFullReset(
      inputs({ isMyTurn: false, numEventsChanged: true, justCommitted: true }),
    ),
  ).toBe(true);
});

it("resets when we are off turn because the game gained events", () => {
  expect(
    needsFullReset(inputs({ isMyTurn: false, numEventsChanged: true })),
  ).toBe(true);
});

// Same packet again, this time also carrying the opponent's reply, so we are
// back on turn with our committed tiles still sitting there.
it("resets when the game moves on from a move we committed", () => {
  expect(
    needsFullReset(inputs({ numEventsChanged: true, justCommitted: true })),
  ).toBe(true);
});

// The premove backup exists precisely to survive this, so leave it be.
it("keeps a premove when a play elsewhere is challenged off", () => {
  expect(
    needsFullReset(
      inputs({
        lastLetters: withWord(emptyBoard(), 0, 0, "QIS"),
        numEventsChanged: true,
      }),
    ),
  ).toBe(false);
});

it("keeps a premove the opponent's play does not touch", () => {
  expect(
    needsFullReset(
      inputs({
        letters: withWord(emptyBoard(), 0, 0, "QIS"),
        numEventsChanged: true,
      }),
    ),
  ).toBe(false);
});

it("resets a premove the opponent's play hooks onto", () => {
  expect(
    needsFullReset(
      inputs({
        letters: withWord(emptyBoard(), 6, 7, "QIS"),
        numEventsChanged: true,
      }),
    ),
  ).toBe(true);
});

it("resets when the opponent plays where the placement arrow is", () => {
  expect(
    needsFullReset(
      inputs({
        currentRack: [5, 19, 9, 14],
        placedTiles: new Set<EphemeralTile>(),
        arrowProperties: { row: 7, col: 7, show: true },
        letters: withWord(emptyBoard(), 7, 7, "QIS"),
        numEventsChanged: true,
      }),
    ),
  ).toBe(true);
});

// The premove backed up when the opponent's phony displaced it (the hooking
// case above) is reinstated by the caller once the board and the rack are back
// at their backed up values. That only happens while we say no reset is
// needed, so the rest of the sequence has to keep saying no: clock changes
// either way, then challenging the phony off.
describe("reinstating a premove the opponent's phony displaced", () => {
  const displaced = () =>
    inputs({
      lastLetters: withWord(emptyBoard(), 6, 7, "QIS"),
      letters: withWord(emptyBoard(), 6, 7, "QIS"),
      placedTiles: new Set<EphemeralTile>(),
      displayedRack: [3, 1, 20, 5, 19, 9, 14],
    });

  it("keeps out of the way when either player is given time", () => {
    expect(needsFullReset(displaced())).toBe(false);
  });

  it("keeps out of the way when the phony is challenged off", () => {
    expect(
      needsFullReset({
        ...displaced(),
        letters: emptyBoard(),
        numEventsChanged: true,
      }),
    ).toBe(false);
  });
});

describe("keptThenDrawn", () => {
  const gap = EmptyRackSpaceMachineLetter;

  it("keeps the leave as arranged and puts the drawn tiles after it", () => {
    // shown --I--SN (I S N as 9 19 14) after playing RATE; the new rack,
    // in order, is A E F I N R S (1 5 6 9 14 18 19)
    expect(
      keptThenDrawn([gap, gap, 9, gap, gap, 19, 14], [1, 5, 6, 9, 14, 18, 19]),
    ).toEqual({ kept: [9, 19, 14], drawn: [1, 5, 6, 18] });
  });

  it("counts a drawn tile like a kept one as drawn", () => {
    // kept one S, drew another S
    expect(keptThenDrawn([gap, 19, gap], [19, 19, 1])).toEqual({
      kept: [19],
      drawn: [19, 1],
    });
  });

  it("keeps a blank, and the letter it shows", () => {
    expect(keptThenDrawn([0, gap], [0, 1])).toEqual({ kept: [0], drawn: [1] });
    // a blank showing E (0x80 | 5) is kept, still showing it
    expect(keptThenDrawn([0x85, gap], [0, 1])).toEqual({
      kept: [0x85],
      drawn: [1],
    });
  });
});

describe("carryBlankLabels", () => {
  it("lets a kept blank keep its letter in the next rack", () => {
    // shown: a blank showing E, then gaps; next rack: the blank, A, B
    expect(carryBlankLabels([0x85, 0x80, 0x80], [0, 1, 2], 0)).toEqual([
      0x85, 1, 2,
    ]);
  });

  it("gives no second blank a letter already carried", () => {
    // the kept blank carries E already; the drawn blank stays a blank
    expect(carryBlankLabels([0x85, 0x80], [0x85, 0], 0)).toEqual([0x85, 0]);
  });

  it("keeps no letter after an exchange that gave a blank back", () => {
    expect(carryBlankLabels([0x85, 0], [0, 1], 1)).toEqual([0, 1]);
  });
});

describe("recalledRack", () => {
  const gap = EmptyRackSpaceMachineLetter;
  // R A T E I S N, as the server has the rack: A E I N R S T
  const [A, E, I, N, R, S, T] = [1, 5, 9, 14, 18, 19, 20];
  const server = [A, E, I, N, R, S, T];
  const at = (letter: number, row: number, col: number) => ({
    row,
    col,
    letter,
  });

  it("puts the rack in its own order with nothing on the board", () => {
    expect(recalledRack([T, A, S, I, E, N, R], new Set(), server)).toEqual(
      server,
    );
  });

  it("takes a blank's letter off with nothing on the board", () => {
    expect(recalledRack([T, 0x85], new Set(), [0, T])).toEqual([0, T]);
  });

  it("puts the leave first, as arranged, then the word as it reads", () => {
    // --I--SN left after RATE went down across, placed out of order
    const shown = [gap, gap, I, gap, gap, S, N];
    const placed = new Set([
      at(T, 7, 9),
      at(R, 7, 7),
      at(E, 7, 10),
      at(A, 7, 8),
    ]);
    expect(recalledRack(shown, placed, server)).toEqual([I, S, N, R, A, T, E]);
  });

  it("reads a word going down by its rows", () => {
    const placed = new Set([at(A, 8, 7), at(T, 7, 7)]);
    expect(recalledRack([gap, gap], placed, [A, T])).toEqual([T, A]);
  });

  it("brings a blank back showing the letter it was given", () => {
    // the blank went down as R
    const placed = new Set([at(0x80 | R, 7, 7)]);
    expect(recalledRack([A, gap], placed, [0, A])).toEqual([A, 0x80 | R]);
  });

  it("is the rack in its own order when the tiles do not add up", () => {
    expect(recalledRack([A, gap], new Set([at(S, 7, 7)]), [A, T])).toEqual([
      A,
      T,
    ]);
  });

  it("is the rack in its own order without keepOrder", () => {
    const shown = [gap, gap, I, gap, gap, S, N];
    const placed = new Set([
      at(R, 7, 7),
      at(A, 7, 8),
      at(T, 7, 9),
      at(E, 7, 10),
    ]);
    expect(recalledRack(shown, placed, server, false)).toEqual(server);
  });
});

describe("checkedRack", () => {
  const gap = EmptyRackSpaceMachineLetter;
  // E I ? F V O S, as the server has the rack: E F I O S V ?
  const [E, F, I, O, S, V] = [5, 6, 9, 15, 19, 22];
  const server = [E, F, I, O, S, V, 0];

  it("keeps the rack as arranged with nothing on the board", () => {
    expect(checkedRack([E, I, 0, F, V, O, S], new Set(), server)).toEqual([
      E,
      I,
      0,
      F,
      V,
      O,
      S,
    ]);
  });

  it("closes up the gaps and keeps a blank's letter", () => {
    expect(
      checkedRack([E, gap, I, 0x80 | 1, F, V, O, S], new Set(), server),
    ).toEqual([E, I, 0x80 | 1, F, V, O, S]);
  });

  it("puts the tiles on the board after what is left", () => {
    const placed = new Set([
      { row: 7, col: 8, letter: O },
      { row: 7, col: 7, letter: F },
    ]);
    expect(checkedRack([E, I, 0, gap, V, gap, S], placed, server)).toEqual([
      E,
      I,
      0,
      V,
      S,
      F,
      O,
    ]);
  });

  it("shows the rack in its own order with tiles on the board, without keepOrder", () => {
    const placed = new Set([
      { row: 7, col: 8, letter: O },
      { row: 7, col: 7, letter: F },
    ]);
    expect(
      checkedRack([E, I, 0, gap, V, gap, S], placed, server, false),
    ).toEqual(server);
  });

  it("falls back to the rack's own order if the tiles do not add up", () => {
    expect(checkedRack([E, I, F], new Set(), server)).toEqual(server);
  });
});
