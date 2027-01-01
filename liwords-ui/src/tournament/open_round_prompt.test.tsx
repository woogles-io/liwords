import { create } from "@bufbuild/protobuf";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { App } from "antd";
import { beforeEach, expect, it, vi } from "vitest";
import {
  TournamentGameResult,
  TournamentPersonSchema,
} from "../gen/api/proto/ipc/tournament_pb";
import { Division, SinglePairing } from "../store/reducers/tournament_reducer";
import { OwnScoreEnterer } from "./enter_own_scores";
import { OpenRoundPrompts } from "./open_round_prompt";

const { client, context } = vi.hoisted(() => ({
  client: { startRoundCountdown: vi.fn() },
  context: {
    metadata: { id: "t" },
    started: true,
    divisions: {} as Record<string, unknown>,
  },
}));
vi.mock("../utils/hooks/connect", () => ({
  useClient: () => client,
  flashError: vi.fn(),
}));
vi.mock("../store/store", () => ({
  useTournamentStoreContext: () => ({ tournamentContext: context }),
}));
vi.mock("./actions_panel", () => ({ ActionsPanel: () => null }));

const makeDivision = (
  divisionID: string,
  round1Done: boolean,
  round2Paired = true,
): Division => {
  const players = ["a1:Alice", "b2:Bob"].map((id) =>
    create(TournamentPersonSchema, { id }),
  );
  const pairing = (done: boolean): SinglePairing => ({
    players,
    outcomes: done
      ? [TournamentGameResult.WIN, TournamentGameResult.LOSS]
      : [TournamentGameResult.NO_RESULT, TournamentGameResult.NO_RESULT],
    readyStates: ["", ""],
    games: [
      {
        scores: done ? [400, 300] : [0, 0],
        results: [],
        gameEndReason: done ? 1 : 0,
        id: "",
      },
    ],
  });
  const round = (p: SinglePairing) => ({ roundPairings: [p, p] });
  return {
    tournamentID: "t",
    divisionID,
    players,
    standingsMap: {},
    pairings: [
      round(pairing(round1Done)),
      round2Paired ? round(pairing(false)) : { roundPairings: [] },
    ],
    divisionControls: undefined,
    roundControls: [],
    currentRound: 0,
    playerIndexMap: { "a1:Alice": 0, "b2:Bob": 1 },
    numRounds: 2,
  };
};

beforeEach(() => {
  client.startRoundCountdown.mockReset().mockResolvedValue({});
});

const renderPrompts = (onOpened = vi.fn()) =>
  render(
    <App>
      <OpenRoundPrompts onOpened={onOpened} />
    </App>,
  );

it("offers to open only the division that is waiting", async () => {
  context.divisions = {
    A: makeDivision("A", true),
    B: makeDivision("B", false),
  };
  const onOpened = vi.fn();
  renderPrompts(onOpened);
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  await userEvent.click(screen.getByRole("button", { name: "Open Round 2" }));
  expect(client.startRoundCountdown).toHaveBeenCalledExactlyOnceWith({
    id: "t",
    division: "A",
    round: 1,
  });
  expect(onOpened).toHaveBeenCalledExactlyOnceWith("A", 1);
});

it("says so when the waiting round has no pairings", () => {
  context.divisions = { A: makeDivision("A", true, false) };
  renderPrompts();
  expect(screen.getByRole("alert").textContent).toContain(
    "Round 2 can't be opened until everyone is paired",
  );
  expect(screen.queryByRole("button")).toBeNull();
});

it("tells a player whose next round has not been opened", () => {
  context.divisions = { A: makeDivision("A", true) };
  render(<OwnScoreEnterer truncatedID="a1" />);
  expect(screen.getByText(/Round 2 has not been opened yet/)).toBeTruthy();
});
